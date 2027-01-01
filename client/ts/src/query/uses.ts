// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type destructor, type record, scheduler, sync, TimeSpan } from "@synnaxlabs/x";
import * as z from "zod";

import { InternalError, NotFoundError } from "@/errors";
import type { Cache } from "@/query/cache";
import { isOffline } from "@/query/offline";
import { type Retrieves, type Trigger, trigger } from "@/query/query";
import {
  membership,
  type Predicate,
  project,
  type Reply,
  type Source,
} from "@/query/selection";
import {
  type Answer,
  answerOf,
  fetchSurvivors,
  type Keyed,
  type Table,
} from "@/query/table";
import type { Params } from "@/query/types";

/** A retrieve that can ask for the uses of the records it selects. */
type Request = { includeUses?: boolean };

/** A retrieve of one record by key. */
type Single<K extends record.Key> = Request & { key: K };

/** A record whose retrieve can fill the resources that use it. */
type Used<K extends record.Key> = Keyed<K> & object & { uses?: unknown[] };

/** Limits refetches of uses to one per interval while changes keep coming. */
const REFETCH_INTERVAL = TimeSpan.milliseconds(100);

/** The channel on which the Core names the records whose holders changed. */
export const REFERENCE_CHANGE_CHANNEL_NAME = "sy_reference_change";

/**
 * Calls onChange with the keys, as text, of the records of type whose holders a commit
 * changed. Call it before the cache streams.
 * @param type - The resource type of the records, such as "channel".
 * @param records - The records, in the plural words the Console uses, such as
 * "channels".
 */
const listenReferenceChanges = (
  cache: Cache,
  type: string,
  records: string,
  onChange: (keys: Set<string>) => void,
): void => {
  const prefix = `${type}:`;
  cache.listen({
    channel: REFERENCE_CHANGE_CHANNEL_NAME,
    records,
    schema: z.string(),
    onChange: (ids) => {
      const keys = new Set<string>();
      for (const id of ids)
        if (id.startsWith(prefix)) keys.add(id.slice(prefix.length));
      if (keys.size > 0) onChange(keys);
    },
  });
};

/** The deletes of records that land while fetches of uses run. */
interface Deletes<K extends record.Key> {
  inFlight: number;
  seq: number;
  at: Map<K, number>;
}

/** Config for {@link Uses}. */
export interface UsesConfig<
  K extends record.Key,
  R extends Used<K>,
  Q extends Params & Request,
> {
  /** Names the records in errors, such as "secret". */
  name: string;
  cache: Cache;
  /** The table of the records. It never holds their uses. */
  table: Table<K, R>;
  /** The schema of a record key. */
  key: z.ZodType<K, K>;
  /** Sends a retrieve to the Core. An {@link Answer} keeps the seq of the Core read. */
  retrieve: (request: Q) => Promise<R[] | Answer<R>>;
  /** Builds a retrieve, with uses, of the records whose keys match the filter. */
  request: (key: { eq: K } | { in: K[] }) => Q;
  /**
   * The resource type of the records. A reference change that names one of them, or a
   * reconnect, refetches its uses when a maintained query watches it.
   */
  type: string;
  /**
   * Returns the record without its uses. Defaults to a copy without the uses field. Set
   * it for records that a copy would change, such as class instances.
   */
  strip?: (record: R) => R;
}

const stripCopy = <R extends object & { uses?: unknown }>(record: R): R => {
  const stripped = { ...record };
  delete stripped.uses;
  return stripped;
};

/**
 * Holds the uses of records, which are the resources that use each one, apart from the
 * records. A query that asks for uses gets them composed onto its records. A reference
 * change refetches the uses of the records it names that a maintained query watches,
 * and drops the uses of the other records it names. A reconnect does so for every
 * record.
 */
export class Uses<K extends record.Key, R extends Used<K>, Q extends Params & Request> {
  /** Updates the queries that ask for uses when the uses of a record change. */
  readonly trigger: Trigger<Q | Single<K>, K>;
  /** The single space of a retriever, which takes `{ key, includeUses }`. */
  readonly single: {
    schema: z.ZodType<Single<K>, Single<K> | K>;
    space: Retrieves<Single<K>, R>;
  };
  private readonly cfg: UsesConfig<K, R, Q>;
  private readonly store: Table<K, Used<K>>;
  private readonly deletes: Deletes<K> = { inFlight: 0, seq: 0, at: new Map() };
  private readonly changes = { count: 0 };
  /** The keys, as text, that changes named since the last refetch, or all of them. */
  private named: Set<string> | "all" = new Set();
  /**
   * The maintained queries whose members depend on uses, which only the Core checks.
   * Each one fetches again when a change to one of the keys, or to any key when it gets
   * none, can change its answer.
   */
  private readonly selections = new Set<(keys?: ReadonlySet<string>) => void>();
  /** The members of each maintained query that asks for uses. */
  private readonly watchers = new Set<() => readonly K[]>();
  /** The keys of records that this client is creating and the table does not hold. */
  private readonly creating = new Set<K>();
  private readonly refetch: () => void;

  constructor(cfg: UsesConfig<K, R, Q>);
  constructor(cfg: UsesConfig<K, R, Q> & Predicate<Q | Single<K>>) {
    const { name, cache, table, key } = cfg;
    const selects = cfg[membership];
    this.cfg = cfg;
    // No table fetch, so the reconcile after a reconnect cannot write uses.
    // The uses show in views of the records, so a failure names the records.
    const store = cache.createTable<K, Used<K>>({ name: table.name });
    store.hold({ held: () => this.watched() });
    // A record created again under a deleted key reads its uses again.
    table.subscribe((event) => {
      if (event.variant === "set") {
        this.creating.delete(event.key);
        return;
      }
      store.evict(event.key);
      if (this.deletes.inFlight > 0) this.deletes.at.set(event.key, ++this.deletes.seq);
    });
    this.store = store;
    // A reference change names the records whose uses changed. Refetches run outside
    // the change stream and one at a time, so an older reply cannot overwrite a newer
    // one. A change that arrives while a refetch waits joins it. The refetch is
    // throttled, so a steady stream of changes cannot hold it off.
    const mu = sync.createMutex({ waiting: false });
    this.refetch = scheduler.throttle(() => {
      if (mu.waiting) return;
      mu.waiting = true;
      mu.runExclusive(async () => {
        mu.waiting = false;
        await this.refetchWatched();
      }).catch((exc: unknown) => {
        // The refetch after the next reconnect fetches the uses again.
        if (isOffline(exc)) return;
        cache.onError(
          new InternalError("cacheRefresh", {
            cause: new Error(`failed to refetch ${name} uses`, { cause: exc }),
          }),
        );
      });
    }, REFETCH_INTERVAL);
    const onChange = (keys: Set<string> | "all"): void => {
      this.changes.count++;
      if (keys === "all") this.named = "all";
      else {
        for (const notify of this.selections) notify(keys);
        this.name(keys);
      }
      this.refetch();
    };
    listenReferenceChanges(cache, cfg.type, table.name, onChange);
    // Uses fetched before the stream went live may have missed a change. Only those
    // held now refetch, since a later fetch reads them live.
    cache.onEpoch((epoch) => {
      if (epoch === 0) return;
      this.changes.count++;
      if (store.keys().length === 0) return;
      this.named = "all";
      this.refetch();
    });
    cache.onMissed(() => onChange("all"));
    const base = trigger(
      store,
      (event, q: Q | Single<K>) => (q.includeUses === true ? [event.key] : null),
      { contentOnly: true },
    );
    const changes: Source<Q | Single<K>, K> = {
      ...base,
      [membership]: selects,
      attach: (params, onEvent, members) => {
        if (selects?.(params) === true) {
          const notify = (keys?: ReadonlySet<string>): void => {
            if (selects(params, keys)) onEvent("refetch");
          };
          // The query may have missed a link while it had no subscribers.
          if (this.changes.count > 0) onEvent("refetch");
          this.selections.add(notify);
          return () => this.selections.delete(notify);
        }
        const detach = base.attach(params, onEvent, members);
        if (params.includeUses !== true) return detach;
        this.watchers.add(members);
        return () => {
          detach();
          this.watchers.delete(members);
        };
      },
      covers: (params, members) =>
        params.includeUses !== true ||
        selects?.(params) === true ||
        members.every((key) => store.get(key) != null),
    };
    this.trigger = changes;
    const normalize = ({ key, includeUses }: Single<K>): Single<K> =>
      includeUses === true ? { key, includeUses } : { key };
    this.single = {
      // Drops includeUses when unset so equivalent queries hash identically.
      schema: z
        .union([
          z.strictObject({ key, includeUses: z.boolean().optional() }),
          key.transform((k) => ({ key: k })),
        ])
        .transform(normalize),
      space: cache.queries<Single<K>, R, K, R>({
        name,
        table,
        fetch: async (q) => [await this.fetchSingle(q)],
        compose: (records, q) => this.compose(records[0], q),
        keyOf: (q) => q.key,
        covers: (_, q) => q.includeUses !== true,
        triggers: [this.trigger],
        single: true,
      }),
    };
  }

  /** @returns the uses of the record with key, if the client holds them. */
  usesOf(key: K): R["uses"] | undefined {
    return this.store.get(key)?.uses;
  }

  /**
   * Refetches the uses of each record that the client holds and that affected picks,
   * and of the records whose fetch is in flight. It also fetches each query whose
   * members depend on uses again. Call it for a change to a holder that keeps its
   * links.
   */
  refresh(affected: (uses: NonNullable<R["uses"]>) => boolean): void {
    this.changes.count++;
    for (const notify of this.selections) notify();
    const keys = this.store.keys().filter((key) => {
      const uses = this.usesOf(key);
      return uses != null && affected(uses);
    });
    if (keys.length === 0) return;
    this.name(keys.map(String));
    this.refetch();
  }

  /** @returns the record with its uses when the query asks for them. */
  compose(record: R, query: Params): R {
    if ((query as Request).includeUses !== true) return record;
    return { ...record, uses: this.store.get(record.key)?.uses };
  }

  /**
   * @param matched - Whether the filter of the query matches the record.
   * @returns matched, or null when the record matches and the query asks for uses of it
   * that the client does not hold, so that only a fetch can answer it.
   */
  match(record: R, query: Q, matched: boolean): boolean | null {
    if (!matched) return false;
    return query.includeUses === true && this.store.get(record.key) == null
      ? null
      : true;
  }

  /**
   * Records that the records with the keys have no uses, since this client is creating
   * them. A query that asks for uses then lists them with no fetch. The uses stay held
   * until the table holds the records. It skips a key that the table already holds.
   * @returns a destructor that restores the uses that the client held before.
   */
  created(keys: K[]): destructor.Destructor {
    const fresh = keys.filter((key) => this.cfg.table.get(key) == null);
    for (const key of fresh) this.creating.add(key);
    const restore = this.store.set(fresh.map((key) => ({ key, uses: [] })));
    return () => {
      for (const key of fresh) this.creating.delete(key);
      restore();
    };
  }

  /**
   * Fetches the records that the request selects, with the seq of the Core read. A
   * request that asks for uses keeps them apart from the records it returns.
   */
  async fetch(request: Q): Promise<Answer<R>> {
    if (request.includeUses !== true) return answerOf(await this.cfg.retrieve(request));
    const changes = this.changes.count;
    const answer = await this.retrieve(request);
    const { records, seq } = answer;
    if (answer[project] != null) {
      const reply: Reply<R> = {
        records: records.map(this.cfg.strip ?? stripCopy),
        seq,
        [project]: answer[project],
      };
      return reply;
    }
    this.store.relay(
      records.map(({ key, uses }) => ({ key, uses })),
      "fetch",
    );
    // A refetch that a change started can miss these keys or land first.
    if (this.changes.count !== changes) {
      this.name(records.map(({ key }) => String(key)));
      this.refetch();
    }
    return { records: records.map(this.cfg.strip ?? stripCopy), seq };
  }

  private watched(): Set<K> {
    const watched = new Set<K>(this.creating);
    for (const members of this.watchers) for (const key of members()) watched.add(key);
    return watched;
  }

  /** Adds keys to the keys that changes named, unless changes named every key. */
  private name(keys: Iterable<string>): void {
    const { named } = this;
    if (named === "all") return;
    for (const key of keys) named.add(key);
  }

  // Only the refetch mutex runs this, so no reply can put back the uses it drops.
  private async refetchWatched(): Promise<void> {
    const { store, cfg, named } = this;
    this.named = new Set();
    const changed = store
      .keys()
      .filter((key) => named === "all" || named.has(String(key)));
    const watched = this.watched();
    const unwatched = changed.filter((key) => !watched.has(key));
    if (unwatched.length > 0) store.evict(unwatched);
    const keys = changed.filter((key) => watched.has(key));
    if (keys.length === 0) return;
    let fetched = false;
    try {
      await store.track(async (since) => {
        const { found } = await fetchSurvivors(
          async (keys: K[]) =>
            (await this.retrieve(cfg.request({ in: keys }))).records.map(
              ({ key, uses }) => ({ key, uses }),
            ),
          keys,
        );
        store.ingest(found, { mode: "set", since });
        const returned = new Set(found.map(({ key }) => key));
        const gone = keys.filter((key) => !returned.has(key));
        if (gone.length > 0) store.evict(gone);
      });
      fetched = true;
    } finally {
      // The next change refetches the keys of a failed refetch too.
      if (!fetched) this.name(keys.map(String));
    }
  }

  // A delete of a record that a retrieve returns makes its uses stale, so the retrieve
  // runs again.
  private async retrieve(request: Q): Promise<Reply<R>> {
    const { deletes } = this;
    const since = deletes.seq;
    deletes.inFlight++;
    let answer: Reply<R>;
    try {
      answer = answerOf(await this.cfg.retrieve(request));
    } finally {
      deletes.inFlight--;
    }
    const overtaken = answer.records.some(
      ({ key }) => (deletes.at.get(key) ?? 0) > since,
    );
    if (deletes.inFlight === 0) deletes.at.clear();
    return overtaken ? await this.retrieve(request) : answer;
  }

  private async fetchSingle({ key, includeUses }: Single<K>): Promise<K> {
    const { name, table, request } = this.cfg;
    const notFound = () => new NotFoundError(`${name} with key ${key} not found`);
    if (includeUses === true)
      return await table.track(async (since) => {
        const { records, seq } = await this.fetch(request({ eq: key }));
        if (records.length === 0) {
          table.ingestDeletes([key], since);
          throw notFound();
        }
        table.ingest(records, { since, seq });
        return key;
      });
    if ((await table.retrieve([key])).length === 0) throw notFound();
    return key;
  }
}

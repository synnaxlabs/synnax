// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  array,
  destructor,
  errors,
  map,
  type record,
  type state,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";

import {
  AuthError,
  DisconnectedError,
  ExpiredLicenseError,
  InternalError,
  LinkReleaseError,
  MissingLicenseError,
  NotFoundError,
} from "@/errors";
import { Deleted } from "@/query/deleted";
import { isOffline } from "@/query/offline";
import {
  type Cached,
  type ChangeHandler,
  hash,
  type Live,
  type Trigger,
} from "@/query/query";
import { Retries } from "@/query/retry";
import {
  type Members,
  membership,
  project,
  Selection,
  type Source,
} from "@/query/selection";
import { isChange, type Table } from "@/query/table";
import type { Data, FetchOptions, Params } from "@/query/types";

/**
 * Declaration of one query space: which table owns its records, how to fetch
 * an answer's keys, how to assemble content, and how membership is maintained.
 *
 * Maintenance is chosen per query instance:
 * 1. exact-key — `keyOf` returns a key: track that entry; deletion flips the
 *    answer to deleted.
 * 2. client-checkable — `matches` compares a record against the query:
 *    admit/evict exactly, no network. A record `matches` cannot decide refetches. A
 *    positive `limit` keeps rule 2: below the limit the answer holds every match; at
 *    the limit it holds some `limit` of them, not necessarily the server's first. A
 *    full answer that loses a member refetches to fill the slot.
 * 3. server-computed — any other field named in `serverFields` is set on the
 *    query, `serverComputed` holds, or neither `keyOf` nor `matches` applies:
 *    throttled wholesale refetch.
 */
export interface Config<
  P extends Params,
  D extends Data,
  K extends record.Key = record.Key,
  V extends state.State = state.State,
> {
  /** Resource name used in error messages, e.g. "range". */
  name: string;
  /** The table owning this space's record content. */
  table: Table<K, V>;
  /**
   * Fetches the answer from the cluster: writes fetched records into their
   * tables and returns the member keys.
   */
  fetch: (params: P, options?: FetchOptions) => Promise<K[]>;
  /** Assembles the answer from resolved member records at read time. */
  compose: (records: V[], params: P) => D;
  /** Rule 1: the single key a query addresses, or null when it doesn't. */
  keyOf?: (params: P) => K | null;
  /**
   * Rule 1: whether a table entry alone answers the query. Defaults to true. A query
   * its entry does not cover fetches, and the query then holds that answer.
   */
  covers?: (record: V, params: P) => boolean;
  /**
   * The exact key set a keys-only query addresses, or null when it doesn't. Lets
   * getCached compose the answer straight from the table (params order, deduped,
   * tombstoned members omitted) and lets maintenance seed a ready answer on
   * subscribe, so a fully cached key set never fetches.
   */
  keysOf?: (params: P) => K[] | null;
  /**
   * Rule 2: whether a record satisfies the query. Pure; no network. Null when the
   * client cannot decide the record, which refetches the query.
   */
  matches?: (record: V, params: P) => boolean | null;
  /**
   * Query fields only the server can evaluate (searchTerm, limit).
   * A query instance with any of them set is maintained by rule 3, except a
   * positive `limit` alone (see rule 2).
   */
  serverFields?: readonly string[];
  /** Rule 3: whether only the server can evaluate the query, such as a regex. */
  serverComputed?: (params: P) => boolean;
  /** Foreign tables whose events affect this space's answers. */
  triggers?: Trigger<P, K>[];
  /**
   * Marks a space whose answer addresses one record and cannot compose an empty
   * membership: rule-2 eviction of the last member flips the query to deleted (when the
   * entry tombstoned) or invalidates it, instead of composing []. A record that then
   * matches revives a deleted answer. Admitting a second member invalidates the query,
   * so the next read asks the Core again. Leave unset for spaces where [] is a valid
   * answer.
   */
  single?: boolean;
}

/** Wiring a {@link Space} receives from the cache that owns it. */
export interface Hooks {
  /** Started (not awaited) on reads and subscriptions to open change delivery. */
  ensureStreaming?: () => Promise<void>;
  /** Subscribes to connection-epoch changes; maintained answers refetch on bump. */
  onEpoch?: (callback: (epoch: number) => void) => destructor.Destructor;
  /** Subscribes to misses of the open stream; maintained answers refetch on each. */
  onMissed?: (callback: () => void) => destructor.Destructor;
  /**
   * The connection epoch: 0 until the change stream is live, then bumped on every
   * reconnect. Defaults to a stream that is always live.
   */
  epoch?: () => number;
  /** Whether the change stream is up now. Defaults to true. */
  live?: () => boolean;
  /**
   * Whether change delivery keeps subscribed answers current. False when the
   * cache is detached or the cluster refused the stream. Defaults to true.
   */
  maintained?: () => boolean;
  /** Reports maintenance errors that have no caller to throw to. Defaults to
   *  console logging. */
  onError?: (error: Error) => void;
  /**
   * How long maintenance survives the last unsubscribe, so a quick remount finds
   * the answer still maintained and skips the reconfirm refetch. Zero tears down
   * synchronously. Defaults to 5 seconds.
   */
  teardownGrace?: TimeSpan;
  /** The clock that the teardown grace reads. Defaults to the system clock. */
  clock?: () => TimeStamp;
}

export const DEFAULT_DEBOUNCE = TimeSpan.milliseconds(100);
export const DEFAULT_TEARDOWN_GRACE = TimeSpan.seconds(5);

/**
 * Whether a failed refetch of an answer needs a report. An answer that its triggers
 * cover keeps showing, and the reconnect of a down stream refetches. Otherwise each
 * subscriber waits on the answer with nothing to show.
 */
export const reportsFailedRefetch = (
  hooks: Hooks,
  { subscribed, covered }: { subscribed: boolean; covered: boolean },
): boolean =>
  subscribed &&
  !covered &&
  !(hooks.maintained?.() !== false && hooks.live?.() === false);

/**
 * Opens change delivery in the background, since a streaming failure must never block
 * a read. Never rejects. A rejected login or session, a denial, a missing license, or a
 * linked Core on another release belongs to the connection, which reports it once. Only
 * other failures go to report.
 */
export const startStreaming = async (
  hooks: Hooks,
  report: (exc: unknown) => void,
): Promise<void> => {
  try {
    await hooks.ensureStreaming?.();
  } catch (exc) {
    if (AuthError.matches(exc)) return;
    // The connection opens the stream once a login succeeds, a license applies, or an
    // update ends, and the epoch bump that follows refetches maintained answers.
    if (MissingLicenseError.matches(exc) || ExpiredLicenseError.matches(exc)) return;
    if (LinkReleaseError.matches(exc)) return;
    report(exc);
  }
};

/** What a fetch answers against, taken when it starts. */
interface Basis {
  /** The connection epoch, or null when change delivery was off. */
  epoch: number | null;
  /** The versions of the tables that feed the answer. */
  versions: number[];
  /** The newest stale mark when the fetch started. */
  mark: number;
}

type QueryState<K extends record.Key, D extends Data, V> =
  | { variant: "unfetched" }
  | { variant: "loading"; promise: Promise<D>; basis: Basis }
  | { variant: "ready"; keys: Members<K, V> }
  | { variant: "error"; error: Error }
  | { variant: "deleted"; key: K };

const membersOf = <K extends record.Key, V>({
  state,
}: {
  state: QueryState<K, Data, V>;
}): readonly K[] => (state.variant === "ready" ? state.keys : []);

interface Query<
  P extends Params,
  K extends record.Key,
  D extends Data,
  V extends state.State,
> {
  params: P;
  state: QueryState<K, D, V>;
  handlers: Set<ChangeHandler<D>>;
  /** Rule teardown; present exactly while the query is maintained. */
  teardown?: destructor.Destructor[];
  /** Keys whose membership a fetch in flight deferred; drained on settle. */
  pendingRechecks?: Set<K>;
  /** Counts fetches and resets. A refetch applies only while it is the newest. */
  generation: number;
  attempt?: Selection;
  readers?: { count: number; stop: AbortController };
  /** Keys rechecked while a refetch is in flight, replayed over its answer. Set only
   *  while the refetch of the current generation is in flight. */
  refetchRechecks?: Set<K>;
  /** Set when a full limited answer lost a member: it may leave out matches until a
   *  server answer replaces it. */
  vacated?: boolean;
  /** Set when a fetch or refetch in flight deferred a refetch; honored when it ends. */
  refetchOnSettle?: boolean;
  /** Set when the stream reconnected during a fetch in flight. The fetch may predate
   *  the reconnect, so the query refetches on settle, even when the fetch failed. */
  reconnected?: boolean;
  refetchTimer?: ReturnType<typeof setTimeout>;
  /** Set while the refetch timer runs a retry, not a change. */
  retrying?: boolean;
  /** Counts the background fetches that failed since one last succeeded. */
  retries: Retries;
  /** When the last subscriber left; the sweep tears the query down once this
   *  outlives the grace window. Cleared on resubscribe. */
  idleSince?: TimeStamp;
  /** The basis of the fetch behind the answer. Maintenance reconfirms the answer only
   *  when a change since then could have gone unobserved. */
  basis?: Basis;
  /** The mark of the newest change that may have outdated the answer. A fetch that
   *  starts after it clears it. Until then, reads fetch instead of trusting the
   *  answer, and a new subscriber refetches. */
  stale?: number;
  /** Answer interned against the records and trigger table versions it was composed
   *  from, so repeated reads stay referentially stable for useSyncExternalStore
   *  consumers. A table replaces an entry only when its content changes, so a
   *  surviving entry set means a surviving answer. */
  composed?: { records: V[]; versions: number[]; value: D };
}

/**
 * Cached read path for one query space of a domain client: deduped fetches, per-query
 * lifecycle, subscriptions, and deletion delivery. Answers hold only key lists; record
 * content lives in tables and is assembled at read time, so answer content cannot
 * diverge from the record cache. Answers are maintained only while subscribed. An
 * unsubscribed read refetches; an unsubscribed getCached serves the retained (possibly
 * stale) answer, recomposed against live tables.
 */
export class Space<
  P extends Params,
  D extends Data,
  K extends record.Key = record.Key,
  V extends state.State = state.State,
> {
  private readonly queries = new Map<string, Query<P, K, D, V>>();
  /** Composed corpses interned per tombstone and params, so deleted answers
   *  stay referentially stable. Identity composes reuse the tombstone. */
  private readonly corpses = new WeakMap<Deleted<V>, Map<string, Deleted<D>>>();
  /** Answers for reads with no live query, interned per entry and params, with the
   *  trigger versions that each was composed at. */
  private readonly entryAnswers = new WeakMap<
    object,
    Map<string, { versions: number[]; value: D }>
  >();
  private readonly config: Config<P, D, K, V>;
  private readonly hooks: Hooks & {
    onError: NonNullable<Hooks["onError"]>;
  };
  private readonly detachEpoch?: destructor.Destructor;
  private readonly detachMissed?: destructor.Destructor;
  private missRound: Promise<void> | null = null;
  private missQueued = false;
  private readonly release: destructor.Destructor;
  private readonly grace: TimeSpan;
  private readonly clock: () => TimeStamp;
  private sweepTimer?: ReturnType<typeof setTimeout>;
  /** Counts stale marks. */
  private marks = 0;
  private selectionStop?: AbortController;
  private closed = false;

  constructor(config: Config<P, D, K, V>, hooks: Hooks = {}) {
    this.config = config;
    this.hooks = { ...hooks, onError: hooks.onError ?? console.error };
    this.grace = hooks.teardownGrace ?? DEFAULT_TEARDOWN_GRACE;
    this.clock = hooks.clock ?? (() => TimeStamp.now());
    this.release = config.table.hold({
      held: () => this.held(),
      drop: (keys) => this.drop(keys),
    });
    const refetchMaintained = (): void =>
      this.queries.forEach((query) => {
        if (query.teardown == null) return;
        if (query.state.variant === "loading") this.deferReconnect(query);
        else void this.refetch(query);
      });
    this.detachEpoch = hooks.onEpoch?.((epoch) => {
      // 0 is a return to cold (cluster replacement): the fresh stream's own
      // epoch bump refetches, not the reset itself.
      if (epoch !== 0) refetchMaintained();
    });
    this.detachMissed = hooks.onMissed?.(() => this.refetchOnMiss());
  }

  private deferReconnect(query: Query<P, K, D, V>): void {
    query.reconnected = true;
    if (query.attempt != null) query.attempt.invalid = true;
  }

  // Runs one refetch round of the maintained answers at a time. A miss during a round
  // runs one more round after it, since the running one can have fetched before the
  // change that the miss reports.
  private refetchOnMiss(): void {
    if (this.missRound != null) {
      if (this.selectionStop != null)
        this.queries.forEach((query) => {
          if (query.teardown != null && query.attempt != null)
            query.attempt.invalid = true;
        });
      this.missQueued = true;
      return;
    }
    const fetches: Promise<void>[] = [];
    this.queries.forEach((query) => {
      // An unmaintained answer can miss a record the table never held, so its next
      // subscriber fetches again.
      if (query.teardown == null) return this.markStale(query);
      if (query.state.variant === "loading") this.deferReconnect(query);
      else fetches.push(this.refetch(query));
    });
    this.missRound = Promise.allSettled(fetches).then(() => {
      this.missRound = null;
      if (!this.missQueued) return;
      this.missQueued = false;
      this.refetchOnMiss();
    });
  }

  /**
   * Returns the answer to the query: instantly when cached and subscribed,
   * joining an active fetch unless a fresh membership check is needed. Settled
   * answers are kept fresh only while maintained (subscribed, or within the teardown
   * grace window after the last unsubscribe, and only while change delivery is on),
   * so an unmaintained read always refetches. A previously failed query refetches.
   * @throws {NotFoundError} if the queried record was deleted.
   */
  retrieve(params: P, options?: FetchOptions): Promise<D> {
    const signal = options?.signal;
    if (
      (this.closed || signal?.aborted === true) &&
      this.config.single === true &&
      this.selected(params)
    ) {
      const { promise, reject } = Promise.withResolvers<never>();
      reject(
        signal?.aborted === true
          ? signal.reason
          : new DisconnectedError("The client is closed."),
      );
      return promise;
    }
    const query = this.ensure(params);
    const { state } = query;
    if (state.variant === "loading") {
      if (query.teardown != null) {
        if (query.readers != null)
          return this.readSelection(query, signal, state.promise);
        if (query.attempt?.signal.aborted !== true) return state.promise;
      } else if (!this.selected(params)) return state.promise;
    } else if (
      query.teardown != null &&
      query.stale == null &&
      this.hooks.maintained?.() !== false
    )
      switch (state.variant) {
        case "ready":
          return Promise.resolve(this.composedOf(query, state.keys));
        case "deleted":
          return Promise.reject(new NotFoundError(`${this.config.name} was deleted`));
        case "error":
        case "unfetched":
          break;
      }
    if (state.variant !== "loading")
      void startStreaming(this.hooks, (exc) => this.report(exc));
    if (this.config.single === true && this.selected(params))
      return this.readSelection(query, signal);
    return this.fetch(query, options);
  }

  // Earlier readers can follow a replacement across a reset. Keep the fetch alive
  // until the last caller leaves.
  private async readSelection(
    query: Query<P, K, D, V>,
    signal?: AbortSignal,
    join?: Promise<D>,
  ): Promise<D> {
    const readers = (query.readers ??= { count: 0, stop: new AbortController() });
    readers.count++;
    const leave = () => {
      if (--readers.count > 0) return;
      query.readers = undefined;
      readers.stop.abort(signal?.reason);
    };
    signal?.addEventListener("abort", leave, { once: true });
    try {
      const result = join ?? this.fetch(query, { signal: readers.stop.signal });
      return await (signal == null ? result : Selection.wait(result, signal));
    } finally {
      if (signal?.aborted !== true) {
        signal?.removeEventListener("abort", leave);
        leave();
      }
    }
  }

  /**
   * Returns the cached answer without touching the network: the current data,
   * the corpse of a deleted record, or undefined when nothing is cached or a trigger
   * does not cover the answer. Exact-key queries also resolve from a table entry cached
   * by any other query. May be stale for queries nothing subscribes to.
   */
  getCached(params: P): Cached<D> | undefined {
    const query = this.queries.get(hash(params));
    if (query != null) {
      const cached = this.cachedOf(query);
      if (cached != null)
        return query.state.variant !== "ready" ||
          this.triggersCover(params, query.state.keys)
          ? cached
          : undefined;
    }
    // Rule-1 queries read straight through to the table: an entry (or tombstone)
    // answers the query even before any fetch or subscription exists.
    const key = this.config.keyOf?.(params);
    if (key != null) {
      const { table } = this.config;
      const entry = table.get(key);
      if (entry != null)
        return this.covers(entry, params) && this.triggersCover(params, [key])
          ? this.entryAnswerOf(entry, params)
          : undefined;
      const tombstone = table.getTombstone(key);
      if (tombstone == null) return undefined;
      return this.deletedOf(tombstone, params);
    }
    // Keys-only queries compose from the table the same way, when every key resolves.
    // The answer matches what the fetch would return.
    const keys = this.config.keysOf?.(params);
    if (keys == null) return undefined;
    const members = this.composableMembersOf(keys);
    if (members == null || !this.triggersCover(params, members)) return undefined;
    return this.composedOf(this.ensure(params), members);
  }

  /**
   * Resolves a keys-only query's key list against the table: deduped, in params order,
   * tombstoned keys omitted to match the fetch answer. Returns null when any key is
   * unknown, since only a fetch can tell an uncached record from a nonexistent one.
   */
  private composableMembersOf(keys: K[]): K[] | null {
    const { table } = this.config;
    const members: K[] = [];
    const seen = new Set<K>();
    for (const key of keys) {
      if (seen.has(key)) continue;
      seen.add(key);
      const status = table.status(key);
      if (status === "unknown") return null;
      if (status === "present") members.push(key);
    }
    return members;
  }

  /** Returns the live answer of the query. The handle holds no state of its own. */
  watch(params: P): Live<D> {
    return {
      retrieve: async (options) => await this.retrieve(params, options),
      getCached: () => this.getCached(params),
      onChange: (handler) => this.onChange(params, handler),
    };
  }

  /**
   * Subscribes to changes in the query's cached answer. The handler fires with the new
   * answer on every change or deletion. Maintenance for the query runs while at least
   * one subscriber exists and survives the last unsubscribe by the grace window, so a
   * quick remount skips the reconfirm refetch. Returns a destructor that unsubscribes.
   * A closed space subscribes nothing.
   */
  onChange(params: P, handler: ChangeHandler<D>): destructor.Destructor {
    if (this.closed) return destructor.NOOP;
    void startStreaming(this.hooks, (exc) => this.report(exc));
    const query = this.ensure(params);
    query.handlers.add(handler);
    query.idleSince = undefined;
    if (query.teardown == null) this.maintain(query);
    else if (this.staleFor(query)) this.scheduleRefetch(query);
    return () => {
      // A second release, or one after close, finds no handler, so it does nothing.
      if (!query.handlers.delete(handler) || query.handlers.size > 0) return;
      if (this.grace.isZero) return this.teardownQuery(query);
      query.idleSince = this.clock();
      this.armSweep();
    };
  }

  /**
   * Refetches each maintained answer whose params satisfy the predicate. An answer with
   * no subscriber refetches on its next read or subscribe instead.
   */
  refetchMatching(predicate: (params: P) => boolean): void {
    this.queries.forEach((query) => {
      if (query.teardown == null || !predicate(query.params)) return;
      if (query.handlers.size === 0) this.markStale(query);
      else this.scheduleRefetch(query);
    });
  }

  /**
   * Resets every answer to unfetched and notifies subscribers that their answer was
   * invalidated, so the next read refetches. Maintenance subscriptions stay mounted.
   * Called by the cache when the cluster behind the connection is replaced.
   */
  reset(): void {
    this.queries.forEach((query) => {
      if (query.refetchTimer != null) {
        clearTimeout(query.refetchTimer);
        query.refetchTimer = undefined;
      }
      query.refetchOnSettle = false;
      query.refetchRechecks = undefined;
      query.retries.reset();
      if (query.attempt != null) query.attempt.invalid = true;
      query.attempt = undefined;
      query.state = { variant: "unfetched" };
      query.composed = undefined;
      query.generation++;
      query.handlers.forEach((handler) => {
        try {
          handler(undefined);
        } catch (exc) {
          this.report(exc, "notify");
        }
      });
    });
  }

  /**
   * Detaches the epoch subscription. Queries and handlers are dropped, and a fetch
   * still in flight reports no failure.
   */
  close(): void {
    this.closed = true;
    this.detachEpoch?.();
    this.detachMissed?.();
    this.release();
    if (this.sweepTimer != null) {
      clearTimeout(this.sweepTimer);
      this.sweepTimer = undefined;
    }
    this.selectionStop?.abort(new DisconnectedError("The client is closed."));
    this.queries.forEach((query) => {
      this.teardownQuery(query);
      query.handlers.clear();
    });
    this.queries.clear();
  }

  /** The members of every maintained answer. */
  private *held(): Iterable<K> {
    for (const { teardown, state } of this.queries.values()) {
      if (teardown == null) continue;
      if (state.variant === "ready") yield* state.keys;
      else if (state.variant === "deleted") yield state.key;
    }
  }

  /** Forgets each unmaintained answer that a dropped record answered. */
  private drop(keys: ReadonlySet<K>): void {
    this.queries.forEach((query) => {
      const { state, teardown } = query;
      if (teardown != null || state.variant !== "ready") return;
      if (!state.keys.some((key) => keys.has(key))) return;
      query.state = { variant: "unfetched" };
      query.composed = undefined;
    });
  }

  private teardownQuery(query: Query<P, K, D, V>): void {
    query.idleSince = undefined;
    query.teardown?.forEach((d) => d());
    query.teardown = undefined;
    query.pendingRechecks = undefined;
    query.refetchOnSettle = false;
    query.reconnected = false;
    if (query.refetchTimer != null) {
      clearTimeout(query.refetchTimer);
      query.refetchTimer = undefined;
    }
  }

  /** Arms the sweep while any query sits in the grace window. One timer per
   *  space, no matter how many queries go idle at once. */
  private armSweep(): void {
    this.sweepTimer ??= setTimeout(() => {
      this.sweepTimer = undefined;
      this.sweep();
    }, this.grace.milliseconds / 2);
  }

  private sweep(): void {
    let anyIdle = false;
    const now = this.clock();
    this.queries.forEach((query) => {
      if (query.idleSince == null) return;
      if (query.handlers.size > 0) {
        query.idleSince = undefined;
        return;
      }
      if (now.span(query.idleSince).lessThan(this.grace)) {
        anyIdle = true;
        return;
      }
      this.teardownQuery(query);
    });
    if (anyIdle) this.armSweep();
  }

  private ensure(params: P): Query<P, K, D, V> {
    const hashed = hash(params);
    return map.getOrInsert(this.queries, hashed, (): Query<P, K, D, V> => ({
      params,
      state: { variant: "unfetched" },
      handlers: new Set(),
      generation: 0,
      retries: new Retries(),
    }));
  }

  private report(
    exc: unknown,
    kind: "viewRefresh" | "notify" | "recordLoad" = "viewRefresh",
  ): void {
    // A closed space has no subscribers left to answer.
    if (this.closed) return;
    this.hooks.onError(
      new InternalError(kind, { cause: exc, records: this.config.table.name }),
    );
  }

  /**
   * Composes a ready answer, interned against the records and the trigger tables it was
   * built from. A kept answer gets no trigger events, so only the versions tell it that
   * a trigger table changed.
   */
  private composedOf(query: Query<P, K, D, V>, keys: Members<K, V>): D {
    const records = this.config.table.get(keys);
    const versions = (this.config.triggers ?? []).map((t) => t.version());
    const { composed } = query;
    if (
      composed != null &&
      array.equal(composed.records, records) &&
      array.equal(composed.versions, versions)
    )
      return composed.value;
    const apply = keys[project];
    const value = this.config.compose(
      apply == null ? records : records.map(apply),
      query.params,
    );
    query.composed = { records, versions, value };
    return value;
  }

  private cachedOf(query: Query<P, K, D, V>): Cached<D> | undefined {
    const { state } = query;
    if (state.variant === "ready") return this.composedOf(query, state.keys);
    if (state.variant === "deleted") {
      const tombstone = this.config.table.getTombstone(state.key);
      if (tombstone == null) return undefined;
      return this.deletedOf(tombstone, query.params);
    }
    return undefined;
  }

  private covers(entry: V, params: P): boolean {
    return this.config.covers?.(entry, params) !== false;
  }

  private triggersCover(params: P, members: readonly K[]): boolean {
    return (this.config.triggers ?? []).every(
      (t) => t.covers?.(params, members) !== false,
    );
  }

  /** Composes a rule-1 answer for a read with no live query, interned per entry,
   *  params, and trigger versions. A table replaces an entry on every content change,
   *  and a trigger table can change the answer with no change to the entry. */
  private entryAnswerOf(entry: V, params: P): D {
    if (typeof entry !== "object" || entry === null)
      return this.config.compose([entry], params);
    const hashed = hash(params);
    const versions = (this.config.triggers ?? []).map((t) => t.version());
    let perEntry = this.entryAnswers.get(entry);
    if (perEntry == null) {
      perEntry = new Map();
      this.entryAnswers.set(entry, perEntry);
    }
    const held = perEntry.get(hashed);
    if (held != null && array.equal(held.versions, versions)) return held.value;
    const value = this.config.compose([entry], params);
    perEntry.set(hashed, { versions, value });
    return value;
  }

  private deletedOf(tombstone: Deleted<V>, params: P): Deleted<D> {
    const hashed = hash(params);
    let perTombstone = this.corpses.get(tombstone);
    if (perTombstone == null) {
      perTombstone = new Map();
      this.corpses.set(tombstone, perTombstone);
    }
    return map.getOrInsert(
      perTombstone,
      hashed,
      () =>
        new Deleted(
          this.config.compose([tombstone.corpse], params),
          tombstone.deletedAt,
        ),
    );
  }

  /** Notifies subscribers when any of the keys is a member of the ready
   *  answer; otherwise just drops the memo so the next read recomposes. */
  private touchMembers(query: Query<P, K, D, V>, keys: K[]): void {
    query.composed = undefined;
    if (query.state.variant !== "ready") return;
    const { keys: members } = query.state;
    if (this.config.single === true && this.selected(query.params)) {
      if (!keys.includes(members[0])) return;
      if (this.deletedWhileFetched(members))
        query.state = { variant: "deleted", key: members[0] };
      else if (this.missedWhileFetched(members)) query.state = { variant: "unfetched" };
    } else {
      const current = new Set(members);
      if (!keys.some((key) => current.has(key))) return;
    }
    this.touch(query);
  }

  /** Notifies every subscriber with the query's current answer. */
  private touch(query: Query<P, K, D, V>): void {
    // A trigger's foreign table is an input the records do not carry, so an
    // event is the only signal that a composed answer changed.
    query.composed = undefined;
    if (query.handlers.size === 0) return;
    const result = this.cachedOf(query);
    const { state } = query;
    query.handlers.forEach((handler) => {
      try {
        if (state.variant === "error") handler(result, state.error);
        else handler(result);
      } catch (exc) {
        this.report(exc, "notify");
      }
    });
  }

  private settle(
    query: Query<P, K, D, V>,
    expected: QueryState<K, D, V>,
    next: QueryState<K, D, V>,
    basis: Basis,
  ): void {
    // A late promise resolution must not clobber a maintenance update.
    if (query.state !== expected) return;
    this.confirm(query, next, basis);
    this.drainRechecks(query);
    const { reconnected } = query;
    query.reconnected = false;
    if (next.variant === "error") {
      query.refetchOnSettle = false;
      if (reconnected === true && query.teardown != null) this.scheduleRefetch(query);
      return;
    }
    if (query.refetchOnSettle === true || reconnected === true) {
      query.refetchOnSettle = false;
      if (query.teardown != null) this.scheduleRefetch(query);
    }
    this.touch(query);
  }

  /** Publishes a fetch's answer, which covers every change before the fetch started. */
  private confirm(
    query: Query<P, K, D, V>,
    next: QueryState<K, D, V>,
    basis: Basis,
  ): void {
    query.state = next;
    query.vacated = false;
    if (next.variant === "error") return;
    query.basis = basis;
    if (!this.staleFor(query, basis)) query.stale = undefined;
  }

  /**
   * Replays membership changes a fetch in flight deferred. The fetch answers the query
   * as of when it ran, so a change that raced it would otherwise be lost under the keys
   * it publishes. Applies quietly: the settle that calls this notifies once for the
   * whole answer.
   */
  private drainRechecks(query: Query<P, K, D, V>): void {
    const pending = query.pendingRechecks;
    if (pending == null) return;
    query.pendingRechecks = undefined;
    this.applyRechecks(query, pending);
  }

  // Hydration leaves a tombstone in place, so a record deleted while its fetch was in
  // flight answers as a deletion rather than an empty record.
  private deletedWhileFetched(keys: K[]): boolean {
    const { table, single } = this.config;
    return (
      single === true && keys.length === 1 && table.status(keys[0]) === "tombstoned"
    );
  }

  // A key that the table does not hold after the fetch was deleted or dropped while the
  // fetch was in flight, so only a new fetch can answer.
  private missedWhileFetched(keys: K[]): boolean {
    const { table, single } = this.config;
    return single === true && keys.length === 1 && table.status(keys[0]) === "unknown";
  }

  private selected(params: P): boolean {
    return (
      this.config.triggers?.some((t: Source<P, K>) => t[membership]?.(params)) === true
    );
  }

  private begin(
    query: Query<P, K, D, V>,
    options?: FetchOptions,
  ): Selection | undefined {
    if (this.config.single !== true || !this.selected(query.params)) return;
    if (query.attempt != null) query.attempt.invalid = true;
    // A reset can detach a read that still has a caller waiting for its replacement.
    this.selectionStop ??= new AbortController();
    query.reconnected = false;
    query.attempt = new Selection(false, options?.signal, this.selectionStop);
    return query.attempt;
  }

  private fetch(query: Query<P, K, D, V>, options?: FetchOptions): Promise<D> {
    // This fetch covers what a pending refetch would confirm, and a refetch that fails
    // during this fetch would replace its loading state.
    if (query.refetchTimer != null) {
      clearTimeout(query.refetchTimer);
      query.refetchTimer = undefined;
    }
    query.refetchOnSettle = false;
    query.refetchRechecks = undefined;
    const basis = this.basis();
    query.generation++;
    const attempt = this.begin(query, options);
    const fail = (reason: unknown): never => {
      const error = errors.fromUnknown(reason);
      this.settle(query, loading, { variant: "error", error }, basis);
      if (attempt != null && query.attempt === attempt) {
        query.attempt = undefined;
        if (attempt.signal.aborted && query.handlers.size > 0)
          this.scheduleRefetch(query);
      }
      attempt?.signal.throwIfAborted();
      throw error;
    };
    const current = (): D | Promise<D> => {
      if (attempt?.signal.aborted === true) return fail(attempt.signal.reason);
      const { state } = query;
      if (state !== loading) {
        if (state.variant === "loading")
          return options?.signal == null
            ? state.promise
            : Selection.wait(state.promise, options.signal);
        if (state.variant === "error") throw state.error;
        if (state.variant === "deleted")
          throw new NotFoundError(`${this.config.name} was deleted`);
        if (state.variant === "ready") return this.composedOf(query, state.keys);
      }
      return this.fetch(query, options);
    };
    const read =
      attempt == null
        ? this.config.fetch(query.params, options)
        : Selection.wait(this.config.fetch(query.params, attempt), attempt.signal);
    const promise = read.then((keys) => {
      if (query.state !== loading && this.selected(query.params)) {
        if (attempt != null) return current();
        if (query.state.variant === "loading") return query.state.promise;
        if (query.state.variant === "error") throw query.state.error;
      }
      if (attempt != null) {
        if (attempt.signal.aborted) return fail(attempt.signal.reason);
        if (attempt.invalid) return attempt.delay(DEFAULT_DEBOUNCE).then(current, fail);
        query.attempt = undefined;
        try {
          attempt.check?.();
        } catch (error) {
          return fail(error);
        }
      }
      query.retries.reset();
      if (this.deletedWhileFetched(keys)) {
        this.settle(query, loading, { variant: "deleted", key: keys[0] }, basis);
        throw new NotFoundError(`${this.config.name} was deleted`);
      }
      if (query.state === loading && this.missedWhileFetched(keys)) {
        query.state = { variant: "unfetched" };
        return this.fetch(query, options);
      }
      this.settle(query, loading, { variant: "ready", keys }, basis);
      // The settle drains membership changes that raced the fetch, so the answer
      // comes off the query: the keys the fetch returned are already stale. A drain
      // that leaves the query unfetched asks the server again.
      const { state } = query;
      if (state.variant === "unfetched") return this.fetch(query, options);
      return this.composedOf(query, state.variant === "ready" ? state.keys : keys);
    }, fail);
    const loading: QueryState<K, D, V> = { variant: "loading", promise, basis };
    query.state = loading;
    return promise;
  }

  /**
   * Starts a fetch that subscribers have no caller for and that reads join. A not-found
   * for a key that the table holds as deleted is no failure: the table delivers the
   * deletion to subscribers.
   */
  private fetchUncovered(query: Query<P, K, D, V>): void {
    if (query.state.variant === "loading") return;
    this.fetch(query).catch((exc: unknown) => {
      const key = this.config.keyOf?.(query.params);
      const deleted = key != null && this.config.table.status(key) === "tombstoned";
      if (deleted && NotFoundError.matches(exc)) return;
      const wait = NotFoundError.matches(exc) ? undefined : this.retryWait(query, exc);
      if (wait == null) return this.report(exc);
      query.retrying = true;
      query.refetchTimer = setTimeout(() => {
        query.refetchTimer = undefined;
        this.fetchUncovered(query);
      }, wait.milliseconds);
    });
  }

  /**
   * Never rejects. A NotFound answers that nothing matches; any other failure keeps the
   * previous answer, stale, and is retried with growing delay.
   */
  private async refetch(query: Query<P, K, D, V>): Promise<void> {
    if (query.refetchTimer != null) {
      clearTimeout(query.refetchTimer);
      query.refetchTimer = undefined;
    }
    query.retrying = false;
    // An idle answer has no subscriber to refresh, so it waits for the next one.
    if (query.handlers.size === 0) {
      this.markStale(query);
      return;
    }
    const basis = this.basis();
    const generation = ++query.generation;
    const rechecks = new Set<K>();
    query.refetchRechecks = rechecks;
    const attempt = this.begin(query);
    let keys: Members<K, V>;
    try {
      keys =
        attempt == null
          ? await this.config.fetch(query.params)
          : await this.config.fetch(query.params, attempt);
      if (attempt != null) {
        if (query.attempt !== attempt || this.closed) return;
        query.attempt = undefined;
        if (attempt.invalid) {
          query.refetchRechecks = undefined;
          query.refetchOnSettle = false;
          if (query.handlers.size === 0) this.markStale(query);
          else this.scheduleRefetch(query);
          return;
        }
        attempt.check?.();
      }
    } catch (reason) {
      if (attempt != null && query.attempt === attempt) query.attempt = undefined;
      if (query.refetchRechecks === rechecks) query.refetchRechecks = undefined;
      if (query.generation !== generation) return;
      const error = errors.fromUnknown(reason);
      // A NotFound is the Core's answer that nothing matches, not a failure.
      if (NotFoundError.matches(error)) {
        const deleted = query.state.variant === "deleted";
        // A change that raced the refetch may make a match that the Core had not seen.
        const raced =
          rechecks.size > 0 || !array.equal(basis.versions, this.basis().versions);
        if (!deleted && raced) this.scheduleRefetch(query);
        else if (!deleted) {
          query.state = { variant: "error", error };
          this.touch(query);
        }
        this.refetchDeferred(query);
        return;
      }
      // A refetch revalidates an answer the caller already has. Failing to
      // confirm it is not grounds for taking it away, but reads stop trusting it.
      if (query.state.variant === "ready") {
        this.markStale(query);
        if (this.retryRefetch(query, reason)) return;
        if (
          reportsFailedRefetch(this.hooks, {
            subscribed: query.handlers.size > 0,
            covered: this.triggersCover(query.params, query.state.keys),
          })
        )
          this.report(reason);
        this.refetchDeferred(query);
        return;
      }
      // An answer that a failed fetch left in error, such as an uncovered record,
      // keeps its retries when a change refetches it during a retry wait.
      const failed = query.state.variant === "error";
      query.state = { variant: "error", error };
      if (failed) {
        if (this.retryRefetch(query, reason)) return;
        if (!this.closed && query.teardown != null && !isOffline(reason))
          this.report(reason);
      }
      this.refetchDeferred(query);
      return;
    }
    if (query.refetchRechecks === rechecks) query.refetchRechecks = undefined;
    if (query.generation !== generation) return;
    if (this.missedWhileFetched(keys)) {
      await this.refetch(query);
      return;
    }
    query.retries.reset();
    this.confirm(
      query,
      this.deletedWhileFetched(keys)
        ? { variant: "deleted", key: keys[0] }
        : { variant: "ready", keys },
      basis,
    );
    // The answer is as of when the Core ran the fetch, so a change that raced it
    // applies again.
    this.applyRechecks(query, rechecks);
    this.touch(query);
    this.refetchDeferred(query);
  }

  /**
   * Counts a refetch that failed with the Core reachable and schedules its retry, or
   * the refetch that a change deferred. A change during the retries keeps the count,
   * so a failure that lasts is reported. Returns false when the retries ran out.
   */
  private retryRefetch(query: Query<P, K, D, V>, reason: unknown): boolean {
    const wait = this.retryWait(query, reason);
    if (wait == null) return false;
    if (query.refetchOnSettle === true) {
      this.refetchDeferred(query);
      return true;
    }
    query.retrying = true;
    query.refetchTimer = setTimeout(() => {
      query.refetchTimer = undefined;
      void this.refetch(query);
    }, wait.milliseconds);
    return true;
  }

  /**
   * Counts a background fetch that failed with the Core reachable and returns the wait
   * before its retry, or undefined when it is not retried.
   */
  private retryWait(query: Query<P, K, D, V>, reason: unknown): TimeSpan | undefined {
    if (this.closed || query.teardown == null || isOffline(reason)) return undefined;
    return query.retries.fail();
  }

  /** Schedules the refetch that a change during the ended refetch deferred. */
  private refetchDeferred(query: Query<P, K, D, V>): void {
    if (query.refetchOnSettle !== true) return;
    query.refetchOnSettle = false;
    if (query.teardown != null) this.scheduleRefetch(query);
  }

  /** The connection epoch, or null when change delivery is off. */
  private liveEpoch(): number | null {
    if (this.hooks.maintained?.() === false) return null;
    const epoch = this.hooks.epoch?.() ?? 1;
    return epoch === 0 ? null : epoch;
  }

  private basis(): Basis {
    const { table, triggers = [] } = this.config;
    const versions = [table.version(), ...triggers.map((t) => t.version())];
    return { epoch: this.liveEpoch(), versions, mark: this.marks };
  }

  private markStale(query: Query<P, K, D, V>): void {
    query.stale = ++this.marks;
  }

  /** The basis of the fetch in flight, or else of the fetch behind the answer. */
  private fetchBasis(query: Query<P, K, D, V>): Basis | undefined {
    return query.state.variant === "loading" ? query.state.basis : query.basis;
  }

  /** Returns whether a stale mark came after the fetch behind basis started. */
  private staleFor(
    query: Query<P, K, D, V>,
    basis: Basis | undefined = this.fetchBasis(query),
  ): boolean {
    return query.stale != null && (basis == null || query.stale > basis.mark);
  }

  /**
   * Returns whether a change may have reached the answer, or the fetch in flight,
   * without the query seeing it: the query was marked stale, change delivery was off
   * or reconnected, or a table that feeds the answer changed.
   */
  private unobserved(query: Query<P, K, D, V>): boolean {
    const basis = this.fetchBasis(query);
    if (basis == null || basis.epoch == null || this.staleFor(query, basis))
      return true;
    const now = this.basis();
    return basis.epoch !== now.epoch || !array.equal(basis.versions, now.versions);
  }

  private scheduleRefetch(query: Query<P, K, D, V>): void {
    // A fetch in flight can predate the change, and a refetch that starts before it
    // settles drops its answer. So the change refetches once the fetch ends.
    if (query.state.variant === "loading" || query.refetchRechecks != null) {
      query.refetchOnSettle = true;
      return;
    }
    // A set timer stays, so a steady stream of changes cannot hold the refetch off. A
    // change refetches after the debounce, not after the wait of a retry.
    if (query.refetchTimer != null) {
      if (query.retrying !== true) return;
      clearTimeout(query.refetchTimer);
    }
    query.retrying = false;
    query.refetchTimer = setTimeout(() => {
      query.refetchTimer = undefined;
      void this.refetch(query);
    }, DEFAULT_DEBOUNCE.milliseconds);
  }

  private isServerComputed(params: P): boolean {
    const { serverFields, serverComputed } = this.config;
    if (serverComputed?.(params) === true) return true;
    if (serverFields == null || serverFields.length === 0) return false;
    if (typeof params !== "object" || params === null) return false;
    const limited = this.limitOf(params) != null;
    return Object.entries(params).some(
      ([field, value]) =>
        value != null &&
        serverFields.includes(field) &&
        !(limited && field === "limit"),
    );
  }

  /** The query's positive `limit`, when the space evaluates `limit` on the server. */
  private limitOf(params: P): number | null {
    if (this.config.serverFields?.includes("limit") !== true) return null;
    if (typeof params !== "object" || params === null) return null;
    if (!("limit" in params) || typeof params.limit !== "number") return null;
    return params.limit > 0 ? params.limit : null;
  }

  private maintain(query: Query<P, K, D, V>): void {
    const teardown: destructor.Destructor[] = [];
    query.teardown = teardown;
    const { table, keyOf, matches, triggers } = this.config;
    const { params } = query;
    const key = keyOf?.(params);
    const entry = key == null ? undefined : table.get(key);
    // Rules 2 and 3 build membership from events, and none reached the answer or the
    // fetch in flight before now, so it is reconfirmed when one may have. Rule 1
    // re-seeds from the table below and needs no network, unless the entry does not
    // cover the query.
    const { variant } = query.state;
    if (
      (variant === "ready" || variant === "loading") &&
      (key == null || (entry != null && !this.covers(entry, params))) &&
      this.unobserved(query)
    ) {
      this.markStale(query);
      this.scheduleRefetch(query);
    }

    // A keys-only query whose members the table already holds seeds a ready answer:
    // rules 2 and 3 gate notifications on a ready state, so without the seed an
    // answer getCached composes would look live while never updating.
    const composableKeys = this.config.keysOf?.(params);
    if (
      composableKeys != null &&
      query.state.variant !== "loading" &&
      query.state.variant !== "ready"
    ) {
      const members = this.composableMembersOf(composableKeys);
      if (members != null) {
        query.state = { variant: "ready", keys: members };
        this.touch(query);
      }
    }

    if (this.isServerComputed(params) || (key == null && matches == null)) {
      // Rule 3: server-computed. Any change triggers a throttled wholesale refetch, and
      // membership is never patched locally. A change to a current member's entry
      // notifies immediately, so optimistic writes render without waiting on the
      // refetch.
      teardown.push(
        table.subscribeBatch((events) => {
          if (events.some(isChange)) this.scheduleRefetch(query);
          this.touchMembers(
            query,
            events.map((event) => event.key),
          );
        }),
      );
      triggers?.forEach((t: Source<P, K>) =>
        teardown.push(
          t.attach(
            params,
            (result) => {
              if (result === "refetch") {
                if (query.attempt != null && t[membership]?.(params) === true)
                  query.attempt.invalid = true;
                return this.scheduleRefetch(query);
              }
              if (t.contentOnly !== true) this.scheduleRefetch(query);
              this.touchMembers(query, result);
            },
            () => membersOf(query),
          ),
        ),
      );
      return;
    }

    if (key != null) {
      // Rule 1: exact-key — track one entry; deletion flips the answer. An entry
      // already in the table answers the query without a fetch. The state is a
      // cache of the table's presence for this key and goes stale while
      // unsubscribed (a delete observed, then a recreate), so maintenance
      // re-seeds from the table instead of trusting the last answer. A loading
      // query owns an in-flight promise its own settle will resolve.
      if (query.state.variant !== "loading") {
        const status = table.status(key);
        if (status === "present" && query.state.variant !== "ready")
          if (this.covers(table.get(key) as V, params)) {
            query.state = { variant: "ready", keys: [key] };
            this.touch(query);
          } else this.fetchUncovered(query);
        else if (status === "tombstoned" && query.state.variant !== "deleted") {
          query.state = { variant: "deleted", key };
          this.touch(query);
        }
      }
      teardown.push(
        table.subscribe((event) => {
          if (event.variant === "set") {
            const { variant } = query.state;
            if (variant !== "ready" && !this.covers(event.value, params)) {
              this.fetchUncovered(query);
              return;
            }
            query.state = { variant: "ready", keys: [key] };
          } else
            query.state =
              table.status(key) === "tombstoned"
                ? { variant: "deleted", key }
                : { variant: "unfetched" };
          this.touch(query);
        }, key),
      );
      triggers?.forEach((t) =>
        teardown.push(
          t.attach(
            params,
            (result) => {
              if (result === "refetch") return this.scheduleRefetch(query);
              if (result.includes(key) && query.state.variant === "ready")
                this.touch(query);
            },
            () => membersOf(query),
          ),
        ),
      );
      return;
    }

    // Rule 2: client-checkable — admit/evict exactly against `matches`.
    teardown.push(
      table.subscribeBatch((events) =>
        this.recheckKeys(
          query,
          events.map((event) => event.key),
        ),
      ),
    );
    triggers?.forEach((t) =>
      teardown.push(
        t.attach(
          params,
          (result) => {
            if (result === "refetch") return this.scheduleRefetch(query);
            void this.recheckMany(query, result);
          },
          () => membersOf(query),
        ),
      ),
    );
  }

  /**
   * Applies membership rechecks for the given keys against the table's current entries,
   * without notifying. Admissions append in iteration order up to the query's limit. In
   * a single space, evicting the last member flips the query to deleted or unfetched,
   * and admitting a second member flips it to unfetched. A deleted answer admits like
   * an empty one. Returns whether the answer changed: membership moved, or a member's
   * content was touched.
   */
  private applyRechecks(query: Query<P, K, D, V>, keys: Iterable<K>): boolean {
    const { state } = query;
    if (state.variant === "loading") {
      const pending = (query.pendingRechecks ??= new Set<K>());
      for (const key of keys) pending.add(key);
      return false;
    }
    if (state.variant !== "ready" && state.variant !== "deleted") return false;
    const changed = new Set(keys);
    changed.forEach((key) => query.refetchRechecks?.add(key));
    const { table, matches, single } = this.config;
    const members = state.variant === "ready" ? state.keys : [];
    const memberSet = new Set(members);
    const admitted: K[] = [];
    let lastEvicted: K | null = null;
    let touched = false;
    let undecided = false;
    for (const key of changed) {
      const entry = table.get(key);
      const matched = entry == null ? false : matches!(entry, query.params);
      if (matched == null) {
        undecided = true;
        touched ||= memberSet.has(key);
        continue;
      }
      if (matched === memberSet.has(key)) {
        touched ||= matched;
        continue;
      }
      if (matched) {
        memberSet.add(key);
        admitted.push(key);
      } else {
        memberSet.delete(key);
        lastEvicted = key;
      }
    }
    if (undecided) this.scheduleRefetch(query);
    if (admitted.length === 0 && lastEvicted == null) return touched;
    const limit = this.limitOf(query.params);
    const kept = members.filter((k) => memberSet.has(k));
    const room = limit == null ? admitted.length : limit - kept.length;
    if (lastEvicted == null && room <= 0) return touched;
    const next = [...kept, ...admitted.slice(0, room)];
    // A full answer may leave out matches, so only the server can fill a vacated slot.
    if (
      limit != null &&
      next.length < limit &&
      (query.vacated === true || members.length >= limit)
    ) {
      query.vacated = true;
      this.scheduleRefetch(query);
    }
    if (single === true && next.length === 0 && lastEvicted != null)
      query.state =
        table.status(lastEvicted) === "tombstoned"
          ? { variant: "deleted", key: lastEvicted }
          : { variant: "unfetched" };
    else if (single === true && next.length > 1) query.state = { variant: "unfetched" };
    else query.state = { variant: "ready", keys: next };
    return true;
  }

  /** Applies rechecks for the keys, then notifies once when anything changed. */
  private recheckKeys(query: Query<P, K, D, V>, keys: Iterable<K>): void {
    if (this.applyRechecks(query, keys)) this.touch(query);
  }

  /** Missing records are expected during backfill; other failures are reported. */
  private async recheckMany(query: Query<P, K, D, V>, keys: K[]): Promise<void> {
    const { table } = this.config;
    this.recheckKeys(query, keys);
    const missing = keys.filter((key) => table.status(key) === "unknown");
    if (missing.length === 0) return;
    // Retrieve per key so one deleted record cannot block the survivors. The table
    // batches these requests and retries them separately if a key is missing.
    const results = await Promise.allSettled(
      missing.map(async (key) => await table.retrieve([key])),
    );
    results.forEach((result) => {
      if (result.status === "rejected" && !NotFoundError.matches(result.reason))
        this.report(result.reason, "recordLoad");
    });
    this.recheckKeys(query, missing);
  }
}

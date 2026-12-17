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
  timer,
  type TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";

import { DisconnectedError, InternalError, ValidationError } from "@/errors";
import { isOffline } from "@/query/offline";
import { hash, type Trigger } from "@/query/query";
import { Retries } from "@/query/retry";
import { membership, type Predicate, project, type Projected } from "@/query/selection";
import { space } from "@/query/space";
import {
  type Answer,
  answerOf,
  isChange,
  type Keyed,
  type Table,
  type TableEvent,
} from "@/query/table";
import type { Data, FetchOptions, Params } from "@/query/types";

/** The most records a search returns. */
export const MAX_SEARCH_LIMIT = 1000;

/** A window of a list: its records in list order, and where the window ends. */
export interface Window<D extends Data, C> {
  /** The records in the window, in list order. */
  records: D[];
  /**
   * The cursor of the last record fetched, or null when the window holds every match.
   * A match that sorts past it waits for {@link List.more}.
   */
  end: C | null;
}

/**
 * Receives the new window of a list. `undefined` means the window was discarded; the
 * next read fetches it again.
 */
export interface WindowHandler<D extends Data, C> {
  (window: Window<D, C> | undefined): void;
}

/**
 * A live window over the records that match a query, in the query's order. Every list
 * of one query, apart from its limit, shares one window: the largest that any reader
 * asked for. A search is a list too, in relevance order.
 */
export interface List<D extends Data, C> {
  /**
   * Returns the window, grown to at least the query's limit, or to every match when the
   * query sets none. Serves the cache while the window is maintained, and fetches
   * otherwise.
   */
  retrieve: (options?: FetchOptions) => Promise<Window<D, C>>;
  /**
   * Fetches up to n matches past the window's end and adds them. A search instead
   * fetches its window again, at least doubled, up to {@link MAX_SEARCH_LIMIT}
   * records. Fetches nothing when the window holds every match.
   */
  more: (n: number, options?: FetchOptions) => Promise<Window<D, C>>;
  /**
   * Returns the window without touching the network, or undefined before a fetch, when
   * a trigger does not cover the window, or when the window's fetches stopped short of
   * the list's limit.
   */
  getCached: () => Window<D, C> | undefined;
  /**
   * Returns whether the query matches the cached record of key, with no network. Null
   * when the cache holds no record of key, or only the Core can match the query.
   */
  matches: (key: record.Key) => boolean | null;
  /**
   * Subscribes to changes in the window. The window is maintained while a subscriber
   * exists, and for a grace window after the last one leaves. A window that stops short
   * of the list's limit does not reach the handler. Returns a destructor that
   * unsubscribes. After the lists close, it subscribes nothing.
   */
  onChange: (handler: WindowHandler<D, C>) => destructor.Destructor;
}

/** The fields of a query that a list reads. */
export interface Query<O, C> {
  limit?: number;
  order?: O;
  after?: C;
  searchTerm?: string;
}

/**
 * Declaration of the lists of one table. A list whose query only the Core can check is
 * a search: any change in the table fetches its window again. Every other list keeps
 * its window from changes, with no network.
 */
export interface Config<
  Q extends Query<O, C> & { readonly [key: string]: Params },
  D extends Data,
  K extends record.Key,
  V extends Keyed<K>,
  C,
  O,
> {
  /** Resource name used in error messages, e.g. "range". */
  name: string;
  /** The table owning the records of the lists. */
  table: Table<K, V>;
  /**
   * Fetches the records that match the query from the Core: in its order, past its
   * cursor, and up to its limit.
   */
  fetch: (query: Q, options?: FetchOptions) => Promise<V[] | Answer<V>>;
  /** Assembles a record of the window at read time. */
  compose: (record: V, query: Q) => D;
  /**
   * Whether a record satisfies the query. Pure; no network. Null when the client cannot
   * decide the record, which fetches the window again. Absent, every list is a search.
   */
  matches?: (record: V, query: Q) => boolean | null;
  /** Whether only the Core can check the query, such as a regex. */
  serverComputed?: (query: Q) => boolean;
  /**
   * The keys of a query that addresses keys and nothing else, or null for any other
   * query. A window of such a query composes from the table, with no fetch, when the
   * table knows every key.
   */
  keysOf?: (query: Q) => K[] | null;
  /** Returns the position of a record in the order, or in storage order when absent. */
  cursor: (record: V, order?: O) => C;
  /** Orders two positions as the Core walks them. */
  compare: (a: C, b: C, order?: O) => number;
  /** Foreign tables whose changes reach the records of the windows. */
  triggers?: Array<Trigger<Q, K>>;
}

interface Seen {
  /** The versions of the table and of each trigger's table. */
  versions: number[];
  /** Null while the stream does not maintain the tables. */
  epoch: number | null;
}

// The Core can answer before a link changes and deliver the page after the change.
class Selection {
  invalid = false;
  readonly stop = new AbortController();
  readonly signal: AbortSignal;

  constructor(
    readonly growing: boolean,
    signal?: AbortSignal,
  ) {
    this.signal =
      signal == null ? this.stop.signal : AbortSignal.any([signal, this.stop.signal]);
  }

  static async wait<T>(result: Promise<T>, signal: AbortSignal): Promise<T> {
    const { promise, reject } = Promise.withResolvers<never>();
    const abort = () => reject(signal.reason);
    if (signal.aborted) abort();
    else signal.addEventListener("abort", abort);
    try {
      return await Promise.race([result, promise]);
    } finally {
      signal.removeEventListener("abort", abort);
      signal.throwIfAborted();
    }
  }

  async delay(): Promise<void> {
    const pause = timer.start(space.DEFAULT_DEBOUNCE);
    try {
      await Selection.wait(pause.expired, this.signal);
    } finally {
      pause.cancel();
    }
  }
}

interface Entry<Q, K extends record.Key, D extends Data, V, C> {
  /** The query without its limit and cursor. */
  query: Q;
  /** Whether only the Core can order and match the window, as in a search. */
  ranked: boolean;
  /** The window's keys, in list order. */
  keys: K[];
  project?: Map<K, (record: V) => V>;
  selection?: Selection;
  end: C | null;
  /** How many records the fetches of the window returned, up to its end. */
  covered: number;
  fetched: boolean;
  /** The largest limit a reader asked for: Infinity for every match, 0 before any. */
  limit: number;
  /** The limit of the ranked fetch behind the window. */
  searchLimit?: number;
  /** The subscribers of the window, with the limit each one reads. */
  handlers: Map<WindowHandler<D, C>, number | undefined>;
  /** The list handles of the window, by the limit they ask for. */
  lists: Map<number | undefined, List<D, C>>;
  /** Present exactly while the window is maintained. */
  teardown?: destructor.Destructor;
  idleSince?: TimeStamp;
  /** The last fetch queued. Fetches of one window run one at a time. */
  queue: Promise<unknown>;
  /** Counts resets. A fetch applies only in the generation it started in. */
  generation: number;
  /** Keys that changed while a fetch was in flight, set only during one. */
  rechecks?: Set<K>;
  /** Set while the window ingests its own fetch, so its events skip the window. */
  ingesting: boolean;
  /** Set when the window may have missed a change. The next read fetches it. */
  stale: boolean;
  /** The table versions and epoch when the window stopped seeing changes. */
  seen?: Seen;
  refetchTimer?: ReturnType<typeof setTimeout>;
  /** Set while the refetch timer runs a retry, not a change. */
  retrying?: boolean;
  /** Counts the background refetches that failed since a fetch last succeeded. */
  retries: Retries;
  composed?: {
    records: V[];
    keys: K[];
    end: C | null;
    versions: number[];
    value: Window<D, C>;
  };
  /**
   * The composed record of each member and the table record it came from. A member
   * keeps its composed record until its table record or a watched table changes it.
   * Only a maintained window holds it, since an unmaintained one misses those changes.
   */
  composedByKey?: Map<K, { source: V; value: D }>;
  /** The window last delivered to the handlers. */
  delivered?: Window<D, C>;
}

/**
 * The lists of one table: windows of records in a declared order, kept current from
 * table changes while subscribed. Records stay in the table, so a window holds only
 * keys and its content cannot diverge from the record cache.
 */
export class Lists<
  Q extends Query<O, C> & { readonly [key: string]: Params },
  D extends Data,
  K extends record.Key,
  V extends Keyed<K>,
  C,
  O,
> {
  private readonly entries = new Map<string, Entry<Q, K, D, V, C>>();
  private readonly config: Config<Q, D, K, V, C, O>;
  private readonly hooks: space.Hooks & { onError: (error: Error) => void };
  private readonly detachEpoch?: destructor.Destructor;
  private readonly detachMissed?: destructor.Destructor;
  private readonly release: destructor.Destructor;
  private readonly grace: TimeSpan;
  private readonly clock: () => TimeStamp;
  private sweepTimer?: ReturnType<typeof setTimeout>;
  private closed = false;

  constructor(config: Config<Q, D, K, V, C, O>, hooks: space.Hooks = {}) {
    this.config = config;
    this.hooks = { ...hooks, onError: hooks.onError ?? console.error };
    this.grace = hooks.teardownGrace ?? space.DEFAULT_TEARDOWN_GRACE;
    this.clock = hooks.clock ?? (() => TimeStamp.now());
    this.release = config.table.hold({
      held: () => this.held(),
      drop: (keys) => this.drop(keys),
      written: (keys) => this.written(keys),
    });
    const refetchAll = (): void =>
      this.entries.forEach((entry) => {
        if (entry.selection != null) {
          entry.selection.invalid = true;
          return;
        }
        entry.stale = true;
        if (entry.teardown != null) this.scheduleRefetch(entry);
      });
    this.detachEpoch = hooks.onEpoch?.((epoch) => {
      // The fresh stream's own epoch refetches after a reset, not the reset itself.
      if (epoch !== 0) refetchAll();
    });
    this.detachMissed = hooks.onMissed?.(refetchAll);
  }

  /**
   * Returns the list of the records that match the query. Equal queries return the same
   * list, so a reader can key a subscription on it.
   */
  list(query: Q): List<D, C> {
    const { limit, after: _after, ...rest } = query;
    if (limit != null && limit <= 0)
      throw new ValidationError(`a ${this.config.name} list needs a positive limit`);
    const base = (
      rest.searchTerm === "" ? { ...rest, searchTerm: undefined } : rest
    ) as Q;
    const entry = this.ensure(base);
    return map.getOrInsert(entry.lists, limit, () => ({
      retrieve: async (options) => await this.retrieve(entry, limit, options),
      more: async (n, options) => await this.more(entry, n, options),
      getCached: () => {
        const window = this.cachedOf(entry);
        return window != null && this.triggersCover(entry) && this.covers(entry, limit)
          ? window
          : undefined;
      },
      matches: (key) => {
        const record = this.config.table.get(key as K);
        if (record == null || entry.ranked) return null;
        return this.config.matches?.(record, entry.query) ?? null;
      },
      onChange: (handler) => this.subscribe(entry, limit, handler),
    }));
  }

  /**
   * Discards every window and notifies subscribers that their window was discarded, so
   * the next read fetches it again. Maintenance stays mounted. Called by the cache when
   * the cluster behind the connection is replaced.
   */
  reset(): void {
    this.entries.forEach((entry) => {
      this.clearRefetch(entry);
      entry.generation++;
      entry.retries.reset();
      entry.keys = [];
      entry.end = null;
      entry.fetched = false;
      entry.project = undefined;
      entry.searchLimit = undefined;
      entry.stale = false;
      entry.composed = undefined;
      entry.composedByKey = undefined;
      this.deliver(entry);
    });
  }

  /**
   * Fetches again, after a short wait, each window whose query the predicate accepts.
   * For changes the table cannot see, such as a record the caller may not read.
   */
  refetchMatching(predicate: (query: Q) => boolean): void {
    this.entries.forEach((entry) => {
      if (predicate(entry.query)) this.scheduleRefetch(entry);
    });
  }

  /** Detaches every subscription. Windows and handlers are dropped. */
  close(): void {
    this.closed = true;
    this.detachEpoch?.();
    this.detachMissed?.();
    this.release();
    if (this.sweepTimer != null) clearTimeout(this.sweepTimer);
    this.sweepTimer = undefined;
    this.entries.forEach((entry) => {
      entry.selection?.stop.abort(new DisconnectedError("The client is closed."));
      this.teardown(entry);
      entry.handlers.clear();
    });
    this.entries.clear();
  }

  /** The keys of every maintained window. */
  private *held(): Iterable<K> {
    for (const { teardown, keys } of this.entries.values())
      if (teardown != null) yield* keys;
  }

  /** Discards each unmaintained window that holds a dropped record. */
  private drop(keys: ReadonlySet<K>): void {
    this.entries.forEach((entry) => {
      if (entry.teardown != null || !entry.keys.some((key) => keys.has(key))) return;
      entry.keys = [];
      entry.end = null;
      entry.fetched = false;
      entry.project = undefined;
      entry.searchLimit = undefined;
      entry.composed = undefined;
      entry.composedByKey = undefined;
    });
  }

  /**
   * Places the written keys in each maintained window again. A fetch that the Core
   * answers before it commits a write misses the key, and the commit can leave the
   * record as it was, so no change reaches the window.
   */
  private written(keys: readonly K[]): void {
    this.entries.forEach((entry) => {
      if (entry.teardown != null) this.changed(entry, keys);
    });
  }

  private ensure(query: Q): Entry<Q, K, D, V, C> {
    const hashed = hash(query);
    return map.getOrInsert(this.entries, hashed, () => {
      const { matches, serverComputed } = this.config;
      return {
        query,
        ranked:
          matches == null ||
          query.searchTerm != null ||
          serverComputed?.(query) === true,
        keys: [],
        end: null,
        covered: 0,
        fetched: false,
        limit: 0,
        handlers: new Map(),
        lists: new Map(),
        queue: Promise.resolve(),
        generation: 0,
        ingesting: false,
        stale: false,
        retries: new Retries(),
      };
    });
  }

  private async retrieve(
    entry: Entry<Q, K, D, V, C>,
    limit: number | undefined,
    options?: FetchOptions,
  ): Promise<Window<D, C>> {
    entry.limit = Math.max(entry.limit, limit ?? Infinity);
    void space.startStreaming(this.hooks, (exc) => this.report(exc));
    return await this.enqueue(entry, options, async () => {
      if (!this.trusted(entry) || (entry.ranked && this.searchShort(entry)))
        await this.replace(entry, options);
      else if (entry.end != null && (limit == null || entry.keys.length < limit))
        await this.extend(
          entry,
          limit == null ? undefined : limit - entry.keys.length,
          options,
        );
      return this.windowOf(entry);
    });
  }

  private async more(
    entry: Entry<Q, K, D, V, C>,
    n: number,
    options?: FetchOptions,
  ): Promise<Window<D, C>> {
    return await this.enqueue(entry, options, async () => {
      if (n <= 0) return this.windowOf(entry);
      if (entry.query.searchTerm == null && this.selected(entry)) {
        if (this.trusted(entry) && entry.end == null) return this.windowOf(entry);
        entry.limit = Math.max(entry.limit, entry.covered + n);
        await this.replace(entry, options, false, n);
      } else if (!this.trusted(entry)) {
        entry.limit = Math.max(entry.limit, entry.keys.length + n);
        await this.replace(entry, options);
      } else if (entry.end != null)
        if (entry.ranked) {
          const searchLimit = entry.searchLimit ?? 0;
          entry.limit = Math.min(
            Math.max(searchLimit + n, 2 * searchLimit),
            MAX_SEARCH_LIMIT,
          );
          if (entry.limit > searchLimit) await this.replace(entry, options);
        } else await this.extend(entry, n, options);
      return this.windowOf(entry);
    });
  }

  /** Whether the window is current: fetched, maintained, and with no missed change. */
  private trusted(entry: Entry<Q, K, D, V, C>): boolean {
    return (
      entry.fetched &&
      entry.teardown != null &&
      !entry.stale &&
      this.hooks.maintained?.() !== false
    );
  }

  /** Whether a reader asked a search for more records than its fetch returned. */
  private searchShort(entry: Entry<Q, K, D, V, C>): boolean {
    if (entry.end == null) return false;
    return entry.limit > (entry.searchLimit ?? Infinity);
  }

  private selected(entry: Entry<Q, K, D, V, C>): boolean {
    return (
      entry.ranked &&
      this.config.triggers?.some((t: Trigger<Q, K> & Predicate<Q>) =>
        t[membership]?.(entry.query),
      ) === true
    );
  }

  /** Runs the task after every fetch queued before it. The queue never rejects. */
  private async enqueue<T>(
    entry: Entry<Q, K, D, V, C>,
    options: FetchOptions | undefined,
    task: () => Promise<T>,
  ) {
    const signal =
      options?.signal != null && this.selected(entry) ? options.signal : undefined;
    // Cancel a queued reader without releasing the next one ahead of the active read.
    const run = entry.queue.then(
      signal == null
        ? task
        : () => {
            signal.throwIfAborted();
            return task();
          },
    );
    entry.queue = run.catch(() => undefined);
    return await (signal == null ? run : Selection.wait(run, signal));
  }

  /** Fetches the window from its start, replacing it. */
  private async replace(
    entry: Entry<Q, K, D, V, C>,
    options?: FetchOptions,
    background = false,
    more?: number,
  ): Promise<void> {
    this.clearRefetch(entry);
    const { ranked } = entry;
    // A refetch keeps the records that more added. A page that fills its size shows no
    // end, so a window that holds every match asks for one more to stay whole.
    const whole = !ranked && entry.fetched && entry.end == null;
    const size = finite(
      ranked ? entry.limit : Math.max(entry.limit, entry.keys.length + (whole ? 1 : 0)),
    );
    const selected = this.selected(entry);
    if (selected && this.closed) throw new DisconnectedError("The client is closed.");
    if (selected && background && entry.handlers.size === 0) return;
    const pending = selected ? new Selection(more != null, options?.signal) : undefined;
    // A selected page can reuse a current prefix until a change invalidates it.
    let after = more != null && this.trusted(entry) ? entry.end : null;
    if (pending != null) entry.selection = pending;
    let page;
    try {
      for (;;) {
        pending?.signal.throwIfAborted();
        const { generation } = entry;
        entry.stale = false;
        page = await this.page(
          entry,
          after == null
            ? { ...entry.query, limit: size }
            : { ...entry.query, after, limit: more },
          options,
        );
        pending?.signal.throwIfAborted();
        if (pending?.invalid === true) {
          if (background) return this.scheduleRefetch(entry);
          // The explicit read owns the queue. Coalesce each wave before asking again.
          await pending.delay();
          pending.invalid = false;
          after = null;
          continue;
        }
        if (pending == null || (generation === entry.generation && page != null)) break;
        after = null;
      }
    } catch (exc) {
      entry.stale = true;
      if (pending != null && options?.signal?.aborted === true && !this.closed)
        this.scheduleRefetch(entry);
      pending?.signal.throwIfAborted();
      throw errors.fromUnknown(exc);
    } finally {
      if (pending != null) entry.selection = undefined;
    }
    // A reset discarded the window, so the read goes to the new cluster.
    if (page == null) return await this.replace(entry, options, background);
    entry.retries.reset();
    entry.fetched = true;
    entry.end = this.endOf(entry, page.records, after == null ? size : more);
    entry.covered = (after == null ? 0 : entry.covered) + page.records.length;
    if (ranked) {
      entry.searchLimit = after == null ? size : entry.covered;
      const keys = page.records.map(({ key }) => key);
      entry.keys = after == null ? keys : entry.keys.concat(keys);
      if (after == null) entry.project = undefined;
      const apply = page[project];
      if (apply != null) {
        entry.project ??= new Map();
        for (const key of keys) entry.project.set(key, apply);
        if (after == null) {
          entry.composed = undefined;
          entry.composedByKey = undefined;
        }
      }
      // Only the Core can place a change that landed during the fetch.
      if (page.rechecks.size > 0) this.scheduleRefetch(entry);
    } else {
      entry.keys = [];
      this.admitPage(entry, page);
    }
    this.deliver(entry);
  }

  /** Fetches up to n records past the window's end, or every one when n is absent. */
  private async extend(
    entry: Entry<Q, K, D, V, C>,
    n: number | undefined,
    options?: FetchOptions,
  ): Promise<void> {
    const after = entry.end as C;
    const page = await this.page(entry, { ...entry.query, after, limit: n }, options);
    if (page == null) return await this.replace(entry, options);
    entry.end = this.endOf(entry, page.records, n);
    entry.covered += page.records.length;
    this.admitPage(entry, page);
    entry.limit = Math.max(entry.limit, entry.keys.length);
    this.deliver(entry);
  }

  /**
   * Fetches one page and writes it into the table. Returns null when a reset discarded
   * the window while the fetch was in flight. The returned rechecks hold the keys that
   * changed during the fetch, which the page may predate.
   */
  private async page(
    entry: Entry<Q, K, D, V, C>,
    query: Q,
    options?: FetchOptions,
  ): Promise<Projected<{ records: V[]; rechecks: Set<K> }, V> | null> {
    const { table, fetch } = this.config;
    const { generation } = entry;
    const rechecks = entry.rechecks ?? new Set<K>();
    entry.rechecks = rechecks;
    // A change that lands during the fetch reaches no unmaintained window.
    const before = this.seen();
    const maintenance = entry.teardown;
    return await table.track(async (since) => {
      let answer: Projected<Answer<V>, V>;
      try {
        const result = fetch(query, options);
        answer = answerOf(
          await (entry.selection == null
            ? result
            : Selection.wait(result, entry.selection.signal)),
        );
      } finally {
        if (entry.rechecks === rechecks) entry.rechecks = undefined;
      }
      if (entry.generation !== generation || entry.selection?.invalid === true)
        return null;
      const { records, seq } = answer;
      if (entry.selection != null && query.after != null) {
        const keys = new Set(entry.keys);
        const { cursor, compare } = this.config;
        let previous: C = query.after;
        const crossed = records.some((record) => {
          const next = cursor(record, query.order);
          if (compare(previous, next, query.order) >= 0) return true;
          keys.add(record.key);
          previous = next;
          return false;
        });
        if (
          crossed ||
          !this.trusted(entry) ||
          keys.size !== entry.covered + records.length ||
          entry.keys.some((key) => table.get(key) == null)
        ) {
          entry.selection.invalid = true;
          return null;
        }
      }
      const missed = !unchanged(before, this.seen());
      entry.ingesting = true;
      try {
        table.ingest(records, { since, seq });
      } finally {
        entry.ingesting = false;
      }
      if (entry.teardown == null) entry.seen = missed ? before : this.seen();
      // Maintenance that began during the fetch saw no change from before it began.
      else if (entry.teardown !== maintenance && missed) this.scheduleRefetch(entry);
      if (answer[project] != null)
        return { records, rechecks, [project]: answer[project] };
      return { records, rechecks };
    });
  }

  private endOf(entry: Entry<Q, K, D, V, C>, records: V[], limit?: number): C | null {
    const last = records.at(-1);
    if (limit == null || records.length < limit || last == null) return null;
    const ordered =
      !entry.ranked || (entry.query.searchTerm == null && this.selected(entry));
    return this.config.cursor(last, ordered ? entry.query.order : undefined);
  }

  /**
   * Admits a page, the keys that changed while it was in flight, and the keys with
   * local edits. The Core answers without those edits, so the client places each one
   * that it can match.
   */
  private admitPage(
    entry: Entry<Q, K, D, V, C>,
    { records, rechecks }: { records: V[]; rechecks: Set<K> },
  ): void {
    const { table, matches } = this.config;
    const keys = records.map(({ key }) => key);
    const edited = [...table.overlaid()].filter((key) => {
      const record = table.get(key);
      return record != null && matches?.(record, entry.query) != null;
    });
    this.admit(entry, [...keys, ...rechecks, ...edited], new Set(keys));
  }

  /**
   * Places each changed key in the window: at its sorted place when its record matches
   * and sorts at or before the end, and out of the window otherwise. The Core vouches
   * for the keys in fetched, so the client's undecided match admits them. Returns
   * whether the window changed.
   */
  private admit(
    entry: Entry<Q, K, D, V, C>,
    keys: Iterable<K>,
    fetched?: Set<K>,
  ): boolean {
    const { table } = this.config;
    const changed = new Set(keys);
    const kept = entry.keys.filter((key) => !changed.has(key));
    let moved = kept.length !== entry.keys.length;
    for (const key of changed) {
      const record = table.get(key);
      if (record == null || !this.qualifies(entry, record, fetched?.has(key) === true))
        continue;
      kept.splice(this.placeOf(entry, kept, record), 0, key);
      moved = true;
    }
    entry.keys = kept;
    return moved;
  }

  /**
   * Admits the keys of a change. A window that the change leaves short of its limit
   * fetches again, so the matches past its end fill it.
   */
  private admitChange(entry: Entry<Q, K, D, V, C>, keys: Iterable<K>): boolean {
    const moved = this.admit(entry, keys);
    if (entry.end != null && entry.keys.length < entry.limit)
      this.scheduleRefetch(entry);
    return moved;
  }

  private qualifies(entry: Entry<Q, K, D, V, C>, record: V, fetched: boolean): boolean {
    const { matches, cursor, compare } = this.config;
    const matched = matches?.(record, entry.query) ?? null;
    if (matched == null && !fetched) {
      this.scheduleRefetch(entry);
      return false;
    }
    if (matched === false) return false;
    const { end, query } = entry;
    return end == null || compare(cursor(record, query.order), end, query.order) <= 0;
  }

  /** Returns the index at which the record goes in the sorted keys. */
  private placeOf(entry: Entry<Q, K, D, V, C>, keys: K[], record: V): number {
    const { table, cursor, compare, name } = this.config;
    const { order } = entry.query;
    const position = cursor(record, order);
    return array.partitionPoint(keys.length, (i) => {
      const other = table.get(keys[i]);
      if (other == null) throw new Error(`a ${name} list holds a key with no record`);
      return compare(cursor(other, order), position, order) >= 0;
    });
  }

  private onEvents(entry: Entry<Q, K, D, V, C>, events: Array<TableEvent<K, V>>): void {
    if (entry.ingesting) return;
    const changes = entry.ranked ? events.filter(isChange) : events;
    if (changes.length > 0)
      this.changed(
        entry,
        changes.map(({ key }) => key),
      );
  }

  private changed(entry: Entry<Q, K, D, V, C>, keys: readonly K[]): void {
    if (entry.selection?.growing === true) {
      entry.selection.invalid = true;
      return;
    }
    if (entry.rechecks != null) keys.forEach((key) => entry.rechecks?.add(key));
    if (!entry.fetched) return;
    if (!entry.ranked) {
      if (this.admitChange(entry, keys)) this.deliver(entry);
      return;
    }
    // Only the Core knows relevance. A change to a member shows at once, so a local
    // write renders before the refetch lands.
    this.scheduleRefetch(entry);
    const members = new Set(entry.keys);
    if (keys.some((key) => members.has(key))) this.deliver(entry);
  }

  private subscribe(
    entry: Entry<Q, K, D, V, C>,
    limit: number | undefined,
    handler: WindowHandler<D, C>,
  ): destructor.Destructor {
    if (this.closed) return destructor.NOOP;
    void space.startStreaming(this.hooks, (exc) => this.report(exc));
    // A refetch sizes the window to the largest limit a reader asked for.
    entry.limit = Math.max(entry.limit, limit ?? Infinity);
    entry.handlers.set(handler, limit);
    entry.idleSince = undefined;
    if (entry.teardown == null) this.maintain(entry);
    // A change in the grace window found no subscriber to refetch for.
    else if (entry.stale && entry.fetched) this.scheduleRefetch(entry);
    return () => {
      // A second release, or one after close, finds no handler, so it does nothing.
      if (!entry.handlers.delete(handler) || entry.handlers.size > 0) return;
      // The window stays stale, so a subscriber in the grace window refetches it.
      this.clearRefetch(entry);
      if (this.grace.isZero) return this.teardown(entry);
      entry.idleSince = this.clock();
      this.armSweep();
    };
  }

  /**
   * Handles a change to a trigger's table. The window's records are the same objects,
   * so a change to a member composes the window again.
   */
  private onTrigger(
    entry: Entry<Q, K, D, V, C>,
    trigger: Trigger<Q, K> & Predicate<Q>,
    result: K[] | "refetch",
  ): void {
    if (
      result === "refetch" &&
      entry.selection != null &&
      trigger[membership] != null
    ) {
      entry.selection.invalid = true;
      return;
    }
    if (entry.ingesting) return;
    if (!entry.fetched) {
      // The first fetch's answer may predate the change.
      if (
        entry.rechecks == null ||
        (trigger.contentOnly === true && result !== "refetch")
      )
        return;
      if (result === "refetch") this.scheduleRefetch(entry);
      else result.forEach((key) => entry.rechecks?.add(key));
      return;
    }
    if (result === "refetch") {
      // The change can reach any member.
      entry.composedByKey = undefined;
      return this.scheduleRefetch(entry);
    }
    // Admitting can drop a member that a refetch puts back, so the composed records go
    // first.
    const members = new Set(entry.keys);
    result.forEach((key) => entry.composedByKey?.delete(key));
    if (result.some((key) => members.has(key))) entry.composed = undefined;
    if (trigger.contentOnly !== true)
      if (entry.ranked) this.scheduleRefetch(entry);
      else this.admitChange(entry, result);
    const admitted = new Set(entry.keys);
    if (!result.some((key) => admitted.has(key))) return;
    this.deliver(entry);
  }

  private maintain(entry: Entry<Q, K, D, V, C>): void {
    const { table, triggers = [] } = this.config;
    const releases = [
      table.subscribeBatch((events) => this.onEvents(entry, events)),
      ...triggers.map((t) =>
        t.attach(
          entry.query,
          (result) => this.onTrigger(entry, t, result),
          () => entry.keys,
        ),
      ),
    ];
    entry.teardown = () => releases.forEach((release) => release());
    // The first fetch starts later, and its answer may predate a change made before it.
    if (!entry.fetched) entry.rechecks ??= new Set();
    if (entry.fetched && !unchanged(entry.seen, this.seen())) entry.stale = true;
    if (!entry.stale || !entry.fetched) return;
    // A record deleted while unmaintained leaves its key until the refetch lands.
    entry.keys = entry.keys.filter((key) => table.get(key) != null);
    // A trigger's change leaves the records as they were, so the window composes again.
    entry.composed = undefined;
    this.scheduleRefetch(entry);
  }

  private teardown(entry: Entry<Q, K, D, V, C>): void {
    entry.idleSince = undefined;
    entry.teardown?.();
    entry.teardown = undefined;
    entry.composedByKey = undefined;
    entry.seen = this.seen();
    this.clearRefetch(entry);
  }

  private seen(): Seen {
    const maintained = this.hooks.maintained?.() !== false;
    const epoch = this.hooks.epoch?.() ?? 1;
    return {
      versions: this.versions(),
      epoch: maintained && epoch !== 0 ? epoch : null,
    };
  }

  private triggersCover({ query, keys }: Entry<Q, K, D, V, C>): boolean {
    const { triggers = [] } = this.config;
    return triggers.every((t) => t.covers?.(query, keys) !== false);
  }

  /** The versions of the table and of each trigger's table. */
  private versions(): number[] {
    const { table, triggers = [] } = this.config;
    return [table.version(), ...triggers.map((t) => t.version())];
  }

  /** Arms one sweep timer per table while any window sits in the grace window. */
  private armSweep(): void {
    this.sweepTimer ??= setTimeout(() => {
      this.sweepTimer = undefined;
      this.sweep();
    }, this.grace.milliseconds / 2);
  }

  private sweep(): void {
    let idle = false;
    const now = this.clock();
    this.entries.forEach((entry) => {
      if (entry.idleSince == null) return;
      if (entry.handlers.size > 0) {
        entry.idleSince = undefined;
        return;
      }
      if (now.span(entry.idleSince).lessThan(this.grace)) {
        idle = true;
        return;
      }
      this.teardown(entry);
    });
    if (idle) this.armSweep();
  }

  /** Refetches a maintained window after a debounce. An idle window refetches on its
   *  next read instead. A failed refetch is retried with growing delay. */
  private scheduleRefetch(entry: Entry<Q, K, D, V, C>, retryWait?: TimeSpan): void {
    entry.stale = true;
    if (entry.handlers.size === 0) return;
    if (entry.refetchTimer != null) {
      // A change refetches after the debounce, not after the wait of a retry.
      if (retryWait != null || entry.retrying !== true) return;
      this.clearRefetch(entry);
    }
    entry.retrying = retryWait != null;
    entry.refetchTimer = setTimeout(
      () => {
        entry.refetchTimer = undefined;
        entry.retrying = false;
        this.refetchNow(entry);
      },
      (retryWait ?? space.DEFAULT_DEBOUNCE).milliseconds,
    );
  }

  private refetchNow(entry: Entry<Q, K, D, V, C>): void {
    const { generation } = entry;
    // A failed refetch leaves the window in place, and the next read fetches it.
    this.enqueue(
      entry,
      undefined,
      async () => await this.replace(entry, undefined, true),
    ).catch((exc: unknown) => {
      const wait = this.retryWait(entry, exc, generation);
      if (wait != null) return this.scheduleRefetch(entry, wait);
      if (
        space.reportsFailedRefetch(this.hooks, {
          subscribed: entry.handlers.size > 0,
          covered: this.triggersCover(entry),
        })
      )
        this.report(exc);
    });
  }

  /**
   * Counts a failed background refetch and returns the wait before its retry, or
   * undefined when it is not retried. A change during the retries keeps the count, so
   * a failure that lasts is reported.
   */
  private retryWait(
    entry: Entry<Q, K, D, V, C>,
    exc: unknown,
    generation: number,
  ): TimeSpan | undefined {
    if (
      this.closed ||
      entry.teardown == null ||
      entry.generation !== generation ||
      isOffline(exc)
    )
      return undefined;
    return entry.retries.fail();
  }

  private clearRefetch(entry: Entry<Q, K, D, V, C>): void {
    if (entry.refetchTimer == null) return;
    clearTimeout(entry.refetchTimer);
    entry.refetchTimer = undefined;
    entry.retrying = false;
  }

  private cachedOf(entry: Entry<Q, K, D, V, C>): Window<D, C> | undefined {
    if (!entry.fetched) this.fill(entry);
    return entry.fetched ? this.windowOf(entry) : undefined;
  }

  /** Fills a keys-only window from the table when the table knows every key. */
  private fill(entry: Entry<Q, K, D, V, C>): void {
    const { table, keysOf } = this.config;
    const keys = keysOf?.(entry.query);
    if (keys == null || keys.some((key) => table.status(key) === "unknown")) return;
    const present = keys.filter((key) => table.status(key) === "present");
    entry.keys = [];
    entry.end = null;
    this.admit(entry, present, new Set(present));
    entry.fetched = true;
    entry.stale = false;
    if (entry.teardown == null) entry.seen = this.seen();
  }

  /**
   * Composes the window, interned against its records so repeated reads stay
   * referentially stable. An unchanged member keeps its composed record, so a reader
   * can find the changed records by identity.
   */
  private windowOf(entry: Entry<Q, K, D, V, C>): Window<D, C> {
    const { table, compose } = this.config;
    const { composed, end, keys, query } = entry;
    const versions = this.versions();
    // Keys are replaced, never edited, so an unchanged table answers in constant time.
    if (
      composed?.keys === keys &&
      composed.end === end &&
      array.equal(composed.versions, versions)
    )
      return composed.value;
    const records = table.get(keys);
    // An unmaintained window misses trigger changes, so equal records can hide one.
    if (
      entry.teardown != null &&
      composed != null &&
      composed.end === end &&
      array.equal(composed.records, records)
    ) {
      entry.composed = { ...composed, keys, versions };
      return composed.value;
    }
    const composedByKey = new Map<K, { source: V; value: D }>();
    const composedRecords = records.map((source) => {
      const previous = entry.composedByKey?.get(source.key);
      const value =
        previous?.source === source
          ? previous.value
          : compose(entry.project?.get(source.key)?.(source) ?? source, query);
      composedByKey.set(source.key, { source, value });
      return value;
    });
    const value = { records: composedRecords, end };
    entry.composed = { records, keys, end, versions, value };
    if (entry.teardown != null) entry.composedByKey = composedByKey;
    return value;
  }

  /** Delivers the window to every handler, unless they already hold it. */
  private deliver(entry: Entry<Q, K, D, V, C>): void {
    const window = this.cachedOf(entry);
    if (window === entry.delivered) return;
    entry.delivered = window;
    entry.handlers.forEach((limit, handler) => {
      // A discarded window reaches every reader, and a short one waits for its fetch.
      if (window != null && !this.covers(entry, limit)) return;
      try {
        handler(window);
      } catch (exc) {
        this.report(exc, "notify");
      }
    });
  }

  /**
   * Whether the window answers a reader of the limit: it holds every match, or its
   * fetches reached the limit. A record that a change removes since stays counted.
   */
  private covers(entry: Entry<Q, K, D, V, C>, limit: number | undefined): boolean {
    if (entry.end == null) return true;
    if (limit == null) return false;
    return Math.max(entry.covered, entry.keys.length) >= limit;
  }

  private report(exc: unknown, kind: "viewRefresh" | "notify" = "viewRefresh"): void {
    this.hooks.onError(
      new InternalError(kind, { cause: exc, records: this.config.table.name }),
    );
  }
}

/** Whether the tables took no change between the two snapshots. */
const unchanged = (before: Seen | undefined, now: Seen): boolean =>
  before?.epoch != null &&
  array.equal(before.versions, now.versions) &&
  before.epoch === now.epoch;

/** Returns the limit to send the Core: undefined for every record. */
const finite = (limit: number): number | undefined =>
  Number.isFinite(limit) ? limit : undefined;

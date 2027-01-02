// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  array,
  type CrudeTimeSpan,
  deep,
  destructor,
  errors,
  map,
  record,
  scheduler,
  sleep,
  state,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";
import * as z from "zod";

import {
  AccessDeniedError,
  DisconnectedError,
  InternalError,
  NotFoundError,
} from "@/errors";
import { Deleted } from "@/query/deleted";
import type { LookupIndex } from "@/query/indexes";
import { isOffline } from "@/query/offline";
import { Retries } from "@/query/retry";
import type { Listener } from "@/query/streamer";

/**
 * Presence of a key in a table: "present" when a live entry exists, "tombstoned" when
 * the entry was deleted and its corpse is retained, "unknown" when the table has never
 * seen the key or the corpse was cleared.
 */
export type EntryStatus = "present" | "tombstoned" | "unknown";

/**
 * Where a set came from: "stream" for a change that the change stream delivered, from
 * any writer, "fetch" for a record that a fetch read, and "local" for a write that this
 * client made, such as an optimistic write or its rollback. A derived table keeps the
 * origin of its source set, and a recompose that another table causes is "local".
 */
export type SetOrigin = "stream" | "fetch" | "local";

/** A change to a single entry of a {@link Table}. */
export type TableEvent<
  Key extends record.Key = record.Key,
  Value extends state.State = state.State,
> =
  | {
      variant: "set";
      key: Key;
      value: Value;
      origin: SetOrigin;
      /**
       * Set when a fetch found a record that the table did not hold. The record is new
       * to the table, not changed on the Core.
       */
      discovered?: boolean;
      /** Set when the table did not hold the key before the set. */
      added?: boolean;
    }
  | { variant: "delete"; key: Key };

/**
 * Returns whether the event can change what the Core answers to a query: every event
 * except a set that a fetch found.
 */
export const isChange = <Key extends record.Key, Value extends state.State>(
  event: TableEvent<Key, Value>,
): boolean => event.variant === "delete" || event.discovered !== true;

/** Receives {@link TableEvent}s. Must be synchronous; thrown errors are reported to the
 *  table's error sink and do not stop delivery. */
export interface TableSubscriber<
  Key extends record.Key = record.Key,
  Value extends state.State = state.State,
> {
  (event: TableEvent<Key, Value>): void;
}

/**
 * Receives every event of a batched write as one call, in event order. A single write
 * delivers a batch of one. Same synchrony and error contract as
 * {@link TableSubscriber}.
 */
export interface BatchSubscriber<
  Key extends record.Key = record.Key,
  Value extends state.State = state.State,
> {
  (events: TableEvent<Key, Value>[]): void;
}

/**
 * How fetched records hydrate a table: "set" overwrites entries, "if-absent" preserves
 * existing entries.
 */
export type HydrateMode = "set" | "if-absent";

/**
 * Something composed from the records of a table, such as an answer or a list, that
 * keeps the records it needs from {@link Table.trim}.
 */
export interface Holder<Key extends record.Key> {
  /** Returns the keys whose records the holder needs. */
  held: () => Iterable<Key>;
  /** Discards anything composed from the dropped records. */
  drop?: (keys: ReadonlySet<Key>) => void;
  /**
   * Learns of writes to the keys, even ones that left their records as they were, such
   * as the echo of a write that the Core committed. A batch tells it of each key once,
   * when the batch exits.
   */
  written?: (keys: readonly Key[]) => void;
  /**
   * Returns the keys whose create is in flight. A fetch that misses one of them does
   * not tombstone it, since the Core may not hold it yet.
   */
  creating?: () => Iterable<Key>;
  /**
   * Learns of keys whose fetched records a write during the fetch kept out of the
   * table, when the entry can lack a change that the Core committed: the write carried
   * no seq, a write with no seq replaced the entry after its last read, or the fetch
   * was for a reconcile. Each key maps to the {@link Table.track} stamp of the write. A
   * fetch that starts at or after it repairs the key.
   */
  skipped?: (writes: ReadonlyMap<Key, Stamp>) => void;
}

/** A point in a table's write history, handed to a fetch by {@link Table.track}. */
export type Stamp = number;

/** Options for {@link Table.ingest}. */
export interface IngestOptions {
  /** Overrides the table's declared hydrate mode. */
  mode?: HydrateMode;
  /**
   * Skips entries written or deleted after this stamp, and every entry if the table was
   * reset after it: the fetch predates them. With a seq, a write that carried a seq
   * does not skip an entry: the read skips it only when the entry holds a frame above
   * the read's seq, or a read at or above it, from after its last write with no seq.
   */
  since?: Stamp;
  /**
   * Set when the records changed on the Core, such as records that the change stream
   * announced. Each write is then a change, even for a record new to the table.
   */
  changed?: boolean;
  /**
   * The seq of the Core read that found the values. Each change stream frame with a seq
   * at or below it is in the values. See {@link Table.seqOf}.
   */
  seq?: number;
}

/** A table value carrying its entry key, so batch writes and fetches can derive each
 *  entry's key from the record itself. */
export type Keyed<
  Key extends record.Key = record.Key,
  Value extends state.State = state.State,
> = Value & record.Keyed<Key>;

/** Parses the key of a record and ignores its other fields. */
export const keyedZ = z.object({ key: record.keyZ });

/** The records that a fetch read, with the seq of the Core read. */
export interface Answer<Value> {
  records: Value[];
  /**
   * Each change stream frame with a seq at or below it is in the records. Undefined
   * when the Core reports none.
   */
  seq?: number;
}

/** Returns what a fetch read, from records alone or from an {@link Answer}. */
export const answerOf = <Value>(fetched: Value[] | Answer<Value>): Answer<Value> =>
  Array.isArray(fetched) ? { records: fetched } : fetched;

/** Construction arguments for a {@link Table}. */
export interface TableParams<
  Key extends record.Key = record.Key,
  Value extends state.State = state.State,
> {
  /**
   * The records of the table, in the plural words the Console uses, such as "ranges" or
   * "NI devices". Statuses and diagnostics name the table by it.
   */
  name: string;
  /** Receives subscriber and fetch errors that have no caller to throw to. */
  onError: (error: Error) => void;
  /** Overrides the deep-equality default used to silence redundant sets. */
  equal?: (a: Value, b: Value, key: Key) => boolean;
  /**
   * Fetches the current records for the given keys from the cluster, returning only the
   * entries that still exist. Powers {@link Table.retrieve}, key-announce listeners,
   * and reconciliation. Omit for tables with no server backing (they are skipped by all
   * three).
   */
  fetch?: (
    keys: Key[],
  ) => Promise<Array<Keyed<Key, Value>> | Answer<Keyed<Key, Value>>>;
  /**
   * Hydration mode, "set" by default. Dispatch-backed document tables use "if-absent"
   * so fetches never clobber locally replayed edits.
   */
  hydrate?: HydrateMode;
  /**
   * Window for coalescing concurrent miss fetches into one fetch call.
   * @default TimeSpan.milliseconds(10)
   */
  fetchDebounce?: CrudeTimeSpan;
  /**
   * Secondary indexes over the table's live entries. The table keeps each current
   * across every mutation, rollbacks and resets included.
   */
  indexes?: Array<LookupIndex<Key, Value>>;
  /**
   * Lets a fetch that started after a delete restore the key. For tables whose deleted
   * keys can come back, such as a record deleted and created again.
   */
  revivable?: boolean;
}

/**
 * Retrieves by key are strict: a batch that holds a vanished key rejects with NotFound,
 * and one that holds a key the caller cannot retrieve rejects with AccessDenied,
 * instead of returning the survivors. Splits a rejected batch in halves until each such
 * key stands alone, so a few such keys cost a few requests, not one per cached key.
 * @returns the survivors, the keys that the caller cannot retrieve, and the oldest seq
 * of the Core reads.
 */
export const fetchSurvivors = async <Key extends record.Key, Value extends state.State>(
  fetch: NonNullable<TableParams<Key, Value>["fetch"]>,
  keys: Key[],
): Promise<{ found: Array<Keyed<Key, Value>>; denied: Key[]; seq?: number }> => {
  try {
    const { records, seq } = answerOf(await fetch(keys));
    return { found: records, denied: [], seq };
  } catch (exc) {
    const denied = AccessDeniedError.matches(exc);
    if (!denied && !NotFoundError.matches(exc)) throw errors.fromUnknown(exc);
    if (keys.length === 1) return { found: [], denied: denied ? keys : [] };
  }
  const mid = Math.ceil(keys.length / 2);
  const halves = await Promise.all([
    fetchSurvivors(fetch, keys.slice(0, mid)),
    fetchSurvivors(fetch, keys.slice(mid)),
  ]);
  // Each half read the Core at its own seq, and the oldest holds the frames that all of
  // them hold.
  const seqs = halves.filter(({ found }) => found.length > 0).map(({ seq }) => seq);
  return {
    found: halves.flatMap(({ found }) => found),
    denied: halves.flatMap(({ denied }) => denied),
    seq:
      seqs.length === 0 || seqs.includes(undefined)
        ? undefined
        : Math.min(...(seqs as number[])),
  };
};

const DEFAULT_FETCH_DEBOUNCE = TimeSpan.milliseconds(10);

const closedError = (cause?: unknown): DisconnectedError => {
  const err = new DisconnectedError("The client is closed.");
  err.cause = cause;
  return err;
};

// "confirmed" tombstones a key the Core no longer holds. "local" tombstones a key this
// client deleted ahead of the change stream.
type Removal = "evict" | "confirmed" | "local";

/**
 * The writes to a key since some point: the stamp of the last one, and their highest
 * seq, undefined when one had none.
 */
interface Writes {
  stamp: Stamp;
  seq?: number;
}

const addWrite = (prev: Writes | undefined, stamp: Stamp, seq?: number): Writes => ({
  stamp,
  seq:
    seq == null || (prev != null && prev.seq == null)
      ? undefined
      : Math.max(prev?.seq ?? 0, seq),
});

/** What the table tracks for each live entry beside its value. */
interface Meta {
  /** The touch sequence at the last read or write, which orders what trim drops. */
  touch: number;
  /** Set while the last write was a fetch that found a record new to the table. */
  discovered: boolean;
  /** The origin of the last write. */
  origin: SetOrigin;
  /** The stamp of the last stream or fetch write, also one that left the value. */
  coreWrite?: number;
}

/**
 * Owns the base of a key, the value that writes build on, when a table shows other
 * content on top of it, such as edits that have not reached the Core.
 */
export interface Interceptor<Key extends record.Key, Value> {
  /** Returns the base of the key, or undefined when the key shows its base. */
  base: (key: Key) => Value | undefined;
  /** Takes a written value as the base of its key and returns the value to show. */
  apply: (key: Key, value: Value) => Value;
  /** Returns the keys that show content on top of their base. */
  keys: () => Iterable<Key>;
}

/**
 * The sole owner of one resource's record content and tombstones. Everything else in
 * the cache holds keys into it: answers store key lists, dispatch bookkeeping rides
 * entry deletion, and consumers assemble content at read time. An equal-value set
 * announces nothing: writers echoing state the table already holds (server echoes of
 * optimistic writes, idempotent backfills) are silenced by the equality check rather
 * than by writer identity.
 */
export class Table<
  Key extends record.Key = record.Key,
  Value extends state.State = state.State,
> {
  private readonly entries = new Map<Key, Value>();
  private readonly tombstones = new Map<Key, Deleted<Value>>();
  // Locally deleted keys whose delete the change stream has not delivered. The Core
  // committed every set the stream delivers for them before that delete.
  private readonly pendingDeletes = new Set<Key>();
  /**
   * By key, the stamp of the removal by a fetch that missed it, while that is the last
   * write of the key, and the stamp of the write before it.
   */
  private readonly missed = new Map<Key, { stamp: Stamp; prior: Stamp }>();
  /** By key, the stamp of a stream delete that arrived while a fetch was in flight. */
  private readonly streamDeletes = new Map<Key, Stamp>();
  /** Set while {@link rewrite} runs, with the keys it wrote so far. */
  private rewriting: { since: Stamp; written: Set<Key> } | null = null;
  private readonly broadSubscribers = new Set<TableSubscriber<Key, Value>>();
  private readonly batchSubscribers = new Set<BatchSubscriber<Key, Value>>();
  private readonly keyedSubscribers = new Map<Key, Set<TableSubscriber<Key, Value>>>();
  private batching: TableEvent<Key, Value>[] | null = null;
  private writtenInBatch: Set<Key> | null = null;
  /** The records of the table, in the plural words the Console uses. */
  readonly name: string;
  private readonly onError: (error: Error) => void;
  private readonly equal: (a: Value, b: Value, key: Key) => boolean;
  private readonly fetchEntries?: (keys: Key[]) => Promise<Answer<Keyed<Key, Value>>>;
  private readonly hydrateMode: HydrateMode;
  private readonly revivable: boolean;
  private closed = false;
  private readonly fetchBatcher: scheduler.Batcher<
    Key[],
    Answer<Keyed<Key, Value>>
  > | null;
  private readonly indexes: Array<LookupIndex<Key, Value>>;
  private interceptor: Interceptor<Key, Value> | null = null;
  private writeSeq = 0;
  private resetSeq = 0;
  private changes = 0;
  // Holds the stamp of the last write with no seq for present and tombstoned entries,
  // so a fetch from before the write never restores the older record. The table cannot
  // place such a write in the order of the Core's commits.
  private readonly unsequencedStamps = new Map<Key, Stamp>();
  // Holds the stamp of the last write that carried a seq, for a fetch that read no seq.
  private readonly sequencedStamps = new Map<Key, Stamp>();
  // For each entry: seq, at or below which each change stream frame is in the entry
  // (see seqOf); floor, at or below which a read is older than the entry; and replaced,
  // whether a write with no seq came after the read that the entry holds, or at all if
  // it holds none. Such a write sets floor to -1, and each later frame raises it.
  private readonly seqs = new Map<
    Key,
    { seq: number; floor: number; replaced: boolean }
  >();
  // The write sequence when the change stream last opened. A fetch from before it can
  // hold the seq of a Core that has since restarted and numbered its commits again.
  private seqsClearedAt = 0;
  // The write stamps of the keys dropped, or deleted while absent, during a fetch in
  // flight. Each is forgotten once no fetch in flight predates it.
  private readonly dropped = new Map<Key, Stamp>();
  // The writes to each key that the table did not hold, kept while a fetch in flight
  // predates them. The table cannot apply such a write, so a fetch that predates it
  // fetches the key again.
  private readonly unheldWrites = new Map<Key, Writes>();
  // The writes that each entry lacks, since a fetch that predates them wrote it, and
  // the stamp of that fetch's write. Only a read that holds them writes the entry, and
  // a read from after that stamp that lacks them fetches the key again.
  private readonly gaps = new Map<Key, Writes & { at: Stamp }>();
  // The stamps of the fetches in flight, oldest first, since the write sequence only
  // grows.
  private readonly inFlight: Stamp[] = [];
  private readonly holders = new Set<Holder<Key>>();
  private readonly meta = new Map<Key, Meta>();
  private touchSeq = 0;
  private coreWriteSeq = 0;
  // The touch sequence when the last trim ran. A trim keeps every entry touched since,
  // since a fetch in flight may not yet hold the records it just wrote.
  private trimmedAt = 0;
  // Counts reconciles. A fetch in flight across one refetches its keys once it lands.
  // The reconcile cannot see a key that the table did not hold, and the older answer
  // for a held key can land after the answer of the reconcile.
  private reconciles = 0;

  constructor({
    name,
    onError,
    equal = deep.equal,
    fetch,
    hydrate = "set",
    fetchDebounce = DEFAULT_FETCH_DEBOUNCE,
    indexes = [],
    revivable = false,
  }: TableParams<Key, Value>) {
    this.name = name;
    this.onError = onError;
    this.equal = equal;
    this.fetchEntries =
      fetch == null ? undefined : async (keys) => answerOf(await fetch(keys));
    this.hydrateMode = hydrate;
    this.revivable = revivable;
    this.indexes = [...indexes];
    this.fetchBatcher =
      fetch == null
        ? null
        : new scheduler.Batcher({
            interval: fetchDebounce,
            exec: async (requests) => {
              const keys = new Set<Key>();
              requests.forEach(({ req }) => req.forEach((key) => keys.add(key)));
              let fetched: Answer<Keyed<Key, Value>>;
              try {
                fetched = answerOf(await fetch(Array.from(keys)));
              } catch (exc) {
                const strict =
                  NotFoundError.matches(exc) || AccessDeniedError.matches(exc);
                if (!strict || requests.length === 1 || this.closed)
                  throw errors.fromUnknown(exc);
                // A strict fetch rejects the whole batch when any caller's key has
                // vanished or is denied. Refetch per caller so each settles exactly as
                // its own request would have, keeping the batch transparent.
                await Promise.all(
                  requests.map(async ({ req, resolve, reject }) => {
                    try {
                      const mine = new Set(req);
                      const { records, seq } = answerOf(await fetch(req));
                      resolve({
                        records: records.filter(({ key }) => mine.has(key)),
                        seq,
                      });
                    } catch (exc) {
                      reject(exc);
                    }
                  }),
                );
                return;
              }
              // The window's fetch carries other callers' keys too; each caller
              // hydrates only the entries it asked for.
              requests.forEach(({ req, resolve }) => {
                const mine = new Set(req);
                resolve({
                  records: fetched.records.filter(({ key }) => mine.has(key)),
                  seq: fetched.seq,
                });
              });
            },
          });
  }

  private applySet(
    key: Key,
    value: Value,
    origin: SetOrigin,
    discovered: boolean,
  ): void {
    this.entries.set(key, value);
    this.missed.delete(key);
    const meta = this.meta.get(key);
    if (meta == null)
      this.meta.set(key, { touch: ++this.touchSeq, discovered, origin });
    else {
      meta.touch = ++this.touchSeq;
      meta.discovered = discovered;
      meta.origin = origin;
    }
    for (const index of this.indexes) index.set(key, value);
  }

  private applyDelete(key: Key): void {
    this.entries.delete(key);
    this.missed.delete(key);
    this.unsequencedStamps.delete(key);
    this.sequencedStamps.delete(key);
    this.seqs.delete(key);
    this.gaps.delete(key);
    this.meta.delete(key);
    for (const index of this.indexes) index.delete(key);
  }

  /** Returns the keys whose records a holder or a keyed subscriber needs. */
  held(): Set<Key> {
    const held = new Set<Key>(this.keyedSubscribers.keys());
    this.holders.forEach((holder) => {
      for (const key of holder.held()) held.add(key);
    });
    return held;
  }

  /**
   * Keeps the records the holder needs from {@link trim}.
   * @returns A destructor that releases them.
   */
  hold(holder: Holder<Key>): destructor.Destructor {
    this.holders.add(holder);
    return () => this.holders.delete(holder);
  }

  /** The number of live entries. */
  get size(): number {
    return this.entries.size;
  }

  /**
   * Drops the least recently read or written entries until at most size remain. Skips
   * every entry that a holder or a keyed subscriber needs, and every entry read or
   * written since the last trim. Tells each holder what dropped. Drops silently: no
   * event, no tombstone, and no new version, since no subscriber holds a dropped
   * entry. A read of a dropped key fetches it again.
   * @returns the dropped keys.
   */
  trim(size: number): Key[] {
    const over = this.entries.size - size;
    const since = this.trimmedAt;
    this.trimmedAt = this.touchSeq;
    if (over <= 0) return [];
    const held = this.held();
    const touchOf = (key: Key): number => this.meta.get(key)?.touch ?? 0;
    const dropped = Array.from(this.entries.keys())
      .filter((key) => !held.has(key) && touchOf(key) <= since)
      .sort((a, b) => touchOf(a) - touchOf(b))
      .slice(0, over);
    this.drop(dropped);
    return dropped;
  }

  /**
   * Drops the given entries as {@link trim} does: silently, telling each holder what
   * dropped. Skips keys the table does not hold. Call only for keys no subscriber
   * holds.
   */
  drop(keys: Iterable<Key>): void {
    const oldest = this.inFlight.at(0) ?? Infinity;
    const dropped = new Set<Key>();
    for (const key of keys) {
      if (!this.entries.has(key)) continue;
      // The key forgets its seq, so a fetch orders against the stamp of either write.
      const stamp = Math.max(
        this.unsequencedStamps.get(key) ?? this.dropped.get(key) ?? 0,
        this.sequencedStamps.get(key) ?? 0,
      );
      this.applyDelete(key);
      if (stamp > oldest) this.dropped.set(key, stamp);
      dropped.add(key);
    }
    if (dropped.size === 0) return;
    this.holders.forEach((holder) => holder.drop?.(dropped));
  }

  /**
   * Registers a secondary index and backfills it from the live entries, for a domain
   * that owns an index's meaning but not the table it reads.
   * @returns the index.
   */
  index<I extends LookupIndex<Key, Value>>(index: I): I {
    this.entries.forEach((value, key) => index.set(key, value));
    this.indexes.push(index);
    return index;
  }

  /**
   * Hands the base of each key to the interceptor. A setter receives the base, the
   * table shows what the interceptor returns, and a rollback restores the base that the
   * write replaced. A table takes one interceptor.
   * @throws {Error} if the table already has an interceptor.
   */
  intercept(interceptor: Interceptor<Key, Value>): void {
    if (this.interceptor != null)
      throw new Error("The table already has an interceptor");
    this.interceptor = interceptor;
  }

  /**
   * Returns the keys that show content on top of their base, such as edits that have
   * not reached the Core. A fetch answers with the base of each one.
   */
  overlaid(): Iterable<Key> {
    return this.interceptor?.keys() ?? [];
  }

  /**
   * Notifies the subscribers of the key with its value, though the value is unchanged.
   * The value can come to answer differently at the Core, such as when the Core applies
   * an edit that the table already shows, so lists place the key again. The set has
   * the "local" origin, as the value is one that this client wrote.
   */
  renotify(key: Key): void {
    const value = this.entries.get(key);
    if (value != null) this.notify({ variant: "set", key, value, origin: "local" });
  }

  private base(key: Key): Value | undefined {
    return this.interceptor?.base(key) ?? this.entries.get(key);
  }

  /**
   * Writes the value as the base of the key and shows the result if it changed or if
   * forced.
   */
  private show(
    key: Key,
    value: Value,
    origin: SetOrigin,
    discovered = false,
    forced = false,
  ): void {
    const next = this.interceptor == null ? value : this.interceptor.apply(key, value);
    const shown = this.entries.get(key);
    if (shown != null && !forced && this.equal(next, shown, key)) return;
    this.applySet(key, next, origin, discovered);
    this.notify({
      variant: "set",
      key,
      value: next,
      origin,
      ...(discovered && { discovered }),
      ...(shown == null && { added: true }),
    });
  }

  private setOne(
    key: Key,
    value: state.SetArg<Value | undefined>,
    origin: SetOrigin,
    fetched = false,
  ): destructor.Destructor | undefined {
    const prev = this.base(key);
    const next = state.resolve(value, prev);
    if (next == null) return undefined;
    // A fetch reads what the Core holds: a record new to the table is no change there.
    const discovered = fetched && this.status(key) === "unknown";
    // Lists skip a discovery, so the first change after one shows even when equal: it
    // can be the stream set of a record that the Core just created.
    // A stream set equal to what a fetch read first still reports the stream write.
    const meta = this.meta.get(key);
    const forced =
      (!fetched && meta?.discovered === true) ||
      (origin === "stream" && meta?.origin === "fetch");
    if (prev != null && !forced && this.equal(next, prev, key)) {
      if (origin !== "local") this.markCoreWrite(key);
      return undefined;
    }
    const prevTombstone = this.tombstones.get(key);
    const prevStamp = this.unsequencedStamps.get(key);
    this.tombstones.delete(key);
    this.show(key, next, origin, discovered, forced);
    if (origin !== "local") this.markCoreWrite(key);
    const coreWrite = this.meta.get(key)?.coreWrite;
    const { resetSeq } = this;

    return () => {
      // A reset discards what the write replaced.
      if (this.resetSeq !== resetSeq) return;
      // A set or a delete from the Core after this write is newer than both, so the
      // rollback keeps it, and fetches the key again in case it lacks a change.
      if (this.writtenByCore(key, coreWrite)) {
        if (this.entries.has(key)) this.refetch([key]);
        return;
      }
      if (prev === undefined) {
        this.applyDelete(key);
        if (prevTombstone != null) this.tombstones.set(key, prevTombstone);
        if (prevStamp != null) this.unsequencedStamps.set(key, prevStamp);
        this.notify({ variant: "delete", key });
      } else this.show(key, prev, "local");
    };
  }

  private markCoreWrite(key: Key): void {
    const meta = this.meta.get(key);
    if (meta != null) meta.coreWrite = ++this.coreWriteSeq;
  }

  // Returns whether a stream or fetch wrote the key after the given stamp, even with an
  // equal value, or the stream deleted it.
  private writtenByCore(key: Key, since?: number): boolean {
    const meta = this.meta.get(key);
    if (meta == null) return this.tombstones.has(key) && !this.pendingDeletes.has(key);
    return meta.coreWrite != null && meta.coreWrite !== since;
  }

  /**
   * Sets the value for the given key, or applies a setter to the previous value. A
   * setter producing null/undefined, or a value equal to the current one, is a no-op.
   * @param seq - The seq of the change stream frame that carries the write, as in
   * {@link stampWrite}.
   * @returns A rollback that undoes the set. It keeps a later set or delete from the
   * Core, and fetches a key that such a set replaced again.
   */
  set(
    key: Key,
    value: state.SetArg<Value | undefined>,
    seq?: number,
  ): destructor.Destructor;
  /**
   * Sets every given keyed value, keying each entry by its key property.
   * @param options.since - Skips each value whose key the change stream or this client
   * wrote or deleted after this stamp, and every value if the table was reset after it,
   * as {@link ingest} does. A set of a change that the Core committed while the stamp
   * was tracked then keeps a later write.
   * @returns A rollback that undoes the inserted values in reverse order, as the
   * rollback of a single set does.
   */
  set(
    values: Keyed<Key, Value> | Array<Keyed<Key, Value>>,
    options?: Pick<IngestOptions, "since">,
  ): destructor.Destructor;
  set(
    keyOrValues: Key | Keyed<Key, Value> | Array<Keyed<Key, Value>>,
    valueOrOptions?: state.SetArg<Value | undefined> | Pick<IngestOptions, "since">,
    seq?: number,
  ): destructor.Destructor {
    if (typeof keyOrValues !== "object") {
      const key = keyOrValues as Key;
      if (!this.rewrites(key)) return destructor.NOOP;
      return this.setKey(
        key,
        valueOrOptions as state.SetArg<Value | undefined>,
        "local",
        seq,
      );
    }
    const since = (valueOrOptions as Pick<IngestOptions, "since"> | undefined)?.since;
    const values = array.toArray(keyOrValues).filter(({ key }) => this.rewrites(key));
    return this.relay(
      since == null
        ? values
        : values.filter(({ key }) => !this.supersededSince(key, since)),
      "local",
    );
  }

  /**
   * Sets every given keyed value as {@link set} does, with the given origin.
   * Cache-internal surface: called by writers that relay records from elsewhere, such
   * as derived tables.
   * @returns A rollback that undoes the inserted values in reverse order.
   */
  relay(
    values: Keyed<Key, Value> | Array<Keyed<Key, Value>>,
    origin: SetOrigin,
  ): destructor.Destructor {
    const arr = array.toArray(values);
    const rollback = this.setMany(arr, origin);
    this.batch(() => arr.forEach(({ key }) => this.stampWrite(key)));
    return rollback;
  }

  private setKey(
    key: Key,
    value: state.SetArg<Value | undefined>,
    origin: SetOrigin,
    seq?: number,
  ): destructor.Destructor {
    const rollback = this.setOne(key, value, origin) ?? destructor.NOOP;
    this.stampWrite(key, seq);
    return rollback;
  }

  private setMany(
    values: Array<Keyed<Key, Value>>,
    origin: SetOrigin,
    fetched = false,
  ): destructor.Destructor {
    const rollbacks: destructor.Destructor[] = [];
    this.batch(() =>
      values.forEach((val) => {
        const rollback = this.setOne(val.key, val, origin, fetched);
        if (rollback != null) rollbacks.push(rollback);
      }),
    );
    return () => this.batch(() => rollbacks.reverse().forEach((r) => r()));
  }

  /**
   * Counts a write that left the key's value as it was, so a fetch that started before
   * this call cannot overwrite the key. Tells each holder of the write, when the batch
   * exits if one runs.
   * @param seq - The seq of the change stream frame that carries the write. A fetch
   * that read the Core at or above it then overwrites the key. Without one, the table
   * cannot place the write in the order of the Core's commits: it skips the record of a
   * fetch that started before the write, and tells each holder. For a key the table
   * does not hold, a fetch in flight that read the Core below the seq ingests its
   * record, then fetches the key again.
   */
  stampWrite(key: Key, seq?: number): void {
    if (!this.entries.has(key)) {
      if (this.inFlight.length === 0) return;
      const writes = addWrite(this.unheldWrites.get(key), ++this.writeSeq, seq);
      this.unheldWrites.set(key, writes);
      return;
    }
    const stamp = ++this.writeSeq;
    const gap = this.gaps.get(key);
    if (gap != null) this.gaps.set(key, { ...addWrite(gap, stamp, seq), at: gap.at });
    const held = this.seqs.get(key);
    if (seq == null) {
      this.unsequencedStamps.set(key, stamp);
      if (held != null) this.seqs.set(key, { ...held, floor: -1, replaced: true });
    } else {
      this.sequencedStamps.set(key, stamp);
      // Other batches of the frame's commit can still come.
      const below = seq - 1;
      this.seqs.set(
        key,
        held == null
          ? { seq: below, floor: below, replaced: this.unsequencedStamps.has(key) }
          : {
              seq: Math.max(held.seq, below),
              floor: Math.max(held.floor, below),
              replaced: held.replaced,
            },
      );
    }
    if (this.writtenInBatch != null) this.writtenInBatch.add(key);
    else this.holders.forEach((holder) => holder.written?.([key]));
  }

  // Returns whether a fetch that started at since, and read the Core at seq, predates a
  // write of the key.
  private writtenSince(key: Key, since: Stamp, seq?: number): boolean {
    if (this.resetSeq > since) return true;
    const stamp = this.unsequencedStamps.get(key) ?? this.dropped.get(key) ?? 0;
    if (stamp > since) return true;
    // A fetch from before the stream opened can hold the seq of an earlier Core boot.
    if (seq == null || since < this.seqsClearedAt)
      return (this.sequencedStamps.get(key) ?? 0) > since;
    const held = this.seqs.get(key);
    return held != null && seq <= held.floor;
  }

  // Returns whether the change stream or this client wrote the key after the stamp. The
  // removal by a fetch that missed the key does not count: it can have read the Core
  // before the Core committed the key.
  private supersededSince(key: Key, since: Stamp): boolean {
    const missed = this.missed.get(key);
    if (missed == null || this.unsequencedStamps.get(key) !== missed.stamp)
      return this.writtenSince(key, since);
    return this.resetSeq > since || missed.prior > since;
  }

  // Removes the keys that a fetch missed.
  private removeMissed(keys: Key[]): void {
    this.batch(() => {
      const priors = keys.map((key) =>
        Math.max(
          this.unsequencedStamps.get(key) ?? 0,
          this.sequencedStamps.get(key) ?? 0,
        ),
      );
      this.remove(keys, "confirmed");
      keys.forEach((key, i) => {
        const stamp = this.unsequencedStamps.get(key);
        if (stamp != null) this.missed.set(key, { stamp, prior: priors[i] });
      });
    });
  }

  // Returns the stamp of the write that kept out the read of the key by a fetch that
  // started at since, when each holder learns of it. A reconcile, or a fetch of an
  // entry that a write with no seq replaced after its last read, also reports a write
  // that carried a seq: a frame over the replaced record leaves it short of the Core's.
  private skipStamp(key: Key, since: Stamp, reconcile: boolean): Stamp | undefined {
    if (!this.entries.has(key)) return undefined;
    const unsequenced = this.unsequencedStamps.get(key) ?? 0;
    const stamp =
      reconcile || this.seqs.get(key)?.replaced === true
        ? Math.max(unsequenced, this.sequencedStamps.get(key) ?? 0)
        : unsequenced;
    return stamp > since ? stamp : undefined;
  }

  /**
   * Returns the keys, which a fetch started at since missed, that are gone: neither
   * written since nor in a create in flight.
   */
  private vanished(keys: Key[], since: Stamp): Key[] {
    const creating = new Set<Key>();
    this.holders.forEach((holder) => {
      for (const key of holder.creating?.() ?? []) creating.add(key);
    });
    return keys.filter((key) => !creating.has(key) && !this.writtenSince(key, since));
  }

  /**
   * Runs a fetch that writes into the table. Hands it a stamp of the current point in
   * the write history to pass to {@link ingest}, so its older records undo neither a
   * write nor a reset that lands while it is in flight. Holds the stamp until the fetch
   * settles.
   * @returns what the fetch returns.
   */
  async track<T>(fetch: (since: Stamp) => Promise<T>): Promise<T> {
    const since = this.writeSeq;
    this.inFlight.push(since);
    try {
      return await fetch(since);
    } finally {
      this.inFlight.splice(this.inFlight.indexOf(since), 1);
      const oldest = this.inFlight.at(0) ?? Infinity;
      this.dropped.forEach((stamp, key) => {
        if (stamp <= oldest) this.dropped.delete(key);
      });
      this.streamDeletes.forEach((stamp, key) => {
        if (stamp <= oldest) this.streamDeletes.delete(key);
      });
      this.unheldWrites.forEach(({ stamp }, key) => {
        if (stamp <= oldest) this.unheldWrites.delete(key);
      });
    }
  }

  /**
   * Runs a write again after the Core committed it, since a fetch that read the Core
   * before the commit can have replaced it. A set in write skips a key that the change
   * stream or this client wrote or deleted after the stamp. A delete skips only a key
   * whose delete the change stream delivered after the stamp, since a record that the
   * table holds then came back later. Several writes of one key in write all apply.
   * @param since - A stamp that {@link track} gave after the first run of write, and
   * still holds.
   */
  rewrite(since: Stamp, write: () => void): void {
    this.batch(() => {
      this.rewriting = { since, written: new Set() };
      try {
        write();
      } finally {
        this.rewriting = null;
      }
    });
  }

  // Returns whether a set of the key may run. Only a rewrite skips keys.
  private rewrites(key: Key): boolean {
    if (this.rewriting == null) return true;
    const { since, written } = this.rewriting;
    if (!written.has(key) && this.supersededSince(key, since)) return false;
    written.add(key);
    return true;
  }

  // Returns whether a rewrite may delete the key. A set that the stream delivered with
  // no delete before it, such as the late echo of a create, is older than the delete.
  private redeletes(key: Key): boolean {
    if (this.rewriting == null) return true;
    const { since, written } = this.rewriting;
    if (this.resetSeq > since || (this.streamDeletes.get(key) ?? 0) > since)
      return false;
    written.add(key);
    return true;
  }

  /**
   * Counts the changes the table has delivered to its subscribers, plus resets. An
   * unchanged version means no entry was set, ingested, deleted, or reset in between.
   */
  version(): number {
    return this.changes;
  }

  private setIfAbsent(
    values: Array<Keyed<Key, Value>>,
    fetched: boolean,
  ): destructor.Destructor {
    const rollbacks: destructor.Destructor[] = [];
    this.batch(() =>
      values.forEach((val) => {
        if (this.entries.has(val.key)) return;
        const rollback = this.setOne(val.key, val, "fetch", fetched);
        if (rollback != null) rollbacks.push(rollback);
      }),
    );
    return () => this.batch(() => rollbacks.reverse().forEach((r) => r()));
  }

  /**
   * Writes fetched records into the table under its declared hydrate mode, or the given
   * one: "set" overwrites entries, "if-absent" leaves existing entries as they are. A
   * tombstoned key is skipped, as is a key written after the given stamp: the fetch may
   * predate the delete or the write, and only a {@link set} revives a deleted record.
   * On a revivable table, a key deleted before the given stamp also revives, unless its
   * local delete waits for its stream delete.
   * @returns A rollback that undoes the entries this call wrote.
   */
  ingest(
    values: Keyed<Key, Value> | Array<Keyed<Key, Value>>,
    options?: IngestOptions,
  ): destructor.Destructor;
  /**
   * Writes one fetched value under the given key, by the same rules.
   * @returns A rollback that undoes the entry, if this call wrote it.
   */
  ingest(key: Key, value: Value, options?: IngestOptions): destructor.Destructor;
  ingest(
    keyOrValues: Key | Keyed<Key, Value> | Array<Keyed<Key, Value>>,
    valueOrOptions?: Value | IngestOptions,
    options?: IngestOptions,
  ): destructor.Destructor {
    if (typeof keyOrValues !== "object") {
      const key = keyOrValues as Key;
      const { mode = this.hydrateMode, since, changed = false, seq } = options ?? {};
      let rollback = destructor.NOOP;
      if (
        this.ingestible(key, since, seq) &&
        (mode !== "if-absent" || !this.entries.has(key))
      ) {
        // Before the write, so its subscribers read the seq of the read.
        this.holdSeq(key, seq, since);
        rollback =
          this.setOne(key, valueOrOptions as Value, "fetch", !changed) ??
          destructor.NOOP;
        if (this.markGap(key, since, seq)) this.refetch([key]);
      } else if (this.shortOfGap(key, since)) this.refetch([key]);
      else if (mode === "set" && since != null) {
        const stamp = this.skipStamp(key, since, false);
        if (stamp != null) {
          const writes = new Map([[key, stamp]]);
          this.holders.forEach((holder) => holder.skipped?.(writes));
        }
      }
      this.touch(key);
      return rollback;
    }
    return this.ingestRecords(
      array.toArray(keyOrValues),
      (valueOrOptions as IngestOptions | undefined) ?? {},
      false,
    );
  }

  private ingestRecords(
    values: Array<Keyed<Key, Value>>,
    { mode = this.hydrateMode, since, changed = false, seq }: IngestOptions,
    reconcile: boolean,
  ): destructor.Destructor {
    let skipped: Map<Key, Stamp> | undefined;
    const refetched: Key[] = [];
    const arr = values.filter(({ key }) => {
      if (this.ingestible(key, since, seq)) return true;
      if (this.shortOfGap(key, since)) {
        refetched.push(key);
        return false;
      }
      const stamp =
        mode === "set" && since != null
          ? this.skipStamp(key, since, reconcile)
          : undefined;
      if (stamp != null) (skipped ??= new Map()).set(key, stamp);
      return false;
    });
    const written =
      mode === "if-absent" ? arr.filter(({ key }) => !this.entries.has(key)) : arr;
    // Before the write, so its subscribers read the seq of the read.
    written.forEach(({ key }) => this.holdSeq(key, seq, since));
    const rollback =
      mode === "if-absent"
        ? this.setIfAbsent(arr, !changed)
        : this.setMany(arr, "fetch", !changed);
    written.forEach(({ key }) => {
      if (this.markGap(key, since, seq)) refetched.push(key);
    });
    this.refetch(refetched);
    values.forEach(({ key }) => this.touch(key));
    if (skipped != null) {
      const writes = skipped;
      this.holders.forEach((holder) => holder.skipped?.(writes));
    }
    return rollback;
  }

  // Returns whether a fetch that started at since, and read the Core at seq, holds the
  // writes.
  private holds(writes: Writes, since: Stamp, seq?: number): boolean {
    if (since >= writes.stamp) return true;
    // A fetch from before the stream opened can hold the seq of an earlier Core boot.
    if (seq == null || writes.seq == null || since < this.seqsClearedAt) return false;
    return seq >= writes.seq;
  }

  // Records the gap of an entry that a fetch just wrote, and returns whether it has
  // one: the fetch predates a write to the key from when the table did not hold it.
  private markGap(key: Key, since?: Stamp, seq?: number): boolean {
    this.gaps.delete(key);
    const writes = this.unheldWrites.get(key);
    if (writes == null || since == null || this.holds(writes, since, seq)) return false;
    this.gaps.set(key, { ...writes, at: this.writeSeq });
    return true;
  }

  // Returns whether a fetch that started at since, after the entry of the key took its
  // gap, read the key without the gap's writes.
  private shortOfGap(key: Key, since?: Stamp): boolean {
    const at = this.gaps.get(key)?.at;
    return at != null && since != null && since >= at;
  }

  // Records that the entry of the key holds the Core read at seq, even when the read
  // left its value as it was.
  private holdSeq(key: Key, seq?: number, since?: Stamp): void {
    if (seq == null || (since != null && since < this.seqsClearedAt)) return;
    this.seqs.set(key, { seq, floor: seq, replaced: false });
  }

  /**
   * Returns the seq of the Core read that the entry of the key holds, or one below the
   * seq of a later change stream frame that wrote it, or 0 when it holds neither. Each
   * change stream frame with a seq at or below it is in the entry.
   */
  seqOf(key: Key): number {
    return this.seqs.get(key)?.seq ?? 0;
  }

  // Orders the entries that trim drops. A fetch touches each record it ingests, so a
  // trim keeps the record until the fetch composes its answer, even when the record
  // left the entry as it was.
  private touch(key: Key): void {
    const meta = this.meta.get(key);
    if (meta != null) meta.touch = ++this.touchSeq;
  }

  private ingestible(key: Key, since?: Stamp, seq?: number): boolean {
    if (this.pendingDeletes.has(key)) return false;
    if (since != null) {
      const gap = this.gaps.get(key);
      if (gap != null) return this.holds(gap, since, seq);
      if (this.writtenSince(key, since, seq)) return false;
    }
    return !this.tombstones.has(key) || (this.revivable && since != null);
  }

  /**
   * Tombstones the entries of the given keys, which a fetch that started at the given
   * stamp found gone. Skips a key the table does not hold, wrote after the stamp, or
   * holds in a create in flight.
   */
  ingestDeletes(keys: Key[], since: Stamp): void {
    const vanished = this.vanished(
      keys.filter((key) => this.entries.has(key)),
      since,
    );
    if (vanished.length > 0) this.removeMissed(vanished);
  }

  /** Returns every entry in the table, or every entry the filter accepts. */
  get(filter?: (value: Value) => boolean): Value[];
  get(key: Key): Value | undefined;
  get(keys: Key[]): Value[];
  get(keys?: Key | Key[] | ((value: Value) => boolean)): Value | Value[] | undefined {
    if (keys === undefined) return Array.from(this.entries.values());
    if (typeof keys === "function")
      return Array.from(this.entries.values()).filter(keys);
    if (Array.isArray(keys)) {
      const values: Value[] = [];
      for (const key of keys) {
        const value = this.entries.get(key);
        if (value == null) continue;
        this.touch(key);
        values.push(value);
      }
      return values;
    }
    const value = this.entries.get(keys);
    if (value != null) this.touch(keys);
    return value;
  }

  has(key: Key): boolean {
    return this.entries.has(key);
  }

  /** Returns the key of every live entry. */
  keys(): Key[] {
    return Array.from(this.entries.keys());
  }

  /**
   * Returns the presence of the given key: present, tombstoned, or unknown.
   * Cache-internal surface: consumed by the query machinery, not domain code.
   */
  status(key: Key): EntryStatus {
    if (this.entries.has(key)) return "present";
    if (this.tombstones.has(key)) return "tombstoned";
    return "unknown";
  }

  /**
   * Returns the tombstone for the given key, or undefined if none exists.
   * Cache-internal surface: consumed by the query machinery, not domain code.
   */
  getTombstone(key: Key): Deleted<Value> | undefined {
    return this.tombstones.get(key);
  }

  /**
   * Resolves the given keys to records: serves cached entries and fetches the misses
   * through the table's fetch, hydrating results under the declared mode. With refresh,
   * every key is fetched regardless of presence, cached entries the fetch omits are
   * tombstoned, and a record new to the table is a change. A key written or deleted
   * while the fetch was in flight keeps that write either way. Returns the table's
   * entries for the found keys in input order, deduplicated; keys the cluster no longer
   * has are omitted. Tables without a fetch serve cached entries only.
   */
  async retrieve(keys: Key[], opts: { refresh?: boolean } = {}): Promise<Value[]> {
    const { fetchBatcher } = this;
    if (fetchBatcher != null) {
      const misses =
        opts.refresh === true ? keys : keys.filter((key) => !this.entries.has(key));
      if (misses.length > 0) {
        if (this.closed) throw closedError();
        const reconciles = this.reconciles;
        await this.track(async (since) => {
          const { records: fetched, seq } = await fetchBatcher.enqueue(misses);
          if (opts.refresh === true) {
            // A refresh is authoritative for its keys: cached entries the fetch omitted
            // vanished from the cluster and are tombstoned.
            const present = new Set<Key>(fetched.map(({ key }) => key));
            const vanished = this.vanished(
              misses.filter((key) => !present.has(key) && this.entries.has(key)),
              since,
            );
            this.batch(() => {
              if (vanished.length > 0) this.removeMissed(vanished);
              if (fetched.length > 0)
                this.ingest(fetched, { mode: "set", since, changed: true, seq });
            });
          } else if (fetched.length > 0) this.ingest(fetched, { since, seq });
        });
        if (this.reconciles !== reconciles) this.refetchKeys(misses, true);
      }
    }
    const seen = new Set<Key>();
    const results: Value[] = [];
    for (const key of keys) {
      if (seen.has(key)) continue;
      seen.add(key);
      const entry = this.get(key);
      if (entry != null) results.push(entry);
    }
    return results;
  }

  /**
   * Deletes entries and notifies subscribers. Deleted values are retained as tombstones
   * until a subsequent set for the key. {@link mirrorSet} skips a deleted key until the
   * change stream delivers its delete.
   * @param key - The key(s) to delete or a filter function
   * @returns A rollback that restores the deleted entries, then fetches them again: an
   * entry misses every change made while it was deleted.
   */
  delete(
    key: Key | Key[] | ((value: Value, key: Key) => boolean),
  ): destructor.Destructor {
    return this.remove(key, "local");
  }

  /**
   * Removes entries and notifies subscribers, retaining no corpses: the undo of a write
   * the record never survived, not a deletion. A reader finds the key unknown rather
   * than deleted.
   * @returns A rollback that restores the removed entries
   */
  evict(key: Key | Key[]): destructor.Destructor {
    return this.remove(key, "evict");
  }

  /**
   * Applies a set that the change stream delivered, as {@link set} does. Skips the key
   * while a local delete of it waits for its stream delete, since the Core committed
   * the set before that delete. Its event has the "stream" origin. Cache-internal
   * surface: called by mirror listeners and action controllers.
   * @param seq - The seq of the frame, as in {@link stampWrite}.
   */
  mirrorSet(key: Key, value: state.SetArg<Value | undefined>, seq?: number): void {
    if (this.pendingDeletes.has(key)) return;
    this.setKey(key, value, "stream", seq);
  }

  /**
   * Applies deletes that the change stream delivered, tombstoning the entries the table
   * holds. Cache-internal surface: called by mirror listeners.
   */
  mirrorDelete(keys: Key[]): void {
    keys.forEach((key) => this.pendingDeletes.delete(key));
    this.remove(keys, "confirmed");
    if (this.inFlight.length > 0)
      keys.forEach((key) => this.streamDeletes.set(key, ++this.writeSeq));
  }

  /**
   * Called when the change stream opens or reopens. Stops {@link mirrorSet} skipping
   * keys whose local delete waits for its stream delete, since a stream never delivers
   * what the Core sent before it opened. Forgets the seq of each entry, since a Core
   * that restarted numbers its commits again. Cache-internal surface.
   */
  streamOpened(): void {
    this.pendingDeletes.clear();
    this.seqs.clear();
    this.seqsClearedAt = ++this.writeSeq;
  }

  private remove(
    key: Key | Key[] | ((value: Value, key: Key) => boolean),
    removal: Removal,
  ): destructor.Destructor {
    let toDelete: Array<{ key: Key; value?: Value }> = [];
    const absent = new Map<Key, Stamp>();

    if (typeof key === "function")
      this.entries.forEach((value, k) => {
        if (key(value, k)) toDelete.push({ key: k, value: this.base(k) });
      });
    else
      array.toArray(key).forEach((k) => toDelete.push({ key: k, value: this.base(k) }));
    if (removal === "local")
      toDelete = toDelete.filter(({ key: k }) => this.redeletes(k));

    this.batch(() =>
      toDelete.forEach(({ key: k, value }) => {
        // The Core gets a local delete after the edits that the entry shows. It sends
        // its own delete after the edits that it saved, which the base holds.
        const corpse = removal === "local" ? this.entries.get(k) : value;
        this.applyDelete(k);
        if (removal !== "evict" && corpse != null) {
          this.tombstones.set(k, new Deleted(corpse, TimeStamp.now()));
          // The Core sends no delete for a key it already lost. Its mark then holds
          // until the stream reopens, or until a reconcile finds the key gone.
          if (removal === "local") this.pendingDeletes.add(k);
        }
        // A repeat marks the delete as committed, so it also counts as a write.
        if (removal !== "evict" && this.tombstones.has(k))
          this.unsequencedStamps.set(k, ++this.writeSeq);
        // A fetch in flight can hold the record of a key deleted while absent.
        else if (removal !== "evict" && this.inFlight.length > 0) {
          this.dropped.set(k, ++this.writeSeq);
          absent.set(k, this.writeSeq);
        }
        this.notify({ variant: "delete", key: k });
      }),
    );

    const { resetSeq } = this;
    return () => {
      if (this.resetSeq !== resetSeq) return;
      const restored: Key[] = [];
      // A fetch may have skipped a key that was absent, so it is fetched again.
      absent.forEach((stamp, k) => {
        if (this.dropped.get(k) === stamp) this.dropped.delete(k);
        restored.push(k);
      });
      this.batch(() =>
        toDelete.forEach(({ key: k, value }) => {
          if (value == null) return;
          this.tombstones.delete(k);
          this.pendingDeletes.delete(k);
          this.show(k, value, "local");
          this.stampWrite(k);
          restored.push(k);
        }),
      );
      if (removal !== "evict") this.refetch(restored);
    };
  }

  /**
   * Rejects every fetch in progress and every later fetch with a
   * {@link DisconnectedError}. A running reconcile fails with it once its fetch
   * settles. The table keeps its entries.
   */
  close(): void {
    this.closed = true;
    this.fetchBatcher?.close(closedError());
  }

  /**
   * Fetches the keys again in the background, as {@link reconcile} does for every key.
   * Retries a failure other than a lost connection with growing delay, and reports it
   * to the table's error sink when the retries run out.
   */
  refetch(keys: Key[]): void {
    this.refetchKeys(keys, false);
  }

  // With reconcile, the fetch is the repair of keys whose last fetch spanned a
  // reconcile, so it reports skips as a reconcile does.
  private refetchKeys(
    keys: Key[],
    reconcile: boolean,
    retries: { count: Retries; resetSeq: number } = {
      count: new Retries(),
      resetSeq: this.resetSeq,
    },
  ): void {
    const { fetchBatcher } = this;
    if (fetchBatcher == null || keys.length === 0) return;
    const fetch = async (keys: Key[]) => {
      if (this.closed) throw closedError();
      return await fetchBatcher.enqueue(keys);
    };
    const reconciles = this.reconciles;
    // A reset discards the keys, and a closed table fetches nothing.
    const discarded = () => this.closed || this.resetSeq !== retries.resetSeq;
    this.refresh(keys, fetch, { changed: true, reconcile })
      .then(() => {
        if (this.reconciles !== reconciles) this.refetchKeys(keys, true);
      })
      .catch(async (exc: unknown) => {
        // The reconcile after the next reconnect fetches them.
        if (isOffline(exc) || discarded()) return;
        const wait = retries.count.fail();
        if (wait != null) {
          await sleep.sleep(wait);
          if (discarded()) return;
          return this.refetchKeys(keys, reconcile, retries);
        }
        this.onError(new InternalError("cacheRefresh", { cause: exc }));
      });
  }

  /**
   * Re-checks every cached entry against the cluster through the table's fetch:
   * refreshes entries that still exist, tombstones entries that vanished, and evicts
   * entries that the caller cannot retrieve. A no-op for empty tables and tables
   * without a fetch.
   */
  async reconcile(): Promise<void> {
    const { fetchEntries } = this;
    if (fetchEntries == null) return;
    this.reconciles++;
    const keys = this.keys();
    if (keys.length === 0) return;
    const fetch = async (keys: Key[]) => {
      if (this.closed) throw closedError();
      try {
        const fetched = await fetchEntries(keys);
        if (this.closed) throw closedError();
        return fetched;
      } catch (exc) {
        throw this.closed ? closedError(exc) : errors.fromUnknown(exc);
      }
    };
    await this.refresh(keys, fetch, { changed: false, reconcile: true });
  }

  /**
   * Fetches the keys with fetch, then refreshes the entries it finds, tombstones the
   * entries that vanished, and evicts the entries that the caller cannot retrieve.
   * @param opts.changed - Whether the records are changes, as in {@link IngestOptions}.
   * @param opts.reconcile - Whether the fetch repairs the entries after the stream
   * opened or missed frames. Each holder learns of each entry that a write during the
   * fetch kept from it.
   */
  private async refresh(
    keys: Key[],
    fetch: NonNullable<TableParams<Key, Value>["fetch"]>,
    { changed, reconcile }: { changed: boolean; reconcile: boolean },
  ): Promise<void> {
    await this.track(async (since) => {
      const { found: values, denied, seq } = await fetchSurvivors(fetch, keys);
      const present = new Set<Key>([...values.map(({ key }) => key), ...denied]);
      const missing = keys.filter((k) => !present.has(k));
      // A missing key deleted here during the fetch gets no delete from the Core.
      missing.forEach((k) => this.pendingDeletes.delete(k));
      const vanished = this.vanished(missing, since);
      // A denied key can still exist, so the table forgets it instead of marking it
      // deleted, and a fetch after the caller regains access holds it again.
      const forgotten = this.vanished(denied, since);
      this.batch(() => {
        if (vanished.length > 0) this.removeMissed(vanished);
        if (forgotten.length > 0) this.remove(forgotten, "evict");
        if (values.length > 0)
          this.ingestRecords(values, { mode: "set", since, changed, seq }, reconcile);
      });
    });
  }

  /**
   * Discards every entry and tombstone without notifying subscribers. Called only by
   * the cache's reset, which resets the answer spaces itself: per-entry delete events
   * would masquerade as deletions of live records. Fetches in flight when the reset
   * runs discard their results, and a rollback of a write from before it does nothing.
   */
  reset(): void {
    this.changes++;
    this.resetSeq = ++this.writeSeq;
    this.entries.clear();
    this.tombstones.clear();
    this.pendingDeletes.clear();
    this.missed.clear();
    this.streamDeletes.clear();
    this.unsequencedStamps.clear();
    this.sequencedStamps.clear();
    this.seqs.clear();
    this.dropped.clear();
    this.unheldWrites.clear();
    this.gaps.clear();
    this.meta.clear();
    for (const index of this.indexes) index.reset();
  }

  /**
   * Subscribes to entry changes delivered per batched write: one call carrying every
   * event of the batch, in order, after all of the batch's entries have applied.
   * Cache-internal surface: consumed by the query machinery, not domain code;
   * per-record consumers use {@link subscribe}.
   * @returns A destructor that unsubscribes.
   */
  subscribeBatch(subscriber: BatchSubscriber<Key, Value>): destructor.Destructor {
    this.batchSubscribers.add(subscriber);
    return () => this.batchSubscribers.delete(subscriber);
  }

  /**
   * Subscribes to entry changes. With a key, only changes to that entry fire.
   * @returns A destructor that unsubscribes.
   */
  subscribe(subscriber: TableSubscriber<Key, Value>, key?: Key): destructor.Destructor {
    if (key == null) {
      this.broadSubscribers.add(subscriber);
      return () => this.broadSubscribers.delete(subscriber);
    }
    const held = map.getOrInsert(this.keyedSubscribers, key, () => new Set());
    held.add(subscriber);
    return () => {
      held.delete(subscriber);
      // Guarded on identity so a stale destructor cannot drop a set a later
      // subscription re-created under the same key.
      if (held.size === 0 && this.keyedSubscribers.get(key) === held)
        this.keyedSubscribers.delete(key);
    };
  }

  /**
   * Runs fn with event delivery deferred: writes apply to entries immediately, and
   * every event they produce is delivered as one batch when the outermost batch exits.
   * Each holder then learns of the written keys once. Delivery stays synchronous,
   * inside this call. Nested batches join the outermost one. Events flush even when fn
   * throws, since the entries they describe were already applied.
   */
  batch<T>(fn: () => T): T {
    if (this.batching != null) return fn();
    const events: TableEvent<Key, Value>[] = [];
    const written = new Set<Key>();
    this.batching = events;
    this.writtenInBatch = written;
    try {
      return fn();
    } finally {
      this.batching = null;
      this.writtenInBatch = null;
      if (events.length > 0) this.flush(events);
      if (written.size > 0) {
        const keys = [...written];
        this.holders.forEach((holder) => holder.written?.(keys));
      }
    }
  }

  private notify(event: TableEvent<Key, Value>) {
    this.changes++;
    if (this.batching != null) {
      this.batching.push(event);
      return;
    }
    this.flush([event]);
  }

  private flush(events: TableEvent<Key, Value>[]) {
    for (const event of events) {
      this.deliver(this.keyedSubscribers.get(event.key), event);
      this.deliver(this.broadSubscribers, event);
    }
    for (const subscriber of this.batchSubscribers)
      try {
        subscriber(events);
      } catch (exc) {
        this.onError(new InternalError("notify", { cause: exc, records: this.name }));
      }
  }

  private deliver(
    subscribers: Iterable<TableSubscriber<Key, Value>> | undefined,
    event: TableEvent<Key, Value>,
  ) {
    if (subscribers == null) return;
    for (const subscriber of subscribers)
      try {
        subscriber(event);
      } catch (exc) {
        this.onError(new InternalError("notify", { cause: exc, records: this.name }));
      }
  }
}

/**
 * A mirror listener declaration: keeps the owning table current from one stream
 * channel. Built with {@link createSetListener}, {@link createDeleteListener}, or
 * {@link createFetchListener}; bound to its table by the cache.
 */
export interface ListenerSpec<
  Key extends record.Key = record.Key,
  Value extends state.State = state.State,
> {
  /** Binds the declaration to the owning table as a raw channel listener. */
  bind: (table: Table<Key, Value>) => Listener;
}

/**
 * Declares that the channel broadcasts records to mirror into the table. By default the
 * parsed record keys itself (`changed.key`) and is stored as-is; `key` derives the
 * entry key, `value` transforms the record and may merge with the previous entry
 * (return null/undefined to skip the write). Without `key`, a record that fails the
 * schema is fetched again by its key.
 */
export const createSetListener = <
  Z extends z.ZodType,
  Key extends record.Key = record.Key,
  Value extends state.State = state.State,
>(
  channel: string,
  schema: Z,
  opts: {
    key?: (changed: z.output<Z>) => Key;
    value?: (changed: z.output<Z>, prev: Value | undefined) => Value | null | undefined;
  } = {},
): ListenerSpec<Key, Value> => {
  const {
    key = (changed) => (changed as record.Keyed<Key>).key,
    value = (changed) => changed as Value,
  } = opts;
  return {
    bind: (table): Listener<Z> => ({
      channel,
      records: table.name,
      schema,
      onChange: (changed) => {
        table.batch(() =>
          changed.forEach((c) =>
            table.mirrorSet(key(c), (prev) => value(c, prev) ?? undefined),
          ),
        );
      },
      // A derived key can read fields that an invalid record lacks.
      onInvalid:
        opts.key != null
          ? undefined
          : (raw) => {
              const keyed = keyedZ.safeParse(raw);
              if (keyed.success) table.refetch([keyed.data.key as Key]);
            },
    }),
  };
};

/**
 * Declares that the channel broadcasts deletions to mirror into the table. By default
 * the parsed value is the entry key; `key` derives it instead.
 */
export const createDeleteListener = <
  Z extends z.ZodType,
  Key extends record.Key = record.Key,
  Value extends state.State = state.State,
>(
  channel: string,
  schema: Z,
  opts: { key?: (changed: z.output<Z>) => Key } = {},
): ListenerSpec<Key, Value> => {
  const { key = (changed) => changed as Key } = opts;
  return {
    bind: (table): Listener<Z> => ({
      channel,
      records: table.name,
      schema,
      onChange: (changed) => {
        table.mirrorDelete(changed.map((c) => key(c)));
      },
    }),
  };
};

/**
 * Declares that the channel announces keys whose records changed. Announced keys the
 * table holds are refetched through the table's fetch and overwrite their entries. So
 * is a key whose first fetch is in flight, once it lands. The rest are ignored, so a
 * client never fetches a record it did not read.
 */
export const createFetchListener = <
  Z extends z.ZodType<Key | Key[]>,
  Key extends record.Key = record.Key,
  Value extends state.State = state.State,
>(
  channel: string,
  schema: Z,
): ListenerSpec<Key, Value> => ({
  bind: (table): Listener<Z> => ({
    channel,
    records: table.name,
    schema,
    // A refetch in the background keeps later frames off the network round trip.
    onChange: (changed) => {
      const keys = changed.flatMap((c) => array.toArray(c));
      // A fetch in flight that predates the write fetches its key again.
      keys.filter((k) => !table.has(k)).forEach((k) => table.stampWrite(k));
      table.refetch(keys.filter((k) => table.has(k)));
    },
  }),
});

export const partialUpdate = <Key extends record.Key, Value extends object>(
  table: Table<Key, Value>,
  key: Key,
  value: Partial<Value>,
): destructor.Destructor =>
  table.set(key, (p) => (p == null ? undefined : { ...p, ...value }));

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { query, type Synnax } from "@synnaxlabs/client";
import { useMemoDeepEqual } from "@synnaxlabs/lyra/memo";
import { type destructor, map } from "@synnaxlabs/x";
import { useLayoutEffect, useRef } from "react";

export interface RetrieveParams<Query extends query.Params> {
  client: Synnax;
  query: Query;
}

interface UseMemoQuery {
  <Query extends query.Params>(q: Query, normalize?: (query: Query) => Query): Query;
  <Query extends query.Params>(
    q: Query | null,
    normalize?: (query: Query) => Query,
  ): Query | null;
}

/** Normalizes the query and stabilizes its identity across renders. */
export const useMemoQuery = (<Query extends query.Params>(
  q: Query | null,
  normalize?: (query: Query) => Query,
): Query | null =>
  useMemoDeepEqual(q == null || normalize == null ? q : normalize(q))) as UseMemoQuery;

/** The answer a fetch settled to: its data, or the error it failed with. */
export type Settled<Data> = { data: Data } | { error: Error };

/**
 * Fetch dedup and settled answers for queries the domain client does not cache. Entries
 * persist until the next fetch of the same query replaces them, or until the cache
 * serves the query; an answer the cache serves never populates `settled`. Scoped per
 * client so a settled error never outlives the client whose fetch produced it, and
 * settled errors are dropped when the connection epoch advances. Capped: write through
 * {@link setSettled}, which evicts the oldest entry past the cap.
 */
export interface LocalCache<Data> {
  epoch: number;
  inFlight: Map<string, Promise<Data>>;
  settled: Map<string, Settled<Data>>;
  /**
   * Bumped by {@link invalidate} while a fetch runs, so a fetch started before it
   * settles nothing. Dropped when the query's last fetch ends.
   */
  generations: Map<string, number>;
  /** Running fetches by query hash, including ones {@link invalidate} discarded. */
  fetches: Map<string, number>;
  /** Readers by query hash. Write through {@link subscribeReader}. */
  listeners: Map<string, Set<() => void>>;
}

const SETTLED_CAP = 256;

/**
 * Inserts a settled entry, evicting the oldest-inserted one once the cap is
 * reached. Settled data pins its answer in memory for the client's lifetime, so an
 * unbounded map leaks across a long session's distinct queries. An evicted entry
 * costs a refetch on the next read, never correctness.
 */
const setSettled = <Data>(
  local: LocalCache<Data>,
  hash: string,
  entry: Settled<Data>,
): void => {
  const { settled } = local;
  settled.delete(hash);
  settled.set(hash, entry);
  if (settled.size > SETTLED_CAP) {
    const oldest = settled.keys().next().value;
    if (oldest != null) settled.delete(oldest);
  }
  notifyReaders(local, hash);
};

/**
 * Calls `notify` after each fetched answer and each {@link setSettled} for the query
 * hash.
 */
export const subscribeReader = <Data>(
  local: LocalCache<Data>,
  hash: string,
  notify: () => void,
): destructor.Destructor => {
  const readers = map.getOrInsert(local.listeners, hash, () => new Set());
  readers.add(notify);
  return () => {
    readers.delete(notify);
    if (readers.size === 0 && local.listeners.get(hash) === readers)
      local.listeners.delete(hash);
  };
};

// The discarded fetch's answer is dropped when it lands.
const discardFetch = <Data>(local: LocalCache<Data>, hash: string): void => {
  local.inFlight.delete(hash);
  if (local.fetches.has(hash))
    local.generations.set(hash, generationOf(local, hash) + 1);
};

/**
 * Discards a query's settled answer and its in-flight fetch, so the next read fetches
 * again.
 */
export const invalidate = <Data>(local: LocalCache<Data>, hash: string): void => {
  local.settled.delete(hash);
  discardFetch(local, hash);
};

/**
 * Drops the settled answer of a query that the domain cache serves. A gap in the cache
 * then fetches again, instead of reading an older answer or error.
 */
export const dropServed = <Data>(local: LocalCache<Data>, hash: string): void => {
  local.settled.delete(hash);
};

const holdGeneration = <Data>(local: LocalCache<Data>, hash: string): (() => void) => {
  map.increment(local.fetches, hash);
  return () => {
    const remaining = (local.fetches.get(hash) ?? 1) - 1;
    if (remaining > 0) {
      local.fetches.set(hash, remaining);
      return;
    }
    local.fetches.delete(hash);
    local.generations.delete(hash);
  };
};

const generationOf = <Data>(local: LocalCache<Data>, hash: string): number =>
  local.generations.get(hash) ?? 0;

const notifyReaders = <Data>(local: LocalCache<Data>, hash: string): void => {
  const listeners = local.listeners.get(hash);
  if (listeners != null) for (const l of listeners) l();
};

export const localFor = <Data>(
  locals: WeakMap<Synnax, LocalCache<Data>>,
  client: Synnax,
): LocalCache<Data> => {
  const { epoch } = client.connection.status.details;
  const existing = locals.get(client);
  if (existing == null) {
    const local: LocalCache<Data> = {
      epoch,
      inFlight: new Map(),
      settled: new Map(),
      generations: new Map(),
      fetches: new Map(),
      listeners: new Map(),
    };
    locals.set(client, local);
    return local;
  }
  if (existing.epoch !== epoch) {
    existing.epoch = epoch;
    // A reconnected cluster may well answer a query the dead one could not.
    // Settled data survives: it is still the best answer until refetched.
    for (const [hash, entry] of existing.settled)
      if ("error" in entry) existing.settled.delete(hash);
  }
  return existing;
};

export interface FetchErrorParams {
  cause: unknown;
  error: Error;
}

export interface EnsureFetchParams<
  Query extends query.Params,
  Data extends query.Data,
> {
  name: string;
  retrieve: (params: RetrieveParams<Query>) => Promise<Data>;
  /**
   * Reports whether the fetched answer lands somewhere the next render reads.
   * An answer that does not is kept in `settled` instead.
   */
  getCached?: (params: RetrieveParams<Query>) => query.Cached<Data> | undefined;
  /**
   * Offers a failed fetch a second chance, returning a promise that supersedes
   * the failure or null to settle it. The fetch settles the promise's answer.
   */
  onFetchError?: (
    params: RetrieveParams<Query>,
    errorParams: FetchErrorParams,
  ) => Promise<Data> | null;
  local: LocalCache<Data>;
}

/** Joins the query's in-flight fetch, starting one when none exists. */
export const ensureFetch = <Query extends query.Params, Data extends query.Data>(
  params: RetrieveParams<Query>,
  fetchParams: EnsureFetchParams<Query, Data>,
): Promise<Data> => {
  const { name, retrieve, getCached, onFetchError, local } = fetchParams;
  const hash = query.hash(params.query);
  // A reader waiting on a discarded fetch gets the answer that replaced it, starting a
  // fetch when no other reader has. A refresh keeps the settled answer while its fetch
  // runs, so the running fetch comes first.
  const follow = async (): Promise<Data> => {
    if (local.inFlight.has(hash)) return await ensureFetch(params, fetchParams);
    const settled = local.settled.get(hash);
    if (settled != null) {
      if ("error" in settled) throw settled.error;
      return settled.data;
    }
    const cached = getCached?.(params);
    if (!query.isLive(cached)) return await ensureFetch(params, fetchParams);
    return cached;
  };
  let promise = local.inFlight.get(hash);
  if (promise == null) {
    // The local cache learns of a reconnect only when a reader renders, so the fetch
    // reads the connection itself.
    const epochOf = (): number => params.client.connection.status.details.epoch;
    const epoch = epochOf();
    const generation = generationOf(local, hash);
    const release = holdGeneration(local, hash);
    const current = (): boolean => generationOf(local, hash) === generation;
    const land = async (data: Data): Promise<Data> => {
      if (!current()) return await follow();
      // An answer the domain cache serves is read from there; one that never
      // reaches it is kept locally instead.
      if (getCached?.(params) === undefined) setSettled(local, hash, { data });
      else {
        dropServed(local, hash);
        notifyReaders(local, hash);
      }
      local.inFlight.delete(hash);
      return data;
    };
    const fail = async (error: Error): Promise<Data> => {
      if (!current()) return await follow();
      // A reconnected Core may answer what the old connection could not.
      if (epochOf() !== epoch) {
        local.inFlight.delete(hash);
        return await ensureFetch(params, fetchParams);
      }
      // A push can fill the cache while the fetch runs. The cache then answers, and an
      // error settled here would show again at the next gap in the cache.
      if (getCached?.(params) !== undefined) {
        dropServed(local, hash);
        local.inFlight.delete(hash);
        notifyReaders(local, hash);
        throw error;
      }
      // A failed fetch writes nothing getCached can serve, so the error must
      // settle locally or the next render refetches forever.
      setSettled(local, hash, { error });
      local.inFlight.delete(hash);
      throw error;
    };
    promise = retrieve(params).then(land, async (cause: unknown) => {
      const error = new Error(`Failed to retrieve ${name}`, { cause });
      if (!current()) return await follow();
      const retried = onFetchError?.(params, { cause, error });
      if (retried == null) return await fail(error);
      return await retried.then(land, fail);
    });
    promise = promise.finally(release);
    local.inFlight.set(hash, promise);
  }
  return promise;
};

/**
 * Fetches the query again. Readers keep the settled answer until the new one replaces
 * it, and the answer of a fetch already running is dropped.
 */
export const refresh = <Query extends query.Params, Data extends query.Data>(
  params: RetrieveParams<Query>,
  fetchParams: EnsureFetchParams<Query, Data>,
): void => {
  discardFetch(fetchParams.local, query.hash(params.query));
  // A failure settles, and the readers show it.
  ensureFetch(params, fetchParams).catch(() => {});
};

export interface PendingFetch {
  /** The promises the attempt being replayed passed to `use`, by call. */
  signals: readonly Promise<void>[];
  /** Records the promise this attempt passes to its `use` call at the index. */
  hold: (index: number, signal: Promise<void>) => Promise<void>;
}

/**
 * Remembers the promises an attempt suspends on until the render commits. React 19
 * gives a replayed `use` call the promise its attempt recorded at the same call, and
 * ends a replayed component's recorded hook list at that call. A replay must pass the
 * same promise to each `use` call, or React logs an uncached promise and every hook
 * after the read reads a list that has already run out.
 * @returns a new object on each render, so a compiled caller runs again any call that
 * takes it, such as {@link signalFor}.
 */
export const usePendingFetch = <Query extends query.Params>(
  q: Query | null,
): PendingFetch => {
  // A replay must read the promises its suspended attempt wrote, which only a ref holds
  // across the replay.
  "use no memo";
  const pending = useRef<{ query: Query | null; signals: Promise<void>[] } | null>(
    null,
  );
  useLayoutEffect(() => {
    pending.current = null;
  });
  /* eslint-disable synnax/react-compiler */
  const held = pending.current;
  return {
    signals: held != null && held.query === q ? held.signals : [],
    hold: (index, signal) => {
      if (pending.current?.query !== q) pending.current = { query: q, signals: [] };
      pending.current.signals[index] = signal;
      return signal;
    },
  };
  /* eslint-enable synnax/react-compiler */
};

const READY: Promise<void> = Object.assign(Promise.resolve(), {
  status: "fulfilled" as const,
  value: undefined,
});

/** @returns the answer the query settled to, if the local cache holds one. */
export const settledFor = <Query extends query.Params, Data>(
  params: RetrieveParams<Query>,
  local: LocalCache<Data>,
): Settled<Data> | undefined => local.settled.get(query.hash(params.query));

/**
 * @returns the promise a read passes to its `use` call at the index: the one the
 * replayed attempt passed there, a fulfilled one when the read's state holds an answer,
 * or one that resolves when the query's fetch ends. It never rejects and carries no
 * answer: after its `use`, the read answers from its state, and calls `use` at the next
 * index when the state holds none.
 */
export const signalFor = <Query extends query.Params, Data extends query.Data>(
  params: RetrieveParams<Query>,
  fetchParams: EnsureFetchParams<Query, Data>,
  pending: PendingFetch,
  index: number,
  answered: boolean,
): Promise<void> => {
  const held = pending.signals[index];
  if (held != null) return held;
  if (answered) return pending.hold(index, READY);
  // A failed fetch settles its error first, and the read throws it from there.
  const ended = ensureFetch(params, fetchParams).then(
    () => {},
    () => {},
  );
  return pending.hold(index, ended);
};

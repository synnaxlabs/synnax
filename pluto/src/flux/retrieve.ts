// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  DisconnectedError,
  isConnectionError,
  NotFoundError,
  query,
  type Synnax as Client,
  UnexpectedError,
} from "@synnaxlabs/client";
import { useSyncExternalStoreWithSelector } from "@synnaxlabs/lyra/hooks";
import {
  array,
  type destructor,
  sleep,
  type state,
  strings,
  sync,
  TimeSpan,
} from "@synnaxlabs/x";
import { use, useEffect, useRef, useSyncExternalStore } from "react";

import type { flux } from "@/flux/aether";
import { DeletedError, type Tombstone, tombstoneOf } from "@/flux/errors";
import {
  errorResult,
  loadingResult,
  noQueryResult,
  nullClientResult,
  type Result,
  successResult,
} from "@/flux/result";
import { Suspend } from "@/flux/suspend";
import { Synnax } from "@/synnax";

// Bound at module scope: hooks bind `query` to the caller's params object.
const { Deleted, isLive } = query;

export type RetrieveParams<Query extends query.Params> = Suspend.RetrieveParams<Query>;

/**
 * Binds a query definition onto its domain client's read surface: fetch =
 * `retrieve`, live updates = `onChange`, snapshot = `getCached`. Flux holds no
 * cache of its own; queries without `onChange` and `getCached` fetch on every
 * mount and never receive live updates.
 */
export interface CreateRetrieveParams<
  Query extends query.Params,
  Data extends query.Data,
> extends flux.Definition<Query, Data> {
  /**
   * Holds the previous answer whenever the next one compares equal, so readers
   * re-render only on changes the answer expresses. Defaults to element-wise
   * identity for list answers, which is what a `getCached` that composes entries
   * out of the domain client's tables needs. Override only for an answer whose
   * equality the default reads as a change.
   */
  equal?: (prev: Data, next: Data) => boolean;
  /**
   * Canonicalizes the caller's query before anything reads it: `retrieve`,
   * `onChange`, and `getCached` all receive the one normalized, identity-stable
   * object. Merge defaults here instead of at each callback, where a per-call
   * spread would mint a fresh object and miss the client's query memos. Must
   * preserve fields it does not set, so selector-only extensions survive.
   */
  normalizeQuery?: <Q extends Query>(query: Q) => Q;
  /**
   * Holds a not-found pending for a short wait instead of settling it, for documents a
   * reference can reach a reader ahead of: a panel tab minted in another window names
   * its view before that view's create broadcast lands. Every other reader shows
   * absence at once. Requires `onChange` and `getCached`.
   */
  awaitCreation?: boolean;
  /**
   * Asks again, with a widening wait, when a fetch fails because the Core could not be
   * reached. For reads a surface cannot render without: a settled failure holds until
   * something invalidates it, so one unlucky moment reads as a lasting one.
   */
  retryUnreachable?: boolean;
  /**
   * The hook that gives the client. Defaults to {@link Synnax.use}. A record that lives
   * on the Core of the window, such as a panel, takes {@link Synnax.useWindow}.
   */
  useClient?: () => Client | null;
}

// The domain query cache interns its answers, so identity holds for anything
// it serves. This backstops a hand-written getCached that allocates instead,
// which would otherwise spin useSyncExternalStore forever.
const answersEqual = <Data>(prev: Data, next: Data): boolean =>
  Array.isArray(prev) && Array.isArray(next)
    ? array.equal(prev, next)
    : Object.is(prev, next);

/**
 * Calls `notify` when the query's cached answer may have changed: on its change events,
 * and when a fetch answers, since a fetch can fill the cache with no change event.
 */
const subscribeToCache = <Query extends query.Params, Data extends query.Data>(
  locals: WeakMap<Client, Suspend.LocalCache<Data>>,
  client: Client,
  memoQuery: Query,
  {
    onChange,
    getCached,
  }: Pick<CreateRetrieveParams<Query, Data>, "onChange" | "getCached">,
  notify: () => void,
): destructor.Destructor => {
  const local = Suspend.localFor(locals, client);
  const hash = query.hash(memoQuery);
  const params = { client, query: memoQuery };
  // The cache can start to serve the query while no reader is subscribed.
  const dropIfServed = () => {
    if (getCached?.(params) !== undefined) Suspend.dropServed(local, hash);
  };
  dropIfServed();
  const releaseReader = Suspend.subscribeReader(local, hash, notify);
  const release = onChange?.(params, () => {
    dropIfServed();
    notify();
  });
  return () => {
    releaseReader();
    release?.();
  };
};

/** A live answer a hook keeps across renders, valid only for its query and client. */
interface Held<Query, Data> {
  query: Query;
  client: Client;
  value: Data;
}

const isHeld = <H extends Held<unknown, unknown>>(
  held: H | null,
  query: unknown,
  client: Client,
): held is H => held != null && held.query === query && held.client === client;

interface UseCachedSnapshotParams<
  Query extends query.Params,
  Data extends query.Data,
> extends Pick<CreateRetrieveParams<Query, Data>, "onChange" | "getCached" | "equal"> {}

/**
 * Subscribes to the query's cached answer and reads it as a snapshot stable
 * enough for `useSyncExternalStore`: an answer equal to the one before it keeps
 * the earlier reference. Returns undefined when there is no client or query.
 */
const useCachedSnapshot = <Query extends query.Params, Data extends query.Data>(
  locals: WeakMap<Client, Suspend.LocalCache<Data>>,
  memoQuery: Query | null,
  client: Client | null,
  { onChange, getCached, equal = answersEqual }: UseCachedSnapshotParams<Query, Data>,
): query.Cached<Data> | undefined => {
  const held = useRef<Held<Query, Data> | null>(null);
  return useSyncExternalStore(
    (notify) => {
      if (client == null || memoQuery == null) return NOOP_SUBSCRIBE();
      return subscribeToCache(
        locals,
        client,
        memoQuery,
        { onChange, getCached },
        notify,
      );
    },
    () => {
      if (client == null || memoQuery == null) return undefined;
      const next = getCached?.({ client, query: memoQuery });
      if (!isLive<Data>(next)) return next;
      const prev = held.current;
      if (isHeld(prev, memoQuery, client) && equal(prev.value, next)) return prev.value;
      held.current = { query: memoQuery, client, value: next };
      return next;
    },
  );
};

/**
 * Subscribes to the query's settled entry, which holds the answer to a retrieve the
 * domain cache never serves. Returns undefined when there is no client, no query, or no
 * entry.
 */
const useSettled = <Query extends query.Params, Data extends query.Data>(
  locals: WeakMap<Client, Suspend.LocalCache<Data>>,
  client: Client | null,
  memoQuery: Query | null,
): Suspend.Settled<Data> | undefined => {
  const hash = memoQuery == null ? null : query.hash(memoQuery);
  return useSyncExternalStore(
    (notify: () => void) => {
      if (client == null || hash == null) return NOOP_SUBSCRIBE();
      return Suspend.subscribeReader(Suspend.localFor(locals, client), hash, notify);
    },
    () => {
      if (client == null || hash == null) return undefined;
      return Suspend.localFor(locals, client).settled.get(hash);
    },
  );
};

/**
 * A Suspense-shaped retrieve hook. It returns the resolved value or suspends on the
 * in-flight promise. Concurrent reads of the same query share one fetch through the
 * in-flight map of Flux. Client-side listeners push new values into the cache, which
 * notifies subscribed consumers without re-suspending.
 */
export interface Use<Query extends query.Params, Data extends state.State> {
  (query: Query): Data;
}

/**
 * Suspends until the cache holds the query, then returns nothing and subscribes to
 * nothing. Use it only when the parent must branch on the data, or to merge the same
 * fetch of many children into one. Use `use` when the caller needs the data or must
 * render again when the data changes.
 */
export interface UseEnsure<Query extends query.Params> {
  (query: Query): void;
}

/**
 * Returns a callback discarding a query's settled answer and any fetch still running,
 * so the next suspending read fetches again. A settled failure re-throws on every
 * render, so resetting an error boundary alone lands straight back on it.
 */
export interface UseInvalidate<Query extends query.Params> {
  (): (query: Query) => void;
}

/**
 * Returns a callback that fetches a query again. Mounted readers keep showing the
 * answer they hold until the new one replaces it.
 */
export interface UseRefresh<Query extends query.Params> {
  (): (query: Query) => void;
}

/**
 * A hook reading a deletion as a value instead of throwing it: a Tombstone, which
 * holds the deleted record's name, while the record is deleted, null while it is
 * present, re-rendering when that flips. Reach for it only where rendering absence is
 * the caller's job, so a restore heals the surface without an error boundary to reset.
 * Every other read should suspend and throw.
 */
export interface UseTombstone<Query extends query.Params> {
  (query: Query): Tombstone | null;
}

/**
 * A warm-cache projected read: returns the selected slice of the query's cached
 * answer and re-renders only when that slice changes. Never suspends and never
 * fetches; a parent must have retrieved the query (see useEnsure).
 * @throws {NotFoundError} when nothing is cached for the query.
 * @throws {DeletedError} when the cached answer is a tombstone.
 * @throws {DisconnectedError} when no Core is connected.
 */
export interface UseSelect<Query extends query.Params, Selected> {
  (query: Query): Selected;
}

/**
 * A reactive read for callers that must handle loading and failure themselves, where
 * suspension is illegal or absence is a state to render rather than an error. Serves
 * the cached answer, subscribes for changes, and kicks a deduped background fetch on a
 * cold miss. Never suspends and never throws: the variant reports loading, success, and
 * failure, a null query or absent client reads as disabled, and an answer the domain
 * cache never holds is served once, from the fetch. Reach for `use` wherever the caller
 * may suspend.
 */
export interface UseResult<Query extends query.Params, Data extends state.State> {
  (query: Query | null): Result<Data>;
}

/**
 * Projects a cached answer onto the slice a selector returns. It receives the client
 * that owns the answer, so a projection can reuse work cached on that client.
 */
export type Select<Data, Query, Selected> = (
  data: Data,
  query: Query,
  client: Client,
) => Selected;

/**
 * Mints a {@link UseSelect} sharing the definition's cache wiring. ExtendedQuery adds
 * selector-only fields (a node key, a tab key) the select projection needs; the cache
 * layer ignores them when addressing the record.
 */
export interface CreateSelector<Query extends query.Params, Data extends query.Data> {
  <Selected, ExtendedQuery extends Query = Query>(
    select: Select<Data, ExtendedQuery, Selected>,
    equal?: (a: Selected, b: Selected) => boolean,
  ): UseSelect<ExtendedQuery, Selected>;
}

/**
 * Mints a {@link UseResult}-shaped hook that re-renders only when the selected slice
 * of the answer changes: {@link UseSelect}'s render gating with {@link UseResult}'s
 * contract — fetch on a cold miss, never suspend, never throw. For absence-tolerant
 * narrow readers; warm-cache readers under a parent retrieve use
 * {@link CreateSelector}.
 */
export interface CreateResultSelector<
  Query extends query.Params,
  Data extends query.Data,
> {
  <Selected extends state.State, ExtendedQuery extends Query = Query>(
    select: Select<Data, ExtendedQuery, Selected>,
    equal?: (a: Selected, b: Selected) => boolean,
  ): UseResult<ExtendedQuery, Selected>;
}

/**
 * Returns a function that reads the live cached answer when it is called, or undefined
 * while the cache holds none. The caller does not render again when the answer changes.
 */
export interface UseRead<Query extends query.Params, Data extends query.Data> {
  (query: Query): () => Data | undefined;
}

export interface CreateRetrieveReturn<
  Query extends query.Params,
  Data extends state.State,
> {
  use: Use<Query, Data>;
  useEnsure: UseEnsure<Query>;
  useResult: UseResult<Query, Data>;
  useInvalidate: UseInvalidate<Query>;
  useRefresh: UseRefresh<Query>;
  useTombstone: UseTombstone<Query>;
  useRead: UseRead<Query, Data>;
  createSelector: CreateSelector<Query, Data>;
  createResultSelector: CreateResultSelector<Query, Data>;
}

/** The definition plus its per-client local cache, built once per createRetrieve and
 *  shared by every hook call, so renders mint no per-call params object. */
interface Context<
  Query extends query.Params,
  Data extends query.Data,
> extends CreateRetrieveParams<Query, Data> {
  locals: WeakMap<Client, Suspend.LocalCache<Data>>;
}

const NOOP_SUBSCRIBE = () => () => {};

/**
 * How long a not-found suspending read stays pending before the not-found
 * becomes final. Only queries that set `awaitCreation` wait.
 */
const NOT_FOUND_WAIT = TimeSpan.seconds(5);

const waitForCreation = async <Query extends query.Params, Data extends query.Data>(
  params: Suspend.RetrieveParams<Query>,
  {
    name,
    error,
    onChange,
    getCached,
  }: Required<Pick<CreateRetrieveParams<Query, Data>, "onChange" | "getCached">> & {
    name: string;
    error: Error;
  },
): Promise<Data> => {
  let disconnect: destructor.Destructor | undefined;
  const found = new Promise<query.Cached<Data>>((resolve) => {
    disconnect = onChange(params, (result) => {
      if (result !== undefined) resolve(result);
    });
    // The document may have landed, or been deleted, between the failed
    // fetch and the subscription mounting.
    const cached = getCached(params);
    if (cached !== undefined) resolve(cached);
  });
  let result: query.Cached<Data>;
  try {
    result = await sync.withTimeout(found, NOT_FOUND_WAIT, () => error);
  } finally {
    disconnect?.();
  }
  if (Deleted.matches<Data>(result))
    throw new DeletedError(`${strings.capitalize(name)} was deleted`, result.corpse);
  return result;
};

/** Attempts a fetch gets after the Core first proves unreachable. */
const UNREACHABLE_RETRIES = 3;

/** Wait before the first retry. Each later one waits twice as long. */
const RETRY_BASE = TimeSpan.milliseconds(250);

/**
 * Repeats a fetch the Core was unreachable for, failing once the attempts run out or
 * the Core answers with something other than a dead connection.
 */
const retryUnreachableFetch = <Query extends query.Params, Data extends query.Data>(
  params: Suspend.RetrieveParams<Query>,
  { name, retrieve }: Pick<CreateRetrieveParams<Query, Data>, "name" | "retrieve">,
): Promise<Data> => {
  const attempt = async (n: number): Promise<Data> => {
    await sleep.sleep(RETRY_BASE.milliseconds * 2 ** (n - 1));
    try {
      return await retrieve(params);
    } catch (cause) {
      if (n < UNREACHABLE_RETRIES && isConnectionError(cause))
        return await attempt(n + 1);
      throw new Error(`Failed to retrieve ${name}`, { cause });
    }
  };
  return attempt(1);
};

interface FetchParamsSource<
  Query extends query.Params,
  Data extends query.Data,
> extends Pick<
  CreateRetrieveParams<Query, Data>,
  "name" | "retrieve" | "onChange" | "getCached" | "awaitCreation" | "retryUnreachable"
> {
  local: Suspend.LocalCache<Data>;
}

const fetchParamsFor = <Query extends query.Params, Data extends query.Data>({
  name,
  retrieve,
  onChange,
  getCached,
  awaitCreation = false,
  retryUnreachable = false,
  local,
}: FetchParamsSource<Query, Data>): Suspend.EnsureFetchParams<Query, Data> => ({
  name,
  retrieve,
  getCached,
  local,
  onFetchError: (params, { cause, error }) => {
    // A not-found on a query that awaits creation stays pending: the reference may have
    // outrun its document's create broadcast, which the subscription will deliver.
    if (
      awaitCreation &&
      onChange != null &&
      getCached != null &&
      NotFoundError.matches(cause)
    )
      return waitForCreation(params, { name, error, onChange, getCached });
    if (retryUnreachable && isConnectionError(cause))
      return retryUnreachableFetch(params, { name, retrieve });
    // Every other failure settles.
    return null;
  },
});

/**
 * @returns the answer the domain cache holds, then the settled one, or null when
 * neither holds one.
 * @throws {DeletedError} if the domain cache holds a tombstone.
 * @throws the error the query settled to.
 */
const answerOf = <Data extends query.Data>(
  name: string,
  cached: query.Cached<Data> | undefined,
  settled: Suspend.Settled<Data> | undefined,
): { data: Data } | null => {
  if (cached !== undefined) {
    if (Deleted.matches<Data>(cached))
      throw new DeletedError(`${strings.capitalize(name)} was deleted`, cached.corpse);
    return { data: cached };
  }
  if (settled == null) return null;
  if ("error" in settled) throw settled.error;
  return settled;
};

const useSuspended = <Query extends query.Params, Data extends query.Data>(
  {
    locals,
    name,
    retrieve,
    onChange,
    getCached,
    equal,
    normalizeQuery,
    awaitCreation,
    retryUnreachable,
    useClient = Synnax.use,
  }: Context<Query, Data>,
  query: Query,
): Data => {
  const memoQuery = Suspend.useMemoQuery(query, normalizeQuery);
  const client = useClient();

  // Every hook runs before the disconnected throw. Gating them on the client
  // would change this hook's count as the connection comes and goes, which
  // corrupts the caller's hook order.
  const cached = useCachedSnapshot<Query, Data>(locals, memoQuery, client, {
    onChange,
    getCached,
    equal,
  });
  // A Suspend.refresh replaces the settled answer of a mounted reader.
  const settled = useSettled<Query, Data>(locals, client, memoQuery);
  const pending = Suspend.usePendingFetch<Query>(memoQuery);

  if (client == null)
    throw new DisconnectedError(`Cannot retrieve ${name}: no Core connected.`);

  const params = { client, query: memoQuery };
  const fetchParams = fetchParamsFor({
    name,
    retrieve,
    onChange,
    getCached,
    awaitCreation,
    retryUnreachable,
    local: Suspend.localFor(locals, client),
  });
  // A change can land after a fetch ends and before React replays the hook, so the
  // answer comes from the state after each `use`, never from the fetch.
  const answered = cached !== undefined || settled != null;
  let index = 0;
  while (true) {
    use(Suspend.signalFor(params, fetchParams, pending, index, answered));
    const answer = answerOf(name, cached, settled);
    if (answer != null) return answer.data;
    index++;
  }
};

const useEnsure = <Query extends query.Params, Data extends query.Data>(
  {
    locals,
    name,
    retrieve,
    onChange,
    getCached,
    normalizeQuery,
    awaitCreation,
    retryUnreachable,
    useClient = Synnax.use,
  }: Context<Query, Data>,
  query: Query,
): void => {
  const memoQuery = Suspend.useMemoQuery(query, normalizeQuery);
  const client = useClient();
  const pending = Suspend.usePendingFetch<Query>(memoQuery);

  if (client == null)
    throw new DisconnectedError(`Cannot retrieve ${name}: no Core connected.`);

  const local = Suspend.localFor(locals, client);
  const params = { client, query: memoQuery };
  const fetchParams = fetchParamsFor({
    name,
    retrieve,
    onChange,
    getCached,
    awaitCreation,
    retryUnreachable,
    local,
  });
  let index = 0;
  while (true) {
    const cached = getCached?.(params);
    const settled = Suspend.settledFor(params, local);
    const answered = cached !== undefined || settled != null;
    use(Suspend.signalFor(params, fetchParams, pending, index, answered));
    if (answerOf(name, cached, settled) != null) return;
    index++;
  }
};

const useInvalidate = <Query extends query.Params, Data extends query.Data>(
  locals: WeakMap<Client, Suspend.LocalCache<Data>>,
  useClient: () => Client | null = Synnax.use,
  normalizeQuery?: <Q extends Query>(query: Q) => Q,
): ((q: Query) => void) => {
  const client = useClient();
  return (q: Query) => {
    if (client == null) return;
    const normalized = normalizeQuery?.(q) ?? q;
    Suspend.invalidate(Suspend.localFor(locals, client), query.hash(normalized));
  };
};

const useRefresh = <Query extends query.Params, Data extends query.Data>({
  locals,
  normalizeQuery,
  name,
  retrieve,
  onChange,
  getCached,
  awaitCreation,
  retryUnreachable,
  useClient = Synnax.use,
}: Context<Query, Data>): ((q: Query) => void) => {
  const client = useClient();
  return (q: Query) => {
    if (client == null) return;
    Suspend.refresh(
      { client, query: normalizeQuery?.(q) ?? q },
      fetchParamsFor({
        name,
        retrieve,
        onChange,
        getCached,
        awaitCreation,
        retryUnreachable,
        local: Suspend.localFor(locals, client),
      }),
    );
  };
};

const useTombstone = <Query extends query.Params, Data extends query.Data>(
  {
    locals,
    onChange,
    getCached,
    equal,
    normalizeQuery,
    useClient = Synnax.use,
  }: Context<Query, Data>,
  query: Query,
): Tombstone | null => {
  const memoQuery = Suspend.useMemoQuery(query, normalizeQuery);
  const client = useClient();
  const cached = useCachedSnapshot<Query, Data>(locals, memoQuery, client, {
    onChange,
    getCached,
    equal,
  });
  return Deleted.matches<Data>(cached) ? tombstoneOf(cached.corpse) : null;
};

const useRead = <Query extends query.Params, Data extends query.Data>(
  { name, getCached, normalizeQuery, useClient = Synnax.use }: Context<Query, Data>,
  query: Query,
): (() => Data | undefined) => {
  const memoQuery = Suspend.useMemoQuery(query, normalizeQuery);
  const client = useClient();
  if (getCached == null)
    throw new UnexpectedError(`Cannot read ${name}: no getCached defined.`);
  return () => {
    if (client == null) return undefined;
    const cached = getCached({ client, query: memoQuery });
    return isLive<Data>(cached) ? cached : undefined;
  };
};

const createSelector = <
  Query extends query.Params,
  Data extends query.Data,
  Selected,
  ExtendedQuery extends Query = Query,
>(
  {
    name,
    onChange,
    getCached,
    equal = answersEqual,
    normalizeQuery,
    useClient = Synnax.use,
  }: CreateRetrieveParams<Query, Data> &
    Required<Pick<CreateRetrieveParams<Query, Data>, "getCached">>,
  select: Select<Data, ExtendedQuery, Selected>,
  selectedEqual?: (a: Selected, b: Selected) => boolean,
): UseSelect<ExtendedQuery, Selected> => {
  const useSelect = (q: ExtendedQuery): Selected => {
    const memoQuery = Suspend.useMemoQuery<ExtendedQuery>(q, normalizeQuery);
    const client = useClient();
    const held = useRef<Held<Query, Data> | null>(null);
    /** missing is the Core's error from a push that says nothing matches. */
    const missing = useRef<Held<Query, Error> | null>(null);
    const computed = useRef<(Held<Query, Data> & { out: Selected }) | null>(null);
    const subscribe = (notify: () => void) => {
      if (onChange == null || client == null) return NOOP_SUBSCRIBE();
      return onChange({ client, query: memoQuery }, (_, error) => {
        missing.current =
          error == null ? null : { query: memoQuery, client, value: error };
        notify();
      });
    };
    const getSnapshot = (): query.Cached<Data> | undefined => {
      if (client == null) return undefined;
      const next = getCached({ client, query: memoQuery });
      const prev = held.current;
      // An invalidated entry repairs under its own subscription; serve the held
      // answer across the gap. A push that says nothing matches ends the gap.
      if (next === undefined)
        return isHeld(prev, memoQuery, client) &&
          !isHeld(missing.current, memoQuery, client)
          ? prev.value
          : undefined;
      if (!isLive<Data>(next)) return next;
      if (isHeld(prev, memoQuery, client) && equal(prev.value, next)) return prev.value;
      held.current = { query: memoQuery, client, value: next };
      return next;
    };
    const selector = (raw: query.Cached<Data> | undefined): Selected => {
      if (client == null)
        throw new DisconnectedError(`Cannot select ${name}: no Core connected.`);
      if (raw === undefined) {
        const gone = missing.current;
        if (isHeld(gone, memoQuery, client)) throw gone.value;
        throw new NotFoundError(
          `Cannot select ${name}: nothing cached. A parent must retrieve it first.`,
        );
      }
      if (Deleted.matches<Data>(raw))
        throw new DeletedError(`${strings.capitalize(name)} was deleted`, raw.corpse);
      const cached = computed.current;
      if (isHeld(cached, memoQuery, client) && cached.value === raw) return cached.out;
      const out = select(raw, memoQuery, client);
      computed.current = { query: memoQuery, client, value: raw, out };
      return out;
    };
    return useSyncExternalStoreWithSelector(
      subscribe,
      getSnapshot,
      selector,
      selectedEqual,
    );
  };
  return useSelect;
};

/** What a result selector's selection resolved to, compared slice-wise so an
 *  answer change outside the slice never re-renders the consumer. */
type Slice<Data, Selected> =
  | { kind: "live"; selected: Selected }
  | { kind: "deleted"; corpse: Data }
  | { kind: "none" };

const NONE_SLICE = { kind: "none" } as const;

const createResultSelector = <
  Query extends query.Params,
  Data extends query.Data,
  Selected extends state.State,
  ExtendedQuery extends Query = Query,
>(
  context: Context<Query, Data>,
  select: Select<Data, ExtendedQuery, Selected>,
  selectedEqual: (a: Selected, b: Selected) => boolean = Object.is,
): UseResult<ExtendedQuery, Selected> => {
  const {
    locals,
    name,
    retrieve,
    onChange,
    getCached,
    equal = answersEqual,
    normalizeQuery,
    awaitCreation,
    retryUnreachable,
    useClient = Synnax.use,
  } = context;
  const sliceEqual = (a: Slice<Data, Selected>, b: Slice<Data, Selected>): boolean => {
    if (a.kind !== b.kind) return false;
    if (a.kind === "live" && b.kind === "live")
      return selectedEqual(a.selected, b.selected);
    if (a.kind === "deleted" && b.kind === "deleted") return a.corpse === b.corpse;
    return true;
  };
  const useResultSelect = (q: ExtendedQuery | null): Result<Selected> => {
    const memoQuery = Suspend.useMemoQuery<ExtendedQuery>(q, normalizeQuery);
    const client = useClient();
    const held = useRef<Held<Query, Data> | null>(null);
    const subscribe = (notify: () => void) => {
      if (client == null || memoQuery == null) return NOOP_SUBSCRIBE();
      return subscribeToCache(
        locals,
        client,
        memoQuery,
        { onChange, getCached },
        notify,
      );
    };
    const getSnapshot = (): query.Cached<Data> | undefined => {
      if (client == null || memoQuery == null) return undefined;
      const next = getCached?.({ client, query: memoQuery });
      if (!isLive<Data>(next)) return next;
      const prev = held.current;
      if (isHeld(prev, memoQuery, client) && equal(prev.value, next)) return prev.value;
      held.current = { query: memoQuery, client, value: next };
      return next;
    };
    const selector = (raw: query.Cached<Data> | undefined): Slice<Data, Selected> => {
      if (client == null || memoQuery == null || raw === undefined) return NONE_SLICE;
      if (Deleted.matches<Data>(raw)) return { kind: "deleted", corpse: raw.corpse };
      return { kind: "live", selected: select(raw, memoQuery, client) };
    };
    const slice = useSyncExternalStoreWithSelector(
      subscribe,
      getSnapshot,
      selector,
      sliceEqual,
    );
    const settled = useSettled<ExtendedQuery, Data>(locals, client, memoQuery);
    // The query that this mount last fetched.
    const fetched = useRef<{ client: Client; query: ExtendedQuery } | null>(null);
    // A reconnect drops a settled failure, and the effect then fetches again.
    const unsettled = settled === undefined;
    // A render React discards must not fetch, and nothing dedupes one once the
    // in-flight entry clears, so the cold path starts its fetch after commit.
    // A settled failure blocks only a fetch of the mount that settled it, so each new
    // mount gets one fresh attempt and a failure cannot loop.
    useEffect(() => {
      if (client == null || memoQuery == null || slice.kind !== "none") return;
      const local = Suspend.localFor(locals, client);
      const params = { client, query: memoQuery };
      const prior = local.settled.get(query.hash(memoQuery));
      if (prior != null && "data" in prior) return;
      const last = fetched.current;
      if (prior != null && last?.client === client && last.query === memoQuery) return;
      fetched.current = { client, query: memoQuery };
      // A failure settles, and the settled subscription reports it.
      Suspend.ensureFetch(
        params,
        fetchParamsFor({
          name,
          retrieve,
          onChange,
          getCached,
          awaitCreation,
          retryUnreachable,
          local,
        }),
      ).catch(() => {});
    }, [client, memoQuery, slice, unsettled]);
    if (client == null) return nullClientResult<Selected>(`retrieve ${name}`);
    if (memoQuery == null) return noQueryResult<Selected>(`retrieve ${name}`);
    if (slice.kind === "live")
      return successResult(`retrieved ${name}`, slice.selected);
    if (slice.kind === "deleted")
      return errorResult(
        `retrieve ${name}`,
        new DeletedError(`${strings.capitalize(name)} was deleted`, slice.corpse),
      );
    if (settled != null)
      return "data" in settled
        ? successResult(`retrieved ${name}`, select(settled.data, memoQuery, client))
        : errorResult(`retrieve ${name}`, settled.error);
    return loadingResult<Selected>(`retrieving ${name}`);
  };
  return useResultSelect;
};

export const createRetrieve = <Query extends query.Params, Data extends query.Data>(
  createParams: CreateRetrieveParams<Query, Data>,
): CreateRetrieveReturn<Query, Data> => {
  const context: Context<Query, Data> = { ...createParams, locals: new WeakMap() };
  const { locals } = context;
  return {
    use: (query: Query) => useSuspended(context, query),
    useEnsure: (query: Query) => useEnsure(context, query),
    useResult: createResultSelector<Query, Data, Data>(context, (data) => data),
    useInvalidate: () =>
      useInvalidate<Query, Data>(
        locals,
        createParams.useClient,
        createParams.normalizeQuery,
      ),
    useRefresh: () => useRefresh<Query, Data>(context),
    useTombstone: (query: Query) => useTombstone(context, query),
    useRead: (query: Query) => useRead(context, query),
    createSelector: <Selected, ExtendedQuery extends Query = Query>(
      select: Select<Data, ExtendedQuery, Selected>,
      equal?: (a: Selected, b: Selected) => boolean,
    ) => {
      const { getCached } = createParams;
      if (getCached == null)
        throw new UnexpectedError(
          `Cannot create a selector for ${createParams.name}: no getCached defined.`,
        );
      return createSelector({ ...createParams, getCached }, select, equal);
    },
    createResultSelector: <
      Selected extends state.State,
      ExtendedQuery extends Query = Query,
    >(
      select: Select<Data, ExtendedQuery, Selected>,
      equal?: (a: Selected, b: Selected) => boolean,
    ) => {
      if (createParams.getCached == null)
        throw new UnexpectedError(
          `Cannot create a result selector for ${createParams.name}: no getCached defined.`,
        );
      return createResultSelector(context, select, equal);
    },
  };
};

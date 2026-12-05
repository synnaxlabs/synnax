// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnaryClient } from "@synnaxlabs/freighter";
import {
  array,
  control,
  type CrudeTimeRange,
  type CrudeTimeStamp,
  DataType,
  deep,
  filter,
  type MultiSeries,
  scheduler,
  sync,
  TimeSpan,
  type TypedArray,
  unique,
  zod,
} from "@synnaxlabs/x";
import { z } from "zod";

import { actions } from "@/actions";
import type { batch } from "@/batch";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  rename,
  scopedActionZ,
} from "@/channel/actions";
import { Paths } from "@/channel/paths";
import {
  isCalculated,
  type Lookup,
  lookupOf,
  lookups,
  type New,
  type Params,
  type PrimitiveParams,
} from "@/channel/payload";
import { createOf, reduceAll } from "@/channel/reduce";
import {
  countLimitedResponseZ,
  type Key,
  keyZ,
  type Name,
  type Operation,
  operationZ,
  type Payload,
  payloadZ,
  resourceID,
  type RetrieveRequest,
  retrieveRequestZ,
  retrieveResponseZ,
  statusZ,
  type Use,
  type Where,
} from "@/channel/types.gen";
import { createLines } from "@/channel/where";
import {
  compareCursors,
  cursor,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
} from "@/channel/where.gen";
import type { Writer } from "@/channel/writer";
import { NotFoundError, ValidationError } from "@/errors";
import type { framer } from "@/framer";
import { group } from "@/group";
import { query } from "@/query";
import type { resource } from "@/resource";
import type { status } from "@/status";
import { util } from "@/util";

export const SET_CHANNEL_NAME = "sy_channel_set";
export const ACTION_CHANNEL_NAME = "sy_channel_action_set";
export const DELETE_CHANNEL_NAME = "sy_channel_delete";

// A compiled Zod schema generates code on its first parse, so the constructor shares
// one schema instead of building one for each channel.
const operationsZ = operationZ.array();

interface CreateOptions {
  retrieveIfNameExists?: boolean;
}

/**
 * Represents a Channel in a Synnax database. Typically, channels should not be
 * instantiated directly, but instead created via the `.channels.create` or retrieved
 * via the `.channels.retrieve` method on a Synnax client. Please refer to the [Synnax
 * documentation](https://docs.synnaxlabs.com/reference/channels) for detailed
 * information on what channels are and how to use them.
 */
export class Channel {
  private readonly frameClient: framer.Client | null;
  /**
   * A unique key identifying the channel in the Synnax database. This key is
   * automatically assigned by Synnax.
   */
  readonly key: Key;
  /**
   * A human-readable name for the channel. This name is not guaranteed to be unique.
   */
  readonly name: string;
  /** The data type of the channel. */
  readonly dataType: DataType;
  /**
   * The key of the node in the Synnax cluster that holds the 'lease' over the channel
   * i.e. it's the only node in the cluster allowed to accept writes to the channel.
   * This property is mostly for internal use.
   */
  readonly leaseholder: number;
  /**
   * The key of the index channel that this channel is associated with i.e. the channel
   * that stores its timestamps.
   */
  readonly index: Key;
  /** This is set to true if the channel is an index channel, and false otherwise. */
  readonly isIndex: boolean;
  /** This is set to true if the channel is built-in, and false otherwise. */
  readonly builtIn: boolean;
  /**
   * Whether the channel is virtual. Virtual channels do not store any data in the
   * database, but can still be used for streaming purposes.
   */
  readonly virtual: boolean;
  /**
   * Only used for calculated channels. Specifies the Arc expression used to evaluate
   * the calculated value
   */
  readonly expression: string;
  readonly operations: Operation[];
  readonly concurrency: control.Concurrency;
  /** The status of the channel. */
  readonly status?: status.Status;
  /** The group the channel sits in, if any. */
  readonly group?: group.Key;
  /**
   * The records that read or write the channel and that the caller can retrieve, set
   * only when a retrieve asks for them.
   */
  readonly uses?: Use[];
  /**
   * The names of the channel's folders from the top, then its name, joined by '.'. Set
   * only by a retrieve with `includePath`, and absent when a folder on it is hidden or
   * not cached. The payload does not carry it.
   */
  readonly path?: string;
  /** Free text that says what the channel holds. */
  readonly description: string;

  constructor(args: New & { frameClient?: framer.Client; uses?: Use[] });

  // Only the Core sets builtIn, so New leaves it out. A payload from the Core holds it.
  constructor({
    dataType,
    name,
    leaseholder = 0,
    key = 0,
    isIndex = false,
    index = 0,
    builtIn = false,
    virtual = false,
    frameClient,
    status: argsStatus,
    expression = "",
    operations = [],
    concurrency = control.Concurrency.exclusive,
    group: groupKey,
    uses,
    path,
    description = "",
  }: New & { frameClient?: framer.Client; uses?: Use[]; builtIn?: boolean }) {
    this.key = zod.parse(keyZ, key, { label: "channel key" });
    this.name = name;
    this.dataType = new DataType(dataType);
    this.leaseholder = leaseholder;
    this.index = zod.parse(keyZ, index, { label: "channel index" });
    this.isIndex = isIndex;
    this.builtIn = builtIn;
    this.virtual = virtual;
    this.expression = expression;
    this.operations = zod.parse(operationsZ, operations, {
      label: "channel operations",
    });
    this.concurrency = concurrency;
    this.group = groupKey;
    this.uses = uses;
    this.path = path;
    this.description = description;
    if (argsStatus != null)
      this.status = zod.parse(statusZ, argsStatus, { label: "channel status" });
    this.frameClient = frameClient ?? null;
  }

  private get framer(): framer.Client {
    if (this.frameClient == null)
      throw new ValidationError("cannot read from a channel that has not been created");
    return this.frameClient;
  }

  /**
   * Returns the payload representation of this channel i.e. a pure JS object with
   * all of the channel fields but without any methods. This is used internally for
   * network transportation, but also provided to you as a convenience.
   */
  get payload(): Payload {
    return zod.parse(
      payloadZ,
      {
        key: this.key,
        name: this.name,
        dataType: this.dataType.valueOf(),
        leaseholder: this.leaseholder,
        index: this.index,
        isIndex: this.isIndex,
        builtIn: this.builtIn,
        virtual: this.virtual,
        expression: this.expression,
        status: this.status,
        operations: this.operations,
        concurrency: this.concurrency,
        group: this.group,
        uses: this.uses,
        description: this.description,
      },
      { label: "channel payload" },
    );
  }

  get isCalculated(): boolean {
    return isCalculated(this.payload);
  }

  /** @returns the resource ID of the channel */
  get resourceID(): resource.ID {
    return resourceID(this.key);
  }

  /**
   * Reads telemetry from the channel between the two timestamps.
   * @returns A typed array containing the retrieved
   */
  async read(tr: CrudeTimeRange): Promise<MultiSeries> {
    return await this.framer.read(tr, this.key);
  }

  /**
   * Writes telemetry to the channel starting at the given timestamp.
   * @param start - The starting timestamp of the first sample in data.
   */
  async write(start: CrudeTimeStamp, data: TypedArray): Promise<void> {
    return await this.framer.write(start, this.key, data);
  }
}

/** Selects the channels to retrieve. */
export type RetrieveMultipleParams = RetrieveRequest;

const retrieveParamsZ = filter.requestInputZ(
  retrieveRequestZ,
  retrieveInputZ(retrieveRequestZ.omit({ where: true }).shape),
);

const retrieveResZ = retrieveResponseZ.extend({
  channels: payloadZ.array().default(() => []),
});

/** The window in which the path reads of single queries share one request. */
const PATH_READ_WINDOW = TimeSpan.milliseconds(10);

/** Names one channel, and asks for its path when `includePath` is true. */
export type RetrieveSingleParams = { key: Key; includePath?: boolean };

type OneParams = query.OneInput<typeof retrieveParamsZ>;

const isOneParams = (params: object): params is RetrieveSingleParams | OneParams =>
  query.addressesOne(params);

/** Statuses, uses, and paths are composed on read. */
const stripComposed = ({
  status: _status,
  uses: _uses,
  path: _path,
  ...rest
}: Payload): Payload => rest;

/** The records that use a channel, keyed by the channel. */
interface Uses {
  key: Key;
  uses?: Use[];
}

const toUses = ({ key, uses }: Payload): Uses => ({ key, uses });

const singleParamsZ = z.union([
  z.strictObject({ key: z.uint32(), includePath: z.boolean().optional() }),
  z.uint32().transform((key) => ({ key })),
]);

/**
 * @returns the where of a strict retrieve that looks up each of lookups, in order: a
 * number as a key, and a string as a path that the Core reads.
 */
const lookupWhere = (lookups: Lookup[]): Where => ({
  or: lookups.map((l) =>
    typeof l === "number" ? { key: { eq: l } } : { path: { eq: l } },
  ),
});

/**
 * @returns the where of a retrieve of lookups that holds a string: the channels at the
 * keys and at the paths, which the Core reads. A miss returns no channel.
 */
const listWhere = (lookups: Lookup[]): Where => {
  const keys = lookups.filter((l): l is Key => typeof l === "number");
  const paths = lookups.filter((l): l is Name => typeof l === "string");
  if (keys.length === 0) return { path: { in: paths } };
  return { or: [{ key: { in: keys } }, { path: { in: paths } }] };
};

/**
 * @returns the payload that each of lookups finds, each payload once, at the first
 * lookup that finds it. A lookup finds a key as {@link lookupOf} reads it, or else a
 * path in NFC.
 */
const inLookupOrder = (lookups: Lookup[], payloads: Payload[]): Payload[] => {
  const byKey = new Map(payloads.map((p) => [p.key, p]));
  const byPath = new Map(payloads.map((p) => [p.path, p]));
  const found = lookups.flatMap((l) => {
    const lookup = typeof l === "number" ? l : lookupOf(l);
    const p =
      typeof lookup === "number"
        ? byKey.get(lookup)
        : byPath.get(lookup.normalize("NFC"));
    return p == null ? [] : [p];
  });
  return unique.by(found, ({ key }) => key);
};

/**
 * The main client class for executing channel operations against a Synnax Core. This
 * class should not be instantiated directly, and instead should be used through the
 * `channels` property of an {@link Synnax} client.
 */
export interface ClientConfig {
  framer: framer.Client;
  unary: UnaryClient;
  writer: Writer;
  statuses: status.Client;
  cache: query.Cache;
  batch: batch.Client;
  /**
   * The channels that announce changes to records that can use a channel. A change on
   * one refetches the uses the client holds.
   */
  usesChannels: string[];
  /** The groups, whose folders the path of each channel passes. */
  groups: group.Client;
}

/**
 * Creates, reads, and deletes channels on a Core. Reach it through `client.channels`.
 * Retrievals are served from a cache that a change stream keeps current, so a repeated
 * read costs nothing.
 */
export class Client extends query.Retriever<
  typeof retrieveParamsZ,
  Key,
  Channel,
  Channel,
  RetrieveSingleParams,
  RetrieveSingleParams
> {
  private readonly cfg: ClientConfig;
  readonly writer: Writer;
  readonly store: query.Table<Key, Channel>;
  private readonly dispatcher: actions.Controller<Key, Channel, Action>;
  /** Builds requests that move channels between groups. */
  readonly setGroupRequest: group.MoveRequest<Key>;
  private readonly usesStore: query.Table<Key, Uses>;
  private readonly usesChanges: { count: number };
  private readonly refetchUses: () => void;
  private readonly paths: Paths;
  /** Reads the paths of the single queries of one window in one request. */
  private readonly pathReads = new scheduler.Batcher<Key>({
    interval: PATH_READ_WINDOW,
    exec: async (entries) => {
      const keys = [...new Set(entries.map(({ req }) => req))];
      const req = { where: { key: { in: keys } }, includePath: true };
      await this.paths.fill((await this.execRetrieve(req)).records);
      entries.forEach(({ resolve }) => resolve());
    },
  });

  constructor(cfg: ClientConfig) {
    const { writer, statuses, cache } = cfg;
    const statusStore = statuses.store;
    const affectedChannelKeys = (event: query.TableEvent<status.Key, status.Status>) =>
      statuses.ownerKeys(event, "channel")?.map(Number) ?? null;
    const sugar = (payload: Payload): Channel => this.sugar(payload);
    const store = cache.createTable<Key, Channel>({
      name: "channels",
      equal: (a, b) => deep.equal(a.payload, b.payload),
      fetch: async (keys) => {
        const { records, seq } = await this.execRetrieve(query.keysRequest(keys));
        return { records: records.map((p) => sugar(stripComposed(p))), seq };
      },
      listen: [query.createDeleteListener(DELETE_CHANNEL_NAME, keyZ)],
    });
    // Every write to a channel reaches the client as actions.
    const dispatcher = new actions.Controller<Key, Channel, Action>({
      store,
      listed: (action) =>
        action.type === "rename" || actions.changesField(action, LIST_FIELDS),
      onError: cache.onError,
      onEpoch: (callback) => cache.onEpoch(callback),
      onStreamDown: (callback) => cache.onStreamDown(callback),
      send: actions.sender(cfg.unary, "/channel/dispatch", dispatchReqZ, dispatchResZ),
      reduce: (ch, acts) => {
        const { next, ...rest } = reduceAll(ch.payload, acts);
        const sugared = sugar(next);
        // An echo that changes nothing keeps the cached channel.
        return {
          next: deep.equal(sugared.payload, ch.payload) ? ch : sugared,
          ...rest,
        };
      },
      createOf: (action) => {
        const created = createOf(action);
        return created == null ? undefined : sugar(created);
      },
    });
    cache.listen(dispatcher.listener(ACTION_CHANNEL_NAME, scopedActionZ));
    const composed = cache.derive<Key, Channel, Channel>({
      name: "channel.composed",
      source: store,
      compose: (record) => this.compose(record.payload, { status: true, uses: false }),
      equal: (a, b) => deep.equal(a.payload, b.payload),
      triggers: [
        query.deriveTrigger(statusStore, (event) => affectedChannelKeys(event)),
      ],
    });
    statuses.holdOwned(store, resourceID);
    // The channel table never holds uses. A retrieve that asks for them reads this one.
    const usesStore = cache.createTable<Key, Uses>({
      name: "channel.uses",
      fetch: async (keys) =>
        (
          await this.execRetrieve({ ...query.keysRequest(keys), includeUses: true })
        ).records.map(toUses),
    });
    // An answer that holds a channel composes its uses too.
    usesStore.hold({ held: () => store.held() });
    store.subscribe((event) => {
      if (event.variant === "delete") usesStore.evict(event.key);
    });
    // The Core announces no change to uses. Refetches run one at a time, so an older
    // reply cannot overwrite a newer one. A change that arrives while a refetch waits
    // joins it.
    const refetchMu = sync.createMutex({ waiting: false });
    const refetchUses = () => {
      if (refetchMu.waiting) return;
      refetchMu.waiting = true;
      refetchMu
        .runExclusive(async () => {
          refetchMu.waiting = false;
          await usesStore.reconcile();
        })
        .catch((exc: unknown) => {
          // The reconcile after the next reconnect fetches the uses again.
          if (query.isOffline(exc)) return;
          cache.onError(new Error("failed to refetch channel uses", { cause: exc }));
        });
    };
    const usesChanges = { count: 0 };
    cfg.usesChannels.forEach((channel) =>
      cache.listen({
        channel,
        schema: z.unknown(),
        onChange: () => {
          usesChanges.count++;
          refetchUses();
        },
      }),
    );
    // Each connection asks the Core for the built-in channels, and the Core checks the
    // built-in line until the first answer lands. A reconnect keeps the last keys until
    // the next answer, since a list that checks the line itself needs them.
    let builtIns: Set<Key> | null = null;
    cache.onEpoch(() => {
      this.execRetrieve({ where: { builtIn: { eq: true } } })
        .then(({ records: channels }) => {
          builtIns = new Set(channels.map(({ key }) => key));
        })
        .catch((exc: unknown) => {
          // The next connection fetches the built-in keys again.
          if (query.isOffline(exc)) return;
          cache.onError(new Error("failed to fetch built-in channels", { cause: exc }));
        });
    });
    const lines = createLines(() => builtIns);
    // A query ranks as a search only for a line that stays the Core's. The built-in
    // line waits for the built-in keys instead, so its list pages by key.
    const lasting = createLines(() => new Set());
    const paths = new Paths({
      channels: store,
      groups: cfg.groups,
      onError: cache.onError,
    });
    const single = cache.queries<RetrieveSingleParams, Channel, Key, Channel>({
      name: "channel",
      table: composed,
      fetch: async (query) => [(await this.fetchSingle(query)).key],
      compose: ([ch], query) => this.composeRequest(ch, query),
      keyOf: (query) => query.key,
      // Status-free fetches and the stream cache calculated channels with no status.
      covers: (ch, query) =>
        (!ch.isCalculated || ch.status != null) &&
        (query.includePath !== true || paths.known(ch)),
      triggers: paths.triggers,
      single: true,
    });
    super(cache, {
      name: "channel",
      table: store,
      request: {
        list: { cursor, compare: compareCursors },
        schema: retrieveParamsZ,
        fetch: async (query) => await this.fetchRequest(query),
        // A channel whose uses the client does not hold fetches the query again, as
        // does one that a built-in line checks before the built-in keys arrive.
        matches: (ch, query) =>
          (query.includeUses === true && usesStore.get(ch.key) == null) ||
          serverComputed(lines, query.where)
            ? null
            : matches(lines, ch, query.where),
        serverComputed: (query) => serverComputed(lasting, query.where),
        triggers: [
          query.trigger(
            statusStore,
            (event, query: RetrieveRequest) =>
              query.includeStatus === true ? affectedChannelKeys(event) : null,
            { contentOnly: true },
          ),
          query.trigger(
            usesStore,
            (event, query: RetrieveRequest) =>
              query.includeUses === true ? [event.key] : null,
            { contentOnly: true },
          ),
          ...paths.triggers,
        ],
      },
      compose: (ch, query) => this.composeRequest(ch, query as RetrieveRequest),
      single: { schema: singleParamsZ, space: single },
    });
    this.cfg = cfg;
    this.writer = writer;
    this.store = store;
    this.dispatcher = dispatcher;
    this.setGroupRequest = group.createMoveRequest((key, acts) =>
      dispatcher.request("/channel/dispatch", key, acts, dispatchResZ),
    );
    this.usesStore = usesStore;
    this.usesChanges = usesChanges;
    this.refetchUses = refetchUses;
    this.paths = paths;
  }

  /**
   * Creates a single channel with the given properties.
   * @param name - A human-readable name for the channel.
   * @param rate - The rate of the channel. This only applies to fixed rate channels.
   * @param dataType - The data type for the samples stored in the channel.
   * @param index - The key of the index channel that this channel should be associated
   * with. An 'index' channel is a channel that stores timestamps for other channels.
   * Refer to the Synnax documentation (https://docs.synnaxlabs.com/reference/channels)
   * for more information. The index channel must have already been created. This field
   * does not need to be specified if the channel is an index channel, or the channel is
   * a fixed rate channel. If this value is specified, the 'rate' parameter will be
   * ignored.
   * @param isIndex - Set to true if the channel is an index channel, and false
   * otherwise. Index channels must have a data type of `DataType.TIMESTAMP`.
   * @returns the created channel. {@link Channel}
   * @throws {ValidationError} if any of the parameters for creating the channel are
   * invalid.
   *
   * @example
   * ```typescript
   * const indexChannel = await client.channels.create({
   *    name: "time",
   *    dataType: DataType.TIMESTAMP,
   *    isIndex: true,
   * })
   *
   *
   * const dataChannel = await client.channels.create({
   *    name: "temperature",
   *    dataType: DataType.FLOAT,
   *    index: indexChannel.key,
   * });
   * ```
   */
  async create(channel: New, options?: CreateOptions): Promise<Channel>;

  /**
   * Creates multiple channels with the given properties. The order of the channels
   * returned is guaranteed to match the order of the channels passed in.
   * @param channels - An array of channel properties to create. For each channel, the
   * following properties should be considered:
   * @param name - A human-readable name for the channel.
   * @param rate - The rate of the channel. This only applies to fixed rate channels. If
   * the 'index' parameter is specified or 'isIndex' is set to true, this parameter will
   * be ignored.
   * @param dataType - The data type for the samples stored in the channel.
   * @param index - The key of the index channel that this channel should be associated
   * with. An 'index' channel is a channel that stores timestamps for other channels.
   * Refer to the Synnax documentation (https://docs.synnaxlabs.com) for more
   * information. The index channel must have already been created. This field does not
   * need to be specified if the channel is an index channel, or the channel is a fixed
   * rate channel. If this value is specified, the 'rate' parameter will be ignored.
   * @param isIndex - Set to true if the channel is an index channel, and false
   * otherwise. Index channels must have a data type of `DataType.TIMESTAMP`.
   */
  async create(channels: New[], options?: CreateOptions): Promise<Channel[]>;

  async create(
    channels: New | New[],
    options: CreateOptions = {},
  ): Promise<Channel | Channel[]> {
    const { retrieveIfNameExists = false } = options;
    const single = !Array.isArray(channels);
    const created = this.sugar(
      await this.writer.create(array.toArray(channels), retrieveIfNameExists),
    );
    this.store.set(created.map((ch) => this.sugar(stripComposed(ch.payload))));
    return single ? created[0] : created;
  }

  /**
   * Retrieves a channel from the database using the given key, name, or query.
   * @param params - The key, the path, or a query that selects one channel. The Core
   * reads a string: one with no '.' is the channel of that name at the top level, and
   * one that holds only digits is a key.
   * @returns The retrieved channel.
   * @throws {NotFoundError} if the channel does not exist in the cluster. For a path,
   * the error names the paths of the channels of its name that the caller can see.
   * @throws {AccessDeniedError} if params is a path to a channel that the caller cannot
   * retrieve.
   *
   * @example
   *
   * ```typescript
   * const channel = await client.channels.retrieve("temperature");
   * const channel = await client.channels.retrieve(1);
   * ```
   */
  override async retrieve(
    params: Key | Name | RetrieveSingleParams | OneParams,
  ): Promise<Channel>;

  /**
   * Retrieves multiple channels from the database using the provided keys, the
   * provided paths, or a request that selects them.
   * @param params - The keys or the paths of the channels to retrieve, or a request.
   * Each string is read as {@link lookUp} reads it, from the cache first, and a path
   * matches exactly, never as a pattern. A key or a path that no channel holds returns
   * no channel. To match a pattern, pass `{ where: { name: { regex } } }`. An empty
   * array retrieves no channels. To retrieve every channel, pass `{}`.
   * @returns For a list of strings, each channel once, at the first string that finds
   * it.
   */
  override async retrieve(
    params: PrimitiveParams | Payload[] | query.RequestInput<typeof retrieveParamsZ>,
  ): Promise<Channel[]>;

  override async retrieve(
    params:
      | PrimitiveParams
      | Payload[]
      | RetrieveSingleParams
      | OneParams
      | query.RequestInput<typeof retrieveParamsZ>,
  ): Promise<Channel | Channel[]> {
    if (typeof params === "object" && !Array.isArray(params)) {
      // The branches narrow params onto different base overloads.
      if (isOneParams(params)) return await super.retrieve(params);
      return await super.retrieve(params);
    }
    if (typeof params === "number") return await super.retrieve({ key: params });
    if (typeof params === "string") return (await this.lookUp([params]))[0];
    const refs = lookups(params);
    if (refs.some((l) => typeof l === "string")) {
      const cached = this.lookUpCached(refs, false);
      if (cached != null) return unique.by(cached, ({ key }) => key);
      const payloads = await this.fetchWithPaths({ where: listWhere(refs) });
      return inLookupOrder(refs, payloads).map((p) => this.sugar(stripComposed(p)));
    }
    const keys = (refs as Key[]).filter((k) => k !== 0);
    if (keys.length === 0) return [];
    return await super.retrieve({ where: { key: { in: keys } } });
  }

  /**
   * Looks up the channel of each lookup, in order, a repeat included. Keys alone are
   * read as {@link retrieve} reads them, from the cache first. Otherwise, while the
   * change stream is live and a reconcile succeeded after the stream last went live or
   * missed changes, the cache answers when each lookup finds exactly one cached
   * channel: a string that holds only digits is a key, and any other string is a path,
   * compared in NFC. If not, the Core reads each string: one with no '.' is the channel
   * of that name at the top level.
   * @param lookups - The keys and the paths of the channels.
   * @param options.includePath - Asks for the path of each channel.
   * @returns One channel for each lookup, at its index.
   * @throws {NotFoundError} if a lookup finds no channel. For a path, the error names
   * the paths of the channels of its name that the caller can see.
   * @throws {AccessDeniedError} if lookups holds a path, and a lookup finds a channel
   * that the caller cannot retrieve.
   */
  async lookUp(
    lookups: Lookup[],
    { includePath = false }: { includePath?: boolean } = {},
  ): Promise<Channel[]> {
    if (lookups.length === 0) return [];
    const keys = lookups.filter((l): l is Key => typeof l === "number");
    if (keys.length === lookups.length) {
      const retrieved = await this.retrieve(
        includePath ? { where: { key: { in: keys } }, includePath } : keys,
      );
      const byKey = new Map(retrieved.map((ch) => [ch.key, ch]));
      const found: Channel[] = [];
      const missing: Key[] = [];
      for (const k of keys) {
        const ch = byKey.get(k);
        if (ch == null) missing.push(k);
        else found.push(ch);
      }
      if (missing.length > 0)
        throw new NotFoundError(
          `channels not found matching ${JSON.stringify(missing)}`,
        );
      return found;
    }
    const cached = this.lookUpCached(lookups, includePath);
    if (cached != null) return cached;
    const payloads = await this.fetchWithPaths({
      where: lookupWhere(lookups),
      strict: true,
    });
    return payloads.map(({ path, ...p }) =>
      this.sugar({ ...stripComposed(p), path: includePath ? path : undefined }),
    );
  }

  /**
   * @returns the cached channel of each lookup, or null when the cache is not current,
   * when a lookup finds no cached channel or more than one, or when includePath asks
   * for the path of a key whose path the client does not know.
   */
  private lookUpCached(lookups: Lookup[], includePath: boolean): Channel[] | null {
    // A change made while the stream is down, or that the Core drops, reaches the cache
    // only through the reconcile that follows, so a path can name another channel.
    if (!this.cfg.cache.current) return null;
    const found: Channel[] = [];
    for (const l of lookups) {
      const lookup = typeof l === "number" ? l : lookupOf(l);
      const byKey = typeof lookup === "number";
      const ch = byKey ? this.store.get(lookup) : this.paths.at(lookup);
      if (ch == null || (includePath && byKey && !this.paths.known(ch))) return null;
      found.push(
        includePath ? this.sugar({ ...ch.payload, path: this.paths.get(ch) }) : ch,
      );
    }
    return found;
  }

  /**
   * Fetches the channels of req with their paths, and stores the channels. The client
   * reads the folders on each path in the background, so the next lookup of each
   * channel is a cache hit.
   */
  private async fetchWithPaths(req: RetrieveRequest): Promise<Payload[]> {
    const payloads = await this.store.track(async (since) => {
      const { records: found, seq } = await this.execRetrieve({
        ...req,
        includePath: true,
      });
      this.store.ingest(
        found.map((p) => this.sugar(stripComposed(p))),
        { since, seq },
      );
      return found;
    });
    this.paths.fillInBackground(payloads);
    return payloads;
  }

  /**
   * Deletes channels from the database using the given keys or paths. The Core reads
   * each path, and looks up and deletes the channels in one transaction.
   */
  async delete(params: Params, opts: query.WriteOptions = {}): Promise<void> {
    const refs = lookups(params);
    const keys = refs.filter((l): l is Key => typeof l === "number");
    const names = refs.filter((l): l is Name => typeof l === "string");
    if (names.length > 0) {
      this.store.delete(await this.writer.delete({ keys, names }));
      return;
    }
    const drop = () => [this.store.delete(keys)];
    const deleted = await query.optimistic({
      rollbacks: drop(),
      onOptimistic: opts.onOptimistic,
      commit: async () => await this.writer.delete({ keys }),
    });
    this.store.delete(deleted);
  }

  /**
   * Retrieves how many channels count against the license channel limit (not built-in,
   * not virtual).
   * @throws {AccessDeniedError} if the caller cannot retrieve every channel.
   */
  async countLimited(): Promise<number> {
    const { count } = await this.cfg.unary.send(
      "/channel/count-limited",
      {},
      z.object({}),
      countLimitedResponseZ,
    );
    return count;
  }

  /** Renames the channels in one transaction, giving each key the name at its index. */
  async rename(key: Key, name: string, opts?: query.WriteOptions): Promise<void>;
  async rename(keys: Key[], names: string[], opts?: query.WriteOptions): Promise<void>;
  async rename(
    keys: Key | Key[],
    names: string | string[],
    opts: query.WriteOptions = {},
  ): Promise<void> {
    const namesArr = array.toArray(names);
    const requests = array
      .toArray(keys)
      .map((key, i) =>
        this.dispatcher.request(
          "/channel/dispatch",
          key,
          [rename({ name: namesArr[i] })],
          dispatchResZ,
        ),
      );
    // A batch prefixes its errors with the request index, so one channel skips it.
    if (requests.length !== 1) {
      await this.cfg.batch.send(requests, opts);
      return;
    }
    const [{ endpoint, payload, apply, applyResponse }] = requests;
    const res = await query.optimistic({
      rollbacks: [apply()],
      onOptimistic: opts.onOptimistic,
      commit: async () =>
        await this.cfg.unary.send(endpoint, payload, dispatchReqZ, dispatchResZ),
    });
    applyResponse(res);
  }

  /**
   * Applies the actions to the cached channel until the Core echoes them, and sends
   * them to the Core to apply in one transaction. The cached channel also takes the
   * fields that the Core sets itself, such as the data type of a calculated channel. A
   * refused send drops the actions from the cached channel.
   * @throws {Error} if the cached channel cannot hold an action, before any send.
   * @throws {ValidationError} if the channel cannot hold an action.
   * @throws {NotFoundError} if the channel does not exist.
   */
  async dispatch(key: Key, actions: Action | Action[]): Promise<void> {
    await this.dispatcher.send(key, array.toArray(actions));
  }

  sugar(payload: Payload): Channel;
  sugar(payloads: Payload[]): Channel[];
  sugar(payloads: Payload | Payload[]): Channel | Channel[] {
    const { framer: frameClient } = this.cfg;
    if (Array.isArray(payloads))
      return payloads.map((p) => new Channel({ ...p, frameClient }));
    return new Channel({ ...payloads, frameClient });
  }

  /** Rebuilds a cached channel with its cached status or uses attached. */
  private compose(
    payload: Payload,
    { status, uses }: { status: boolean; uses: boolean },
  ): Channel {
    const next: Payload = { ...payload, status: undefined, uses: undefined };
    if (status && isCalculated(payload)) {
      const parsed = statusZ.safeParse(
        this.cfg.statuses.ownedBy(resourceID(payload.key)),
      );
      if (parsed.success) next.status = parsed.data;
    }
    if (uses) next.uses = this.usesStore.get(payload.key)?.uses;
    return this.sugar(next);
  }

  /** Rebuilds a cached channel with the fields that the request asks for. */
  private composeRequest(
    ch: Channel,
    {
      includeStatus,
      includeUses,
      includePath,
    }: Pick<RetrieveRequest, "includeStatus" | "includeUses" | "includePath">,
  ): Channel {
    const composed =
      includeStatus === true || includeUses === true
        ? this.compose(ch.payload, {
            status: includeStatus === true,
            uses: includeUses === true,
          })
        : ch;
    if (includePath !== true) return composed;
    return this.sugar({ ...composed.payload, path: this.paths.get(ch) });
  }

  /**
   * Fetches channel payloads. Missing channels are omitted, not thrown. Saves the
   * statuses the Core returns.
   */
  private async execRetrieve(request: RetrieveRequest): Promise<query.Answer<Payload>> {
    const { store } = this.cfg.statuses;
    // A status that streams in during the fetch is newer than the fetched one.
    return await store.track(async (since) => {
      const res = await this.cfg.unary.send(
        "/channel/retrieve",
        request,
        retrieveRequestZ,
        retrieveResZ,
      );
      res.channels.forEach(({ status }) => {
        if (status != null) store.ingest(status, { since });
      });
      return { records: res.channels, seq: res.seq };
    });
  }

  private async fetchSingle({
    key,
    includePath,
  }: RetrieveSingleParams): Promise<Channel> {
    let ch = this.store.get(key);
    if (ch == null) {
      // Through the table, so concurrent misses coalesce into one request. A plot
      // panel resolves one channel per telemetry source, all in the same tick.
      const fetched = await this.store.retrieve([key]);
      util.checkForMultipleOrNoResults(
        "channel",
        { where: { key: { eq: key } } },
        fetched,
        true,
      );
      [ch] = fetched;
    }
    // A cached calculated channel without a cached status is ambiguous: the
    // status may not exist, or may simply never have been fetched.
    if (ch.isCalculated && this.cfg.statuses.ownedBy(resourceID(key)) == null)
      await this.cfg.statuses.retrieveOwned([resourceID(key)]);
    if (includePath === true && !this.paths.known(ch))
      await this.pathReads.enqueue(key);
    return ch;
  }

  private async fetchRequest(req: RetrieveRequest): Promise<query.Answer<Channel>> {
    if (req.includeUses === true) return await this.fetchUses(req);
    const { records: payloads, seq } = await this.execRetrieve(req);
    if (req.includePath === true) await this.paths.fill(payloads);
    return { records: payloads.map((p) => this.sugar(stripComposed(p))), seq };
  }

  /** Fetches the channels of req with their uses, which it saves to the uses table. */
  private async fetchUses(req: RetrieveRequest): Promise<query.Answer<Channel>> {
    const changes = this.usesChanges.count;
    const { records: payloads, seq } = await this.execRetrieve(req);
    this.usesStore.set(payloads.map(toUses));
    // A refetch that a change started can miss these keys or land first.
    if (this.usesChanges.count !== changes) this.refetchUses();
    if (req.includePath === true) await this.paths.fill(payloads);
    return { records: payloads.map((p) => this.sugar(stripComposed(p))), seq };
  }
}

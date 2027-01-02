// Copyright 2027 Synnax Labs, Inc.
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
  type MultiSeries,
  scheduler,
  TimeSpan,
  type TypedArray,
  unique,
  zod,
} from "@synnaxlabs/x";
import * as z from "zod";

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
  type Lookup,
  lookups,
  type New,
  type Params,
  type Path,
  type PrimitiveParams,
  type ProjectOptions,
} from "@/channel/payload";
import { createOf, reduceAll } from "@/channel/reduce";
import {
  countLimitedResponseZ,
  countWithinRequestZ,
  countWithinResponseZ,
  type Key,
  keyZ,
  type Payload,
  payloadZ,
  resourceID,
  type RetrieveRequest,
  retrieveRequestZ,
  retrieveResponseZ,
  TYPE_RESOURCE_ID,
  type UnitKey,
  type Use,
  type Where,
} from "@/channel/types.gen";
import { UNLABELED_UNIT } from "@/channel/unit";
import { checksUses, createLines } from "@/channel/where";
import {
  compareCursors,
  cursor,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
} from "@/channel/where.gen";
import type { Writer } from "@/channel/writer";
import { InternalError, NotFoundError, ValidationError } from "@/errors";
import type { framer } from "@/framer";
import { group } from "@/group";
import type { node } from "@/node";
import type { project } from "@/project";
import { query, selection } from "@/query";
import type { resource } from "@/resource";
import { util } from "@/util";

export const SET_CHANNEL_NAME = "sy_channel_set";
export const ACTION_CHANNEL_NAME = "sy_channel_action_set";
export const DELETE_CHANNEL_NAME = "sy_channel_delete";

interface CreateOptions {
  retrieveIfExists?: boolean;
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
  private readonly channelClient: Client | null;
  /**
   * A unique key identifying the channel in the Synnax database. This key is
   * automatically assigned by Synnax.
   */
  readonly key: Key;
  /**
   * Names the channel in paths, Arc programs, files, and scripts. It is unique in its
   * folder.
   */
  readonly handle: string;
  /**
   * Free text for people, which can repeat. No lookup reads it. It is empty when nobody
   * set one: show the handle then.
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
  /** This is set to true if the channel is built-in, and false otherwise. */
  readonly builtin: boolean;
  /**
   * Whether the channel is virtual. Virtual channels do not store any data in the
   * database, but can still be used for streaming purposes.
   */
  readonly virtual: boolean;
  /**
   * Whether a calculation writes the channel, even one the caller cannot retrieve.
   */
  readonly calculated: boolean;
  /**
   * The key of the calculation that writes the channel, if the caller can retrieve it.
   * A private field named calculation would keep a channel from passing as a New or a
   * Payload.
   */
  private readonly calculationKey?: string;
  readonly concurrency: control.Concurrency;
  /** The group the channel sits in, if any. */
  readonly group?: group.Key;
  /**
   * The records that read or write the channel and that the caller can retrieve, set
   * only when a retrieve asks for them.
   */
  readonly uses?: Use[];
  /**
   * The handles of the channel's folders from the top, then its handle, joined by '.'.
   * Set only by a retrieve with `includePath`, and absent when a folder on it is hidden
   * or not cached. The payload does not carry it.
   */
  readonly path?: string;
  /** Free text that says what the channel holds. */
  readonly description: string;
  /** The project that holds the channel, if any. A global channel has none. */
  readonly project?: project.Key;
  /** The unit of new samples and of reads, such as psi. Empty when it has none. */
  readonly unit: string;
  /**
   * The text of each unit that the channel has had. {@link UNLABELED_UNIT} is for the
   * samples from before it had one.
   */
  readonly units?: Record<UnitKey, string>;
  /** The entry of {@link units} that new samples are in. */
  readonly unitKey: UnitKey;

  constructor({
    dataType,
    handle = "",
    name = "",
    leaseholder = 0,
    key = 0,
    builtin = false,
    virtual = false,
    frameClient,
    channelClient,
    calculated = false,
    calculation,
    concurrency = control.Concurrency.exclusive,
    group: groupKey,
    uses,
    path,
    description = "",
    project: projectKey,
    unit = "",
    units,
    unitKey = UNLABELED_UNIT,
  }: Omit<z.input<typeof payloadZ>, "uses"> & {
    frameClient?: framer.Client;
    channelClient?: Client;
    uses?: Use[];
  }) {
    this.key = zod.parse(keyZ, key, { label: "channel key" });
    this.handle = handle;
    this.name = name;
    this.dataType = new DataType(dataType);
    this.leaseholder = leaseholder;
    this.builtin = builtin;
    this.virtual = virtual;
    this.calculated = calculated;
    this.calculationKey = calculation;
    this.concurrency = concurrency;
    this.group = groupKey;
    this.uses = uses;
    this.path = path;
    this.description = description;
    this.project = projectKey;
    this.unit = unit;
    this.units = units ?? undefined;
    this.unitKey = unitKey;
    this.frameClient = frameClient ?? null;
    this.channelClient = channelClient ?? null;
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
        handle: this.handle,
        name: this.name,
        dataType: this.dataType.valueOf(),
        leaseholder: this.leaseholder,
        builtin: this.builtin,
        virtual: this.virtual,
        calculated: this.calculated,
        calculation: this.calculationKey,
        concurrency: this.concurrency,
        group: this.group,
        uses: this.uses,
        description: this.description,
        project: this.project,
        unit: this.unit,
        units: this.units,
        unitKey: this.unitKey,
      },
      { label: "channel payload" },
    );
  }

  /** @returns the resource ID of the channel */
  get resourceID(): resource.ID {
    return resourceID(this.key);
  }

  /**
   * Reads telemetry from the channel between the two timestamps.
   * @returns the series of the channel in the time range.
   */
  async read(tr: CrudeTimeRange): Promise<MultiSeries> {
    return await this.framer.read(tr, this.key);
  }

  /**
   * Writes telemetry to the channel starting at the given timestamp. A Uint8Array for a
   * bytes channel is one sample.
   * @param start - The starting timestamp of the first sample in data.
   * @param opts - see {@link framer.WriteChannelOptions}.
   */
  async write(
    start: CrudeTimeStamp,
    data: TypedArray,
    opts?: framer.WriteChannelOptions,
  ): Promise<void> {
    return await this.framer.write(start, this.key, data, opts);
  }

  /**
   * Changes the name of the channel. The handle follows the name, as in
   * {@link Client.rename}. This object keeps its old name and handle: retrieve the
   * channel again to read the new ones.
   * @throws {ValidationError} if the channel has not been created.
   */
  async rename(name: string): Promise<void> {
    if (this.channelClient == null)
      throw new ValidationError("cannot rename a channel that has not been created");
    await this.channelClient.rename(this.key, name);
  }
}

/** Options for {@link Client.retrieve}. */
export interface RetrieveOptions extends ProjectOptions, query.FetchOptions {}

/** Options for {@link Client.lookUp}. */
export interface LookUpOptions extends ProjectOptions {
  /** Asks for the path of each channel. */
  includePath?: boolean;
  /** Reads the channels from the Core and not from the cache. */
  refresh?: boolean;
}

/** Options for {@link Client.delete}. */
export interface DeleteOptions extends ProjectOptions, query.WriteOptions {}

/** Selects the channels to retrieve. */
export type RetrieveMultipleParams = RetrieveRequest;

const retrieveParamsZ = util.requestInputZ(retrieveRequestZ, retrieveInputZ);

const retrieveResZ = retrieveResponseZ.extend({
  channels: payloadZ.array().default(() => []),
});

// Oracle cannot infer which fields a typed filter reads.
const LIST_ACTION_FIELDS = [...LIST_FIELDS, "calculated"];

/** The window in which the path and use reads of single queries share one request. */
const READ_WINDOW = TimeSpan.milliseconds(10);

/** @returns true if the records that use the channels decide which ones match. */
const dependsOnUses = ({
  where,
  searchTerm = "",
  byPoint,
}: Pick<RetrieveRequest, "where" | "searchTerm" | "byPoint">): boolean =>
  checksUses(where) || (byPoint === true && searchTerm !== "");

/** Names one channel, and asks for its path and its uses. */
export type RetrieveSingleParams = {
  key: Key;
  includePath?: boolean;
  includeUses?: boolean;
};

type OneParams = query.OneInput<typeof retrieveParamsZ>;

const isOneParams = (params: object): params is RetrieveSingleParams | OneParams =>
  query.addressesOne(params);

/** Uses and paths are composed on read. */
const stripComposed = ({ uses: _uses, path: _path, ...rest }: Payload): Payload => rest;

const singleParamsZ = z.union([
  z.strictObject({
    key: z.uint32(),
    includePath: z.boolean().optional(),
    includeUses: z.boolean().optional(),
  }),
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
  const paths = lookups.filter((l): l is Path => typeof l === "string");
  if (keys.length === 0) return { path: { in: paths } };
  return { or: [{ key: { in: keys } }, { path: { in: paths } }] };
};

/**
 * @returns the payload that each of lookups finds, each payload once, at the first
 * lookup that finds it. A string finds a path in any case. It prefers a payload that no
 * key of lookups names, since a key can name a channel of another project at that path.
 */
const inLookupOrder = (lookups: Lookup[], payloads: Payload[]): Payload[] => {
  const byKey = new Map(payloads.map((p) => [p.key, p]));
  const byPath = new Map<string | undefined, Payload>();
  const named = new Set(lookups);
  payloads.forEach((p) => {
    const path = p.path?.toLowerCase();
    if (!byPath.has(path) || !named.has(p.key)) byPath.set(path, p);
  });
  const found = lookups.flatMap((l) => {
    const p = typeof l === "number" ? byKey.get(l) : byPath.get(l.toLowerCase());
    return p == null ? [] : [p];
  });
  return unique.by(found, ({ key }) => key);
};

/** @returns the first string of lookups whose path more than one of payloads has. */
const sharedPath = (lookups: Lookup[], payloads: Payload[]): Path | undefined => {
  const seen = new Set<string>();
  const shared = new Set<string>();
  payloads.forEach(({ path }) => {
    if (path == null) return;
    const folded = path.toLowerCase();
    if (seen.has(folded)) shared.add(folded);
    seen.add(folded);
  });
  return lookups.find(
    (l): l is Path => typeof l === "string" && shared.has(l.toLowerCase()),
  );
};

/** The dependencies of the channel {@link Client}. */
export interface ClientConfig {
  framer: framer.Client;
  unary: UnaryClient;
  writer: Writer;
  cache: query.Cache;
  batch: batch.Client;
  /** The groups, whose folders the path of each channel passes. */
  groups: group.Client;
  /** The projects, which a caller names to read a path in one. */
  projects: project.Client;
  /** Returns the node that the client is connected to, or undefined until it knows. */
  node: () => node.Key | undefined;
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
  /** Moves records into a group, or out of their group when the group is null. */
  readonly setGroup: group.SetGroup<Key>;
  private readonly uses: query.Uses<Key, Channel, RetrieveRequest>;
  private readonly paths: Paths;
  /** Counts the channels of each group that one tick asks for in one request. */
  private readonly counts = new scheduler.Batcher<group.Key, number>({
    interval: TimeSpan.ZERO,
    exec: async (entries) => {
      const { counts } = await this.cfg.unary.send(
        "/channel/count-within",
        { within: entries.map(({ req }) => req) },
        countWithinRequestZ,
        countWithinResponseZ,
      );
      entries.forEach(({ resolve }, i) => resolve(counts[i]));
    },
  });
  /** Reads the paths of the single queries of one window in one request. */
  private readonly pathReads = new scheduler.Batcher<Key>({
    interval: READ_WINDOW,
    exec: async (entries) => {
      const keys = [...new Set(entries.map(({ req }) => req))];
      const req = { where: { key: { in: keys } }, includePath: true };
      await this.paths.fill((await this.execRetrieve(req)).records);
      entries.forEach(({ resolve }) => resolve());
    },
  });
  /** Reads the uses of the single queries of one window in one request. */
  private readonly usesReads = new scheduler.Batcher<Key>({
    interval: READ_WINDOW,
    exec: async (entries) => {
      const keys = [...new Set(entries.map(({ req }) => req))];
      await this.uses.fetch({ where: { key: { in: keys } }, includeUses: true });
      entries.forEach(({ resolve }) => resolve());
    },
  });

  constructor(cfg: ClientConfig) {
    const { writer, cache } = cfg;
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
        action.type === "create" ||
        action.type === "rename" ||
        actions.changesField(action, LIST_ACTION_FIELDS),
      ...actions.cacheHooks(cache),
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
        const created = createOf(action, cfg.node());
        return created == null ? undefined : sugar(created);
      },
    });
    cache.listen(dispatcher.listener(ACTION_CHANNEL_NAME, scopedActionZ));
    // The channel table never holds uses. A retrieve that asks for them reads these.
    const config: query.UsesConfig<Key, Channel, RetrieveRequest> &
      selection.Predicate<RetrieveRequest> = {
      [selection.membership]: (q, changed) => {
        if ("key" in q || !dependsOnUses(q)) return false;
        const key = q.where?.key?.eq;
        return changed == null || key == null || changed.has(String(key));
      },
      name: "channel",
      cache,
      table: store,
      key: z.uint32(),
      retrieve: async (req): Promise<selection.Reply<Channel>> => {
        const { records: payloads, seq } = await this.execRetrieve(req);
        if (req.includePath === true) await this.paths.fill(payloads);
        const records = payloads.map(sugar);
        if (!dependsOnUses(req)) return { records, seq };
        // Keep membership and visible uses from the same reply.
        const byKey = new Map(payloads.map((p) => [p.key, p.uses]));
        return {
          records,
          seq,
          [selection.project]: (ch: Channel) =>
            sugar({ ...ch.payload, uses: byKey.get(ch.key) }),
        };
      },
      request: (key) => ({ where: { key }, includeUses: true }),
      type: TYPE_RESOURCE_ID.type,
      strip: (ch) => sugar(stripComposed(ch.payload)),
    };
    const uses = new query.Uses(config);
    // Each connection asks the Core for the built-in channels, and the Core checks the
    // built-in line until the first answer lands. A reconnect keeps the last keys until
    // the next answer, since a list that checks the line itself needs them.
    let builtins: Set<Key> | null = null;
    cache.onEpoch(() => {
      this.execRetrieve({ where: { builtin: { eq: true } } })
        .then(({ records: channels }) => {
          builtins = new Set(channels.map(({ key }) => key));
        })
        .catch((exc: unknown) => {
          // The next connection fetches the built-in keys again.
          if (query.isOffline(exc)) return;
          cache.onError(
            new InternalError("recordLoad", {
              cause: new Error("failed to fetch built-in channels", { cause: exc }),
              records: store.name,
            }),
          );
        });
    });
    const lines = createLines(() => builtins);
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
      table: store,
      fetch: async (query) => [(await this.fetchSingle(query)).key],
      compose: ([ch], query) => this.composeRequest(ch, query),
      keyOf: (query) => query.key,
      covers: (ch, query) =>
        (query.includePath !== true || paths.known(ch)) &&
        (query.includeUses !== true || uses.usesOf(ch.key) != null),
      triggers: [uses.trigger, ...paths.triggers],
      single: true,
    });
    super(cache, {
      name: "channel",
      table: store,
      request: {
        list: { cursor, compare: compareCursors },
        schema: retrieveParamsZ,
        fetch: async (query) => await this.fetchRequest(query),
        // A matching channel whose uses the client does not hold fetches the query
        // again, as does a channel that a built-in line checks before the built-in keys
        // arrive.
        matches: (ch, query) =>
          serverComputed(lines, query.where)
            ? null
            : uses.match(ch, query, matches(lines, ch, query.where)),
        serverComputed: (query) => serverComputed(lasting, query.where),
        triggers: [uses.trigger, ...paths.triggers],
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
    this.setGroup = group.createSetGroup(cfg.unary, this.setGroupRequest);
    this.uses = uses;
    this.paths = paths;
  }

  /**
   * Creates a single channel with the given properties.
   * @param channel - The properties of the channel. `handle` names the channel in
   * paths, Arc programs, and scripts. With only a `name`, the Core makes the handle
   * from it: "PT 01" gives `pt_01`. `dataType` is the data type of its samples. The
   * Core keeps the time of each sample: a write gives it as `time`. See
   * https://docs.synnaxlabs.com/reference/channels. `project` is the key of the project
   * to put the channel in, at its top. A channel in a group is in the project of the
   * group. With neither, the channel is global.
   * @param options - Set `retrieveIfExists` to true to return the channel of the same
   * handle at the same place, when one exists, in place of an error.
   * @returns the created channel. {@link Channel}
   * @throws {ValidationError} if any of the parameters for creating the channel are
   * invalid.
   * @throws {zod.ParseError} if channel holds a field that {@link New} does not have.
   *
   * @example
   * ```typescript
   * const channel = await client.channels.create({
   *    handle: "temperature",
   *    name: "Tank temperature",
   *    dataType: DataType.FLOAT32,
   * });
   * ```
   */
  async create(channel: New, options?: CreateOptions): Promise<Channel>;

  /**
   * Creates multiple channels with the given properties. The order of the channels
   * returned is guaranteed to match the order of the channels passed in.
   * @param channels - The properties of each channel, as for a single channel.
   * @param options - Set `retrieveIfExists` to true to return each channel of the same
   * handle at the same place, when one exists, in place of an error.
   */
  async create(channels: New[], options?: CreateOptions): Promise<Channel[]>;

  async create(
    channels: New | New[],
    options: CreateOptions = {},
  ): Promise<Channel | Channel[]> {
    const { retrieveIfExists = false } = options;
    const single = !Array.isArray(channels);
    const created = this.sugar(
      await this.writer.create(array.toArray(channels), retrieveIfExists),
    );
    this.store.set(created.map((ch) => this.sugar(stripComposed(ch.payload))));
    return single ? created[0] : created;
  }

  /**
   * Retrieves a channel from the database using the given key, path, or query.
   * @param params - The key, the path, or a query that selects one channel. The Core
   * reads a string as a path: one with no '.' is the channel with that handle at the
   * top level. Pass a key as a number.
   * @param options - Set `project` to read the path in one project. A query takes the
   * key of a project as its own `project`.
   * @returns The retrieved channel.
   * @throws {NotFoundError} if the channel does not exist in the cluster, or if the
   * project does not exist. For a path, the error names the paths of the channels with
   * its handle that the caller can see.
   * @throws {MultipleFoundError} if params is a path at which several projects hold a
   * channel, and no project is given.
   * @throws {AccessDeniedError} if params is a path to a channel that the caller cannot
   * retrieve.
   * @throws {ValidationError} if options set a project beside a query with no key.
   *
   * @example
   *
   * ```typescript
   * const channel = await client.channels.retrieve("temperature");
   * const channel = await client.channels.retrieve(1);
   * const channel = await client.channels.retrieve("pressure.pt_01", {
   *   project: "Stand 3",
   * });
   * ```
   */
  override async retrieve(
    params: Key | Path | RetrieveSingleParams | OneParams,
    options?: RetrieveOptions,
  ): Promise<Channel>;

  /**
   * Retrieves multiple channels from the database using the provided keys, the
   * provided paths, or a request that selects them.
   * @param params - The keys or the paths of the channels to retrieve, or a request.
   * Each string is read as {@link lookUp} reads it, from the cache first, and a path
   * matches exactly, never as a pattern. A key or a path that no channel holds returns
   * no channel. To match a pattern, pass `{ where: { handle: { regex } } }`. An empty
   * array retrieves no channels. To retrieve every channel, pass `{}`.
   * @param options - Set `project` to read each path in one project. A request takes
   * the key of a project as its own `project`.
   * @returns For a list of strings, each channel once, at the first string that finds
   * it. A request that selects by path returns the channels of every project at it.
   * @throws {MultipleFoundError} if a list holds a path at which several projects hold
   * a channel, and no project is given.
   * @throws {ValidationError} if options set a project beside a request with no key.
   */
  override async retrieve(
    params: PrimitiveParams | Payload[] | query.RequestInput<typeof retrieveParamsZ>,
    options?: RetrieveOptions,
  ): Promise<Channel[]>;

  override async retrieve(
    params:
      | PrimitiveParams
      | Payload[]
      | RetrieveSingleParams
      | OneParams
      | query.RequestInput<typeof retrieveParamsZ>,
    { project, ...options }: RetrieveOptions = {},
  ): Promise<Channel | Channel[]> {
    if (typeof params === "object" && !Array.isArray(params)) {
      // A key needs no project.
      if (project != null && !("key" in params))
        throw new ValidationError(
          "a query takes the key of a project as its own field, not as an option",
        );
      // The branches narrow params onto different base overloads.
      if (isOneParams(params)) return await super.retrieve(params, options);
      return await super.retrieve(params, options);
    }
    if (typeof params === "number")
      return await super.retrieve({ key: params }, options);
    if (typeof params === "string") {
      const [found] = await this.lookUp([params], { project });
      options.signal?.throwIfAborted();
      return found;
    }
    const refs = lookups(params);
    if (refs.some((l) => typeof l === "string")) {
      const found = await this.listAtPaths(refs, project);
      options.signal?.throwIfAborted();
      return found;
    }
    const keys = (refs as Key[]).filter((k) => k !== 0);
    if (keys.length === 0) return [];
    return await super.retrieve({ where: { key: { in: keys } } }, options);
  }

  /** @returns the channels of a list of keys and paths, each once, in list order. */
  private async listAtPaths(
    refs: Lookup[],
    project?: project.Lookup,
  ): Promise<Channel[]> {
    const unit = await this.projectKey(project);
    const cached = this.lookUpCached(refs, false, unit);
    if (cached != null) return unique.by(cached, ({ key }) => key);
    const payloads = await this.fetchWithPaths({
      where: listWhere(refs),
      project: unit,
    });
    // In one project, a path finds at most one channel.
    const shared = unit == null ? sharedPath(refs, payloads) : undefined;
    // The Core writes the error, since it names the project of each channel.
    if (shared != null) await this.lookUp([shared]);
    return inLookupOrder(refs, payloads).map((p) => this.sugar(stripComposed(p)));
  }

  /**
   * Looks up the channel of each lookup, in order, a repeat included. Keys alone are
   * read as {@link retrieve} reads them, from the cache first. Otherwise, while the
   * change stream is live and a reconcile succeeded after the stream last went live or
   * missed changes, the cache answers when each lookup finds exactly one cached
   * channel, a string by its path. If not, the Core reads each string: one with no '.'
   * is the channel with that handle at the top level.
   * @param lookups - The keys and the paths of the channels.
   * @param options - see {@link LookUpOptions}.
   * @returns One channel for each lookup, at its index.
   * @throws {NotFoundError} if a lookup finds no channel, or if the project does not
   * exist. For a path, the error names the paths of the channels with its handle that
   * the caller can see.
   * @throws {MultipleFoundError} if several projects hold a channel at a path, and no
   * project is given.
   * @throws {AccessDeniedError} if lookups holds a path, and a lookup finds a channel
   * that the caller cannot retrieve.
   */
  async lookUp(
    lookups: Lookup[],
    { includePath = false, project, refresh = false }: LookUpOptions = {},
  ): Promise<Channel[]> {
    if (lookups.length === 0) return [];
    const keys = lookups.filter((l): l is Key => typeof l === "number");
    if (keys.length === lookups.length) {
      if (refresh) await this.store.retrieve(keys, { refresh });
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
    const unit = await this.projectKey(project);
    const cached = refresh ? null : this.lookUpCached(lookups, includePath, unit);
    if (cached != null) return cached;
    const payloads = await this.fetchWithPaths({
      where: lookupWhere(lookups),
      strict: true,
      project: unit,
    });
    return payloads.map(({ path, ...p }) =>
      this.sugar({ ...stripComposed(p), path: includePath ? path : undefined }),
    );
  }

  /**
   * @returns the cached channel of each lookup, or null when the cache is not current,
   * when a lookup finds no cached channel or more than one, when a path starts in a
   * project other than the given one, when the client does not hold the given project,
   * or when includePath asks for the path of a key whose path the client does not know.
   */
  private lookUpCached(
    lookups: Lookup[],
    includePath: boolean,
    project?: project.Key,
  ): Channel[] | null {
    // A change made while the stream is down, or that the Core drops, reaches the cache
    // only through the reconcile that follows, so a path can name another channel.
    if (!this.cfg.cache.current) return null;
    // The Core fails a lookup in a project that does not exist.
    if (project != null && !this.cfg.projects.isCached(project)) return null;
    const found: Channel[] = [];
    for (const lookup of lookups) {
      const byKey = typeof lookup === "number";
      const ch = byKey ? this.store.get(lookup) : this.paths.at(lookup, project);
      if (ch == null || (includePath && byKey && !this.paths.known(ch))) return null;
      found.push(
        includePath ? this.sugar({ ...ch.payload, path: this.paths.get(ch) }) : ch,
      );
    }
    return found;
  }

  private async projectKey(lookup?: project.Lookup): Promise<project.Key | undefined> {
    return lookup == null ? undefined : await this.cfg.projects.lookUpKey(lookup);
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
   * @throws {MultipleFoundError} if several projects hold a channel at a path, and no
   * project is given.
   */
  async delete(params: Params, opts: DeleteOptions = {}): Promise<void> {
    const refs = lookups(params);
    const keys = refs.filter((l): l is Key => typeof l === "number");
    const names = refs.filter((l): l is Path => typeof l === "string");
    if (names.length > 0) {
      const project = await this.projectKey(opts.project);
      this.store.delete(await this.writer.delete({ keys, names, project }));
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

  /**
   * Retrieves how many channels a group holds, with the channels of every group under
   * it. It counts only what the caller can retrieve, and a group that is missing or
   * that the caller cannot retrieve counts zero. Calls in the same tick share one
   * request.
   * @internal
   */
  async countWithin(within: group.Key): Promise<number> {
    return await this.counts.enqueue(within);
  }

  /**
   * Changes the names of the channels in one transaction, giving each key the name at
   * its index. A handle that the old name gives follows the new name, and Arc programs
   * and calculations that name it follow the handle. It stays when a person set it, or
   * when another channel has the new handle. A channel with no name takes the handle of
   * its first name, also when a person set the old one.
   */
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
   * actions that the Core adds to the dispatch. A refused send drops the actions from
   * the cached channel.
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
      return payloads.map(
        (p) => new Channel({ ...p, frameClient, channelClient: this }),
      );
    return new Channel({ ...payloads, frameClient, channelClient: this });
  }

  /** Rebuilds a cached channel with the fields that the request asks for. */
  private composeRequest(
    ch: Channel,
    request: Pick<
      RetrieveRequest,
      "includeUses" | "includePath" | "where" | "searchTerm" | "byPoint"
    >,
  ): Channel {
    const { includeUses, includePath } = request;
    const payload =
      includeUses === true && !dependsOnUses(request)
        ? { ...ch.payload, uses: this.uses.usesOf(ch.key) }
        : null;
    if (includePath !== true) return payload == null ? ch : this.sugar(payload);
    return this.sugar({ ...(payload ?? ch.payload), path: this.paths.get(ch) });
  }

  /**
   * Refetches the uses that tasks hold, whose points can change while their links to
   * channels stay.
   * @internal
   */
  refreshTaskUses(tasks: ReadonlySet<string>): void {
    this.uses.refresh((uses) =>
      uses.some(({ id }) => id.type === "task" && tasks.has(id.key)),
    );
  }

  /** Fetches channel payloads. Missing channels are omitted, not thrown. */
  private async execRetrieve(request: RetrieveRequest): Promise<query.Answer<Payload>> {
    const res = await this.cfg.unary.send(
      "/channel/retrieve",
      request,
      retrieveRequestZ,
      retrieveResZ,
    );
    return { records: res.channels, seq: res.seq };
  }

  private async fetchSingle({
    key,
    includePath,
    includeUses,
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
    if (includePath === true && !this.paths.known(ch))
      await this.pathReads.enqueue(key);
    if (includeUses === true && this.uses.usesOf(key) == null)
      await this.usesReads.enqueue(key);
    return ch;
  }

  private async fetchRequest(req: RetrieveRequest): Promise<selection.Reply<Channel>> {
    if (req.includeUses === true) return await this.uses.fetch(req);
    const { records: payloads, seq } = await this.execRetrieve(req);
    if (req.includePath === true) await this.paths.fill(payloads);
    return { records: payloads.map((p) => this.sugar(stripComposed(p))), seq };
  }
}

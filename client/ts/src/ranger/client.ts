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
  color as xcolor,
  type CrudeSeries,
  type CrudeTimeRange,
  type CrudeTimeStamp,
  deep,
  type destructor,
  type MultiSeries,
  TimeRange,
  TimeStamp,
} from "@synnaxlabs/x";
import * as z from "zod";

import { actions } from "@/actions";
import type { channel } from "@/channel";
import { color } from "@/color";
import { InternalError } from "@/errors";
import type { framer } from "@/framer";
import type { label } from "@/label";
import { query } from "@/query";
import { createOf, encode, parentOf, reduceAll } from "@/ranger/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  insert,
  remove,
  scopedActionZ,
  set,
} from "@/ranger/actions.gen";
import { metadata } from "@/ranger/metadata";
import type { Name } from "@/ranger/payload";
import {
  type AttachWarning,
  type Configuration,
  type Key,
  keyZ,
  type New,
  type Payload,
  resourceID,
  retrieveRequestZ,
  retrieveResponseZ,
} from "@/ranger/types.gen";
import { LINES } from "@/ranger/where";
import {
  compareCursors,
  cursor,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
  shortcutZ,
} from "@/ranger/where.gen";
import { Writer } from "@/ranger/writer";
import type { resource } from "@/resource";
import { util } from "@/util";

export const ACTION_CHANNEL_NAME = "sy_range_action_set";

// The setters send actions in the form the Core stores, as a send skips the encode of a
// dispatch. A string of nanoseconds keeps a timestamp exact, and the Core reads a fixed
// color as hex.
const nanoseconds = (time: TimeStamp): string => time.valueOf().toString();

const encodeColor = (ref: color.Ref): unknown =>
  ref.type === "fixed" ? { ...ref, value: xcolor.hex(ref.value) } : ref;
export const DELETE_CHANNEL_NAME = "sy_range_delete";

// A range key never holds the separator, but a pair key can.
const metadataDeleteZ = z.string().transform((val) => {
  const [range, ...key] = val.split("<--->");
  return { key: key.join("<--->"), range };
});

interface Stores {
  ranges: query.Table<Key, Range>;
  metadataPairs: query.Table<string, metadata.Pair>;
}

/** Creates the range and range metadata tables on the given cache. */
const createTables = (
  cache: query.Cache,
  fetch: (keys: Key[]) => Promise<query.Answer<Range>>,
): Stores => {
  const ranges = cache.createTable<Key, Range>({
    name: "ranges",
    equal: (a, b) => deep.equal(a.payload, b.payload),
    fetch,
    listen: [query.createDeleteListener(DELETE_CHANNEL_NAME, keyZ)],
  });

  const metadataPairs = cache.createTable<string, metadata.Pair>({
    name: "range metadata",
    revivable: true, // A pair that is deleted and set again keeps its key.
    listen: [
      query.createSetListener(metadata.SET_CHANNEL_NAME, metadata.pairZ, {
        key: (changed) => metadata.createPairKey(changed),
      }),
      query.createDeleteListener(metadata.DELETE_CHANNEL_NAME, metadataDeleteZ, {
        key: (changed) => metadata.createPairKey(changed),
      }),
    ],
  });
  return { ranges, metadataPairs };
};

interface RangeConstructionOptions {
  frameClient: framer.Client;
  metadata: metadata.Client;
  labelClient: label.Client;
  rangeClient: Client;
}

/**
 * A named window of time, with the labels and metadata attached to it. Its `read` and
 * `metadata` members scope those operations to its own time range.
 */
export class Range {
  key: string;
  name: string;
  readonly metadata: metadata.Client;
  readonly timeRange: TimeRange;
  readonly color?: color.Ref;
  /** The key of the range this range is nested in. */
  readonly parent?: Key;
  /** The keys of the labels attached to the range. */
  readonly labels: label.Key[];
  /**
   * Whether a range is nested in the range. It can stay true after the last nested
   * range leaves, until the range is retrieved again.
   */
  readonly hasChildren: boolean;
  /** The configuration that a person attached to the range. */
  readonly configuration?: Configuration;
  private readonly frameClient: framer.Client;
  private readonly labelClient: label.Client;
  private readonly rangeClient: Client;

  constructor(
    {
      name,
      timeRange = TimeRange.ZERO,
      key,
      color: color_,
      parent,
      labels,
      hasChildren,
      configuration,
    }: Payload,
    { frameClient, metadata, labelClient, rangeClient }: RangeConstructionOptions,
  ) {
    this.key = key;
    this.name = name;
    this.timeRange = timeRange;
    this.parent = parent;
    this.labels = labels;
    this.hasChildren = hasChildren;
    this.configuration = configuration;
    this.frameClient = frameClient;
    this.color = color_;
    this.metadata = metadata;
    this.labelClient = labelClient;
    this.rangeClient = rangeClient;
  }

  get resourceID(): resource.ID {
    return resourceID(this.key);
  }

  get payload(): Payload {
    const r: Payload = {
      key: this.key,
      name: this.name,
      timeRange: this.timeRange,
      color: this.color,
      labels: this.labels,
      hasChildren: this.hasChildren,
    };
    if (this.parent != null) r.parent = this.parent;
    if (this.configuration != null) r.configuration = this.configuration;
    return r;
  }

  async retrieveParent(): Promise<Range | null> {
    const { parent } = await this.rangeClient.retrieve(this.key);
    if (parent == null) return null;
    return await this.rangeClient.retrieve(parent);
  }

  async retrieveChildren(): Promise<Range[]> {
    return await this.rangeClient.retrieve({ parents: [this.key] });
  }

  async read(channel: channel.Lookup | channel.Payload): Promise<MultiSeries>;
  async read(channels: channel.Params): Promise<framer.Frame>;
  async read(channels: channel.Params): Promise<MultiSeries | framer.Frame> {
    return await this.frameClient.read(this.timeRange, channels);
  }

  async write(
    channel: channel.Lookup | channel.Payload,
    data: CrudeSeries,
    opts?: framer.WriteChannelOptions,
  ): Promise<void>;
  async write(
    channels: (channel.Lookup | channel.Payload)[],
    data: CrudeSeries[],
    opts?: framer.WriteOptions,
  ): Promise<void>;
  async write(
    data: Record<channel.Key | channel.Name, CrudeSeries>,
    opts?: framer.WriteOptions,
  ): Promise<void>;

  /**
   * Writes telemetry to the channels, starting at the start of the range. It commits
   * before it returns. The arguments are those of `client.write`, with no start.
   * `time` in the data holds the time of the samples, never a channel of that name.
   * @throws {NotFoundError} if a channel does not exist.
   * @throws {ValidationError} if the data type does not match the channel's, if the
   * `time` option is given for a write of more than one channel, or if `time` in the
   * data is the time of no channel in the write.
   */
  async write(
    channels: channel.Params | Record<channel.Key | channel.Name, CrudeSeries>,
    dataOrOpts?: CrudeSeries | CrudeSeries[] | framer.WriteOptions,
    opts?: framer.WriteChannelOptions,
  ): Promise<void> {
    await this.frameClient.write(this.timeRange.start, channels, dataOrOpts, opts);
  }

  /** Creates a range nested in this range. */
  async createChildRange(range: Omit<New, "parent">): Promise<Range> {
    return await this.rangeClient.create({ ...range, parent: this.key });
  }

  async retrieveLabels(): Promise<label.Label[]> {
    const { labels } = await this.rangeClient.retrieve(this.key);
    if (labels.length === 0) return [];
    return await this.labelClient.retrieve({ key: labels });
  }

  async addLabel(...labels: label.Key[]): Promise<void> {
    await this.rangeClient.editLabels(this.key, { added: labels });
  }

  async removeLabel(...labels: label.Key[]): Promise<void> {
    await this.rangeClient.editLabels(this.key, { removed: labels });
  }

  /** Attaches the configuration as {@link Client.attachConfiguration} does. */
  async attachConfiguration(): Promise<AttachWarning[]> {
    return await this.rangeClient.attachConfiguration(this.key);
  }

  static sort(a: Range, b: Range): number {
    return TimeRange.sort(a.timeRange, b.timeRange);
  }
}

export type RetrieveMultipleParams = z.infer<typeof retrieveRequestZ>;

export interface EditLabelsParams {
  added?: label.Key[];
  removed?: label.Key[];
}

/**
 * Canonicalizes every retrieve shape addressing more than one range. The time range arm
 * comes before the request, which would read a time range as an empty request.
 */
const retrieveMultiParamsZ = z.union([
  TimeRange.z.transform((overlaps): RetrieveMultipleParams => ({
    where: { overlaps },
  })),
  util.requestInputZ(retrieveRequestZ, retrieveInputZ),
]);

type OneParams = query.OneInput<typeof retrieveMultiParamsZ>;

const isOneParams = (params: object): params is OneParams => query.addressesOne(params);

/** Config for {@link Client}. */
export interface ClientConfig {
  framer: framer.Client;
  unary: UnaryClient;
  labels: label.Client;
  cache: query.Cache;
}

/**
 * Creates, reads, and deletes ranges on a Core. Reach it through `client.ranges`. Reads
 * return sugared {@link Range}s, served from a cache a change stream keeps current.
 */
export class Client extends query.Retriever<
  typeof retrieveMultiParamsZ,
  Key,
  Range,
  Range,
  { key: Key }
> {
  readonly type: string = "range";
  /** Cached queries for the parent of a range, keyed by the child's key. */
  readonly parent: query.Retrieves<Key, Range | null>;
  /** Cached queries for a range's metadata pairs, keyed by the range's key. */
  readonly metadata: query.Retrieves<Key, metadata.Pair[]>;
  private readonly cfg: ClientConfig;
  private readonly writer: Writer;
  private readonly store: query.Table<Key, Range>;
  private readonly dispatcher: actions.Controller<Key, Range, Action>;
  private readonly metadataPairs: query.Table<string, metadata.Pair>;
  /** The sequence of the last mark of each parent, so a read keeps newer marks. */
  private readonly marks = new Map<Key, number>();
  private markSeq = 0;
  private readingParents = false;
  /** A change needs a read of the parents that begins after it. */
  private parentsStale = false;

  constructor(cfg: ClientConfig) {
    const { cache } = cfg;
    const { ranges, metadataPairs } = createTables(
      cache,
      async (keys) => await this.execRetrieve(query.keysRequest(keys)),
    );
    const encodeAll = actions.createEncodeAll(reduceAll, encode);
    // Every write to a range reaches the client as actions.
    const dispatcher = new actions.Controller<Key, Range, Action>({
      store: ranges,
      listed: (action) => actions.changesField(action, LIST_FIELDS),
      ...actions.cacheHooks(cache),
      send: actions.sender(cfg.unary, "/range/dispatch", dispatchReqZ, dispatchResZ),
      reduce: (range, acts) => {
        const { payload } = range;
        const { next, inverse, targets } = reduceAll(payload, acts);
        return {
          next: next === payload ? range : this.sugarOne(next),
          inverse,
          targets,
        };
      },
      encode: (range, acts) => encodeAll(range.payload, acts),
      createOf: (action) => {
        const created = createOf(action);
        return created == null ? undefined : this.sugarOne(created);
      },
    });
    const listener = dispatcher.listener(ACTION_CHANNEL_NAME, scopedActionZ);
    const attached = query
      .createFetchListener<typeof keyZ, Key, Range>(ACTION_CHANNEL_NAME, keyZ)
      .bind(ranges);
    // The Core derives hasChildren only on read, so a range that a create or a move
    // places under a parent marks the parent here. A move or a delete can take the last
    // child from a parent, so either reads the marked ranges again. The read runs off
    // the stream, so it does not hold back later changes.
    const refreshParents = () =>
      void this.refreshParents((exc) => {
        // The next reconnect reads the ranges again.
        if (query.isOffline(exc)) return;
        cache.onError(
          new InternalError("cacheRefresh", {
            cause: new Error("failed to read the parents of ranges", { cause: exc }),
          }),
        );
      });
    cache.listen({
      ...listener,
      // onChange below reads the actions of every range.
      skim: undefined,
      onChange: async (frames) => {
        await listener.onChange(frames);
        let moved = false;
        frames.forEach(({ actions: acts }) =>
          acts.forEach((action) => {
            const parent = parentOf(action);
            if (parent != null) this.markParent(parent);
            if (actions.changesField(action, ["parent"])) moved = true;
          }),
        );
        if (moved) refreshParents();
        // An attach announces no commits, as they can name projects that this user
        // cannot see. A read returns the ones that they can.
        attached.onChange(
          frames
            .filter(({ actions }) =>
              actions.some(({ type }) => type === "configuration_attached"),
            )
            .map(({ key }) => key),
        );
      },
    });
    cache.listen({
      channel: DELETE_CHANNEL_NAME,
      records: "ranges",
      schema: keyZ,
      onChange: refreshParents,
    });
    const single = cache.queries<Key, Range, Key, Range>({
      name: "range",
      table: ranges,
      fetch: async (key) => [(await this.fetchSingle(key)).key],
      compose: ([record]) => record,
      keyOf: (key) => key,
      single: true,
    });
    super(cache, {
      name: "range",
      table: ranges,
      shortcut: shortcutZ,
      request: {
        list: {
          cursor: (r, order) => cursor(r.payload, order),
          compare: compareCursors,
        },
        schema: retrieveMultiParamsZ,
        fetch: async (query) => await this.execRetrieve(query),
        matches: (r, query) => matches(LINES, r.payload, query.where),
        serverComputed: (query) => serverComputed(LINES, query.where),
      },
      single: {
        schema: z.union([
          keyZ,
          z.strictObject({ key: keyZ }).transform(({ key }) => key),
        ]),
        space: single,
      },
    });
    this.cfg = cfg;
    this.writer = new Writer(cfg.unary);
    this.store = ranges;
    this.dispatcher = dispatcher;
    this.metadataPairs = metadataPairs;
    this.parent = cache.queries<Key, Range | null, Key, Range>({
      name: "parent range",
      table: ranges,
      fetch: async (query) => {
        const range = await this.fetchParent(query);
        return range == null ? [] : [range.key];
      },
      compose: (records) => records[0] ?? null,
      matches: (r, query) => this.store.get(query)?.parent === r.key,
      triggers: [
        // A change to the child range can move it to another parent.
        query.trigger<Key, Key, Key, Range>(ranges, (event, query) =>
          event.key === query ? "refetch" : null,
        ),
      ],
    });
    this.metadata = cache.queries<Key, metadata.Pair[], string, metadata.Pair>({
      name: "range metadata",
      table: this.metadataPairs,
      fetch: async (query) =>
        (await this.fetchMetadata(query)).map((p) => metadata.createPairKey(p)),
      compose: (records) => records,
      matches: (pair, query) => pair.range === query,
    });
  }

  /**
   * Creates the ranges. Change labels with {@link Client.editLabels}.
   * @throws {ValidationError} if a range with a carried key exists.
   */
  async create(range: New): Promise<Range>;
  async create(ranges: New[]): Promise<Range[]>;
  async create(ranges: New | New[]): Promise<Range | Range[]> {
    const single = !Array.isArray(ranges);
    const news = array.toArray(ranges);
    const keys = news.flatMap(({ key }) => (key == null ? [] : [key]));
    // A label change or a child streamed during the request is newer than the reply.
    const res = this.sugarMany(
      await this.dispatcher.create(
        keys,
        async (dispatchKey) => await this.writer.create(news, dispatchKey),
      ),
    ).map((r) => {
      const cached = this.store.get(r.key);
      return cached == null
        ? r
        : this.sugarOne({
            ...r.payload,
            labels: cached.labels,
            hasChildren: r.hasChildren || cached.hasChildren,
            configuration: cached.configuration,
          });
    });
    this.store.set(res);
    return single ? res[0] : res;
  }

  async rename(key: Key, name: Name): Promise<void> {
    await this.dispatcher.send(key, [set({ path: ["name"], value: name })]);
  }

  /**
   * Sets the end of the time range of a range.
   * @throws {NotFoundError} if no range has the key.
   * @throws {ValidationError} if the end is before the start of the range.
   */
  async setEnd(key: Key, end: CrudeTimeStamp): Promise<void> {
    const value = nanoseconds(new TimeStamp(end));
    await this.dispatcher.send(key, [set({ path: ["time_range", "end"], value })]);
  }

  /**
   * Sets the start and end of a range.
   * @throws {NotFoundError} if no range has the key.
   * @throws {ValidationError} if the start is after the end.
   */
  async setTimeRange(key: Key, timeRange: CrudeTimeRange): Promise<void> {
    const { start, end } = new TimeRange(timeRange);
    const value = { start: nanoseconds(start), end: nanoseconds(end) };
    await this.dispatcher.send(key, [set({ path: ["time_range"], value })]);
  }

  /**
   * Sets the color of a range, or clears it when the color is null.
   * @param value - A reference, or a color such as `"#FF0000"` that the range keeps as
   * a fixed color.
   * @throws {NotFoundError} if no range has the key.
   */
  async setColor(key: Key, value: color.Ref | xcolor.Crude | null): Promise<void> {
    const action =
      value == null
        ? remove({ path: [], key: "color" })
        : set({ path: ["color"], value: encodeColor(color.toRef(value)) });
    await this.dispatcher.send(key, [action]);
  }

  /**
   * Nests a range in a parent range, or makes it a top-level range when the parent is
   * null.
   * @param parent - The parent range, or its key.
   * @throws {NotFoundError} if no range has the key.
   * @throws {ValidationError} if the parent is the range itself or a range nested in
   * it.
   */
  async setParent(key: Key, parent: Key | Range | null): Promise<void> {
    const action =
      parent == null
        ? remove({ path: [], key: "parent" })
        : set({
            path: ["parent"],
            value: typeof parent === "string" ? parent : parent.key,
          });
    await this.dispatcher.send(key, [action]);
  }

  /**
   * Adds and removes labels on the range in one dispatch. The labels it holds that the
   * edit does not name stay in place.
   */
  async editLabels(
    key: Key,
    { added = [], removed = [] }: EditLabelsParams,
  ): Promise<void> {
    await this.dispatcher.send(key, [
      // An after key that no entry has puts the entry last, in the order of added.
      ...added.map((value) => insert({ path: ["labels"], value, after: value })),
      ...removed.map((k) => remove({ path: ["labels"], key: k })),
    ]);
  }

  /**
   * Attaches the configuration of the Core to the range: the commit that each unit last
   * applied, and whether the records of the unit differed from it. A unit is one
   * project, or the Global tier. It replaces the configuration that the range had.
   * @returns a warning for each unit that has applied no commit, whose commit the Core
   * could not fetch from the Git host, whose records differ from its commit, that the
   * Core did not compare, or whose tasks run an older config. It leaves out the units
   * and tasks that you cannot retrieve.
   * @throws {NotFoundError} if no range has the key.
   * @throws {ValidationError} if no unit has applied a commit.
   */
  async attachConfiguration(key: Key): Promise<AttachWarning[]> {
    const { range, warnings } = await this.writer.attachConfiguration(key);
    this.store.mirrorSet(key, (p) =>
      p == null
        ? p
        : this.sugarOne({ ...p.payload, configuration: range.configuration }),
    );
    return warnings;
  }

  private markParent(key: Key): void {
    this.marks.set(key, ++this.markSeq);
    this.setHasChildren(key, true);
  }

  // One read runs at a time, so replies stay in order. The calls that come during a
  // read share one more read after it, which runs even when the first fails.
  private async refreshParents(onError: (exc: unknown) => void): Promise<void> {
    this.parentsStale = true;
    if (this.readingParents) return;
    this.readingParents = true;
    while (this.parentsStale) {
      this.parentsStale = false;
      try {
        await this.readParents();
      } catch (exc) {
        onError(exc);
      }
    }
    this.readingParents = false;
  }

  // A mark made during the read is newer than what the read returns for that range.
  private async readParents(): Promise<void> {
    const keys = this.store.get((r) => r.hasChildren).map(({ key }) => key);
    if (keys.length === 0) return;
    const since = this.markSeq;
    const { records } = await this.execRetrieve(query.keysRequest(keys));
    records.forEach(({ key, hasChildren }) => {
      if ((this.marks.get(key) ?? 0) <= since) this.setHasChildren(key, hasChildren);
    });
  }

  private setHasChildren(key: Key, hasChildren: boolean): void {
    this.store.mirrorSet(key, (p) =>
      p == null || p.hasChildren === hasChildren
        ? p
        : this.sugarOne({ ...p.payload, hasChildren }),
    );
  }

  /**
   * Applies actions to the cached range and sends them to the Core. Paths and values
   * take the camelCase form of the cached range.
   * @throws {NotCachedError} if the range is not cached, before any change.
   * @throws {Error} if the range cannot hold an action, before any send.
   * @throws {Error} if the send fails, after the cached range drops the actions.
   */
  async dispatch(key: Key, actions: Action | Action[]): Promise<boolean> {
    return await this.dispatcher.dispatch(key, array.toArray(actions));
  }

  /**
   * Stages actions that commit atomically as one dispatch.
   * @throws {NotCachedError} if the document is not cached.
   */
  beginTransaction(key: Key): actions.Transaction<Action> {
    return this.dispatcher.transaction(key);
  }

  /** Deletes the ranges and every range nested in them. */
  async delete(key: Key | Key[], opts: query.WriteOptions = {}): Promise<void> {
    const keys = array.toArray(key);
    const drop = () => [this.store.delete(keys)];
    await query.optimistic({
      rollbacks: drop(),
      onOptimistic: opts.onOptimistic,
      commit: async () => await this.writer.delete(keys),
    });
    drop();
  }

  override async retrieve(params: Key | Name | OneParams): Promise<Range>;
  override async retrieve(
    params: Name[] | CrudeTimeRange | query.RequestInput<typeof retrieveMultiParamsZ>,
  ): Promise<Range[]>;
  override async retrieve(
    params:
      | Key
      | Name
      | OneParams
      | Name[]
      | CrudeTimeRange
      | query.RequestInput<typeof retrieveMultiParamsZ>,
  ): Promise<Range | Range[]> {
    // The branches narrow params onto different base overloads.
    if (typeof params === "string" || isOneParams(params))
      return await super.retrieve(params);
    return await super.retrieve(params);
  }

  private async execRetrieve(
    req: RetrieveMultipleParams,
  ): Promise<query.Answer<Range>> {
    const { ranges, seq } = await this.cfg.unary.send(
      "/range/retrieve",
      req,
      retrieveRequestZ,
      retrieveResponseZ,
    );
    return { records: this.sugarMany(ranges), seq };
  }

  /** Subscribes to every range set delivered to the cache. */
  onSet(handler: (range: Range) => void): destructor.Destructor {
    return util.onSet(this.store, (value) => handler(value));
  }

  /** Subscribes to every range delete delivered to the cache. */
  onDelete(handler: (key: Key) => void): destructor.Destructor {
    return util.onDelete(this.store, handler);
  }

  private createMetadataClient(key: Key): metadata.Client {
    return new metadata.Client(key, this.cfg.unary, this.metadataPairs);
  }

  private async fetchSingle(key: Key): Promise<Range> {
    const cached = this.store.get(key);
    if (cached != null) return cached;
    const ranges = await this.store.retrieve([key]);
    util.checkForMultipleOrNoResults(
      "range",
      { where: { key: { eq: key } } },
      ranges,
      true,
    );
    return ranges[0];
  }

  private async fetchParent(key: Key): Promise<Range | null> {
    const [child] = await this.store.retrieve([key]);
    const parent = child?.parent;
    if (parent == null) return null;
    const [range] = await this.store.retrieve([parent]);
    return range ?? null;
  }

  private async fetchMetadata(query: Key): Promise<metadata.Pair[]> {
    return await this.metadataPairs.track(async (since) => {
      const pairs = await this.createMetadataClient(query).list();
      const result: metadata.Pair[] = Object.entries(pairs).map(([key, value]) => ({
        range: query,
        key,
        value,
      }));
      result.forEach((p) =>
        this.metadataPairs.ingest(metadata.createPairKey(p), p, { since }),
      );
      return result;
    });
  }

  getMetadata(range: Key): metadata.Client {
    return this.createMetadataClient(range);
  }

  /**
   * Returns the parent of the given range, or null when it has none. Throws a
   * NotFoundError when the range does not exist.
   */
  async retrieveParent(range: Key): Promise<Range | null> {
    await this.retrieve(range);
    return await this.parent.retrieve(range);
  }

  sugarOne(payload: Payload): Range {
    return new Range(payload, {
      frameClient: this.cfg.framer,
      metadata: this.createMetadataClient(payload.key),
      labelClient: this.cfg.labels,
      rangeClient: this,
    });
  }

  sugarMany(payloads: Payload[]): Range[] {
    return payloads.map((payload) => this.sugarOne(payload));
  }
}

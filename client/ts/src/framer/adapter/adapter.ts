// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type CrudeSeries,
  DataType,
  errors,
  MultiSeries,
  Series,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";

import { channel } from "@/channel";
import { NotFoundError, ValidationError } from "@/errors";
import { ReadUnits, type UnitParams, unitsOfWrite } from "@/framer/adapter/unit";
import { Codec } from "@/framer/codec";
import { addTime, checkNoTime, type CrudeFrame, Frame, TIME } from "@/framer/frame";
import type { UnitSelection } from "@/framer/types.gen";
import type { project } from "@/project";
import { util } from "@/util";

/**
 * Looks up the channel of each lookup, in order, a repeat included. No lookups return
 * no channels. With a project, each path is read from the top of the project and of the
 * Global tier. Without one, it is read in every project. With refresh, the channels
 * come from the Core and not from the cache.
 * @throws {NotFoundError} if a lookup finds no channel.
 * @throws {MultipleFoundError} if several projects hold a channel at a path.
 * @throws {AccessDeniedError} if lookups holds a path, and a lookup finds a channel
 * that the caller cannot retrieve.
 */
export type ChannelRetriever = (
  lookups: channel.Lookup[],
  options?: Pick<channel.LookUpOptions, "project" | "refresh">,
) => Promise<channel.Payload[]>;

/** @returns a retriever that reads each path in project, when the caller names one. */
export const inProject = (
  retrieveChannels: ChannelRetriever,
  project?: project.Lookup,
): ChannelRetriever =>
  project == null
    ? retrieveChannels
    : async (lookups, options) =>
        await retrieveChannels(lookups, { ...options, project });

/** @returns payloads with each repeated key dropped, in order. */
const distinct = (payloads: channel.Payload[]): channel.Payload[] => [
  ...new Map(payloads.map((p) => [p.key, p])).values(),
];

/**
 * Marks the series of one decoded frame whose alignments hold in that frame only, which
 * are those on the own clock of a calculation in a contiguous read.
 */
export const scopeAlignments = (series: Series[]): void => {
  const scope = Symbol("frame");
  series.forEach((s) => {
    if (channel.isCalculationClock(s.clock)) s.scope = scope;
  });
};

export class ReadAdapter {
  private adapter: Map<channel.Key, string> | null;
  private readonly retrieveChannels: ChannelRetriever;
  private readonly readUnits: ReadUnits;
  keys: Set<channel.Key>;
  codec: Codec;
  private fetched: channel.Payload[] = [];

  private constructor(retrieveChannels: ChannelRetriever, readUnits: ReadUnits) {
    this.retrieveChannels = retrieveChannels;
    this.readUnits = readUnits;
    this.adapter = null;
    this.keys = new Set();
    this.codec = new Codec();
  }

  /**
   * @param unit - The unit to get the samples in. A channel that it does not name comes
   * in its own unit.
   * @throws {NotFoundError} if a channel, or a channel that unit names, does not exist.
   * @throws {ValidationError} if unit names a channel that is not among channels, if it
   * names "stored" for one channel, or if a unit is empty.
   */
  static async open(
    retrieveChannels: ChannelRetriever,
    channels: channel.Params,
    unit?: UnitParams,
  ): Promise<ReadAdapter> {
    const lookups = channel.lookups(channels);
    checkNoTime(lookups);
    const fetched = await retrieveChannels(lookups);
    const adapter = new ReadAdapter(
      retrieveChannels,
      await ReadUnits.open(unit, lookups, fetched, retrieveChannels),
    );
    adapter.set(lookups, fetched);
    adapter.advance();
    return adapter;
  }

  /**
   * Resolves the channels into the keys and the units of the next request. A channel
   * that the adapter had keeps its unit.
   * @param renewed - The channels that take the unit that the Core has for them now.
   * @returns true when the keys changed, or when a channel took its unit again.
   */
  async update(
    channels: channel.Params,
    renewed: channel.Key[] = [],
  ): Promise<boolean> {
    const lookups = channel.lookups(channels);
    checkNoTime(lookups);
    if (renewed.length > 0) await this.retrieveChannels(renewed, { refresh: true });
    const changed = this.set(lookups, await this.retrieveChannels(lookups), renewed);
    return changed || renewed.length > 0;
  }

  private set(
    lookups: channel.Lookup[],
    fetched: channel.Payload[],
    renewed: channel.Key[] = [],
  ): boolean {
    this.readUnits.update(fetched, renewed);
    const newKeys = new Set(fetched.map((c) => c.key));
    // A frame holds keys or text, never both, so the first lookup picks for every
    // column.
    this.adapter =
      fetched.length > 0 && typeof lookups[0] === "string"
        ? new Map(
            fetched.map((c, i) => {
              const l = lookups[i];
              return [c.key, typeof l === "string" ? l : (c.path ?? String(c.key))];
            }),
          )
        : null;
    if (newKeys.size === this.keys.size && newKeys.isSubsetOf(this.keys)) return false;
    this.fetched = distinct(fetched);
    this.keys = newKeys;
    return true;
  }

  /**
   * @returns the units for the next request: those of the channels that no request
   * named yet, or undefined for none. The Core keeps the unit of any other channel.
   */
  takeUnits(): UnitSelection | undefined {
    return this.readUnits.take();
  }

  /**
   * Advances the codec to the keys, as the Core does for every request that names
   * channels. Call it once before each such request, or frames after it decode as
   * empty.
   */
  advance(): void {
    // The Core skips an update that carries no keys, and both sides must agree on the
    // sequence number of each codec state.
    if (this.fetched.length === 0) return;
    this.codec.update(
      this.fetched.map((c) => c.key),
      this.fetched.map((c) => c.dataType),
    );
  }

  /**
   * Keeps the series of the requested channels, gives each its unit, and adds the time
   * series of each of their clocks. The first lookup picks how every column is keyed. A
   * key keys every column by key. A path keys each column by the text that names it,
   * and a key lookup by its channel's path.
   */
  async adapt(frm: Frame): Promise<Frame> {
    await this.readUnits.learn(frm);
    this.readUnits.label(frm);
    const out = this.keep(frm);
    frm.forEach((k, s) => {
      if (s.clock === k) addTime(out, s);
    });
    return out;
  }

  private keep(frm: Frame): Frame {
    if (this.adapter == null) {
      let shouldFilter = false;
      frm.forEach((k) => {
        if (!this.keys.has(k as channel.Key)) shouldFilter = true;
      });
      if (shouldFilter) return frm.filter((k) => this.keys.has(k as channel.Key));
      return frm;
    }
    const { adapter } = this;
    return frm.mapFilter((col, arr) => {
      if (typeof col === "number") {
        const lookup = adapter.get(col);
        if (lookup == null) return [col, arr, false];
        return [lookup, arr, true];
      }
      return [col, arr, true];
    });
  }
}

/** A column of a write: the key of a channel, or the time of the write. */
type Column = channel.Key | typeof TIME;

const noClockError = (): ValidationError =>
  new ValidationError(
    `"${TIME}" sets the time of no channel in this write. To write to a channel named "${TIME}", use its key.`,
  );

const twoChannelsError = (
  label: string | channel.Key,
  named: channel.Payload,
  keyed: channel.Payload,
): ValidationError =>
  new ValidationError(
    `${label} is the name of channel ${named.key} and the key of channel ${keyed.name}, and the writer holds both. Write a map or a list with the key as a number.`,
  );

const notInWriterError = (col: channel.Lookup): ValidationError =>
  new ValidationError(`
          Channel ${col} was not provided in the list of channels when opening the writer
        `);

/** @returns the one unit in units, where empty text is no unit. */
const oneUnit = (units: string[]): string => {
  const [unit = "", ...others] = new Set(units.filter((u) => u !== ""));
  if (others.length === 0) return unit;
  throw new ValidationError(
    `one channel of a write cannot hold samples in several units: ${[unit, ...others].join(", ")}`,
  );
};

/**
 * @returns the channels that a writer opens on for one write of columns.
 * @throws {ValidationError} if columns holds only "time".
 */
export const channelsOfWrite = (columns: channel.Params): channel.Params => {
  const lookups = channel.lookups(columns);
  const channels = lookups.filter((l) => l !== TIME);
  if (channels.length === 0 && lookups.length > 0) throw noClockError();
  return channels;
};

/** @returns time as timestamps that name clock, whatever clock time named before. */
const timeOn = (clock: channel.Key, time: Series): Series => {
  if (!time.dataType.isNumeric)
    throw new ValidationError(
      `the time of a write cannot hold ${time.dataType.toString()} samples`,
    );
  if (time.clock === clock && time.dataType.equals(DataType.TIMESTAMP)) return time;
  const { data, dataType } = time.convert(DataType.TIMESTAMP);
  return new Series({ data, dataType, clock });
};

/**
 * The samples that a write takes for one channel: anything a Series can be built from,
 * or one object for a json channel. A bare array holds many samples, so wrap a json
 * sample that is an array in a list: `[[1, 2]]`.
 */
export type CrudeSamples = CrudeSeries | MultiSeries | Record<string, unknown>;

// True for an object that Series cannot read as samples. Series reads an iterable as
// many samples, and a time value as one.
const isBareObject = (data: unknown): boolean =>
  typeof data === "object" &&
  data !== null &&
  !(Symbol.iterator in data) &&
  !(data instanceof TimeStamp || data instanceof TimeSpan || data instanceof Date) &&
  // An ArrayBuffer of another realm, as under jsdom, fails instanceof.
  Object.prototype.toString.call(data) !== "[object ArrayBuffer]";

// Builds the series that a user writes to a channel. Series reads a bare Uint8Array as
// encoded samples and a bare object as no samples, but a user who writes one to a
// bytes, video, or json channel means one sample.
const seriesOf = (
  data: CrudeSamples | null,
  { name, dataType }: Pick<channel.Payload, "name" | "dataType">,
): Series => {
  // Most data is numbers and arrays, so the shape is checked before the data type.
  let single = false;
  // The value of a json sample can be null, which a read returns.
  if (data === null) single = dataType.equals(DataType.JSON);
  else if (data instanceof Uint8Array)
    single = dataType.matches(DataType.BYTES, DataType.VIDEO);
  else if (isBareObject(data)) {
    const isFrame = data instanceof Frame;
    single = dataType.equals(DataType.JSON) && !isFrame && !ArrayBuffer.isView(data);
    if (!single)
      throw new ValidationError(
        `cannot write ${isFrame ? "a Frame" : "an object"} as the samples of the ${dataType.toString()} channel ${name}`,
      );
  }
  const unit =
    data instanceof MultiSeries ? oneUnit(data.series.map((s) => s.unit)) : "";
  const samples = single ? [data] : (data as CrudeSeries | null);
  return new Series({ data: samples, dataType, unit });
};

export class WriteAdapter {
  private byLookup: Map<channel.Lookup, channel.Payload>;
  private byKey: Map<channel.Key, channel.Payload>;
  // The top-level channel whose name is the digits of the key of another channel of the
  // writer, by that key.
  private namedAsKey: Map<channel.Key, channel.Payload>;
  // The clock of each stored channel: the key that its time is under.
  private clocks: Map<channel.Key, channel.Key>;
  // The unit of each channel that the writer names one for.
  private units: Record<channel.Key, string> = {};
  private readonly retrieveChannels: ChannelRetriever;
  keys: channel.Key[];
  codec: Codec;

  private constructor(retrieveChannels: ChannelRetriever) {
    this.retrieveChannels = retrieveChannels;
    this.byLookup = new Map();
    this.byKey = new Map();
    this.namedAsKey = new Map();
    this.clocks = new Map();
    this.keys = [];
    this.codec = new Codec();
  }

  static async open(
    retrieveChannels: ChannelRetriever,
    channels: channel.Params,
  ): Promise<WriteAdapter> {
    const adapter = new WriteAdapter(retrieveChannels);
    await adapter.update(channels);
    return adapter;
  }

  async adaptParams(data: channel.Params): Promise<channel.Key[]> {
    const arrParams = channel.paramsZ.parse(data);
    const keys = await Promise.all(
      arrParams.map(async (p) => await this.adaptToKey(p)),
    );
    return keys;
  }

  /**
   * @returns the unit of each key of the writer that params names. One unit for every
   * channel leaves out the channels that hold no numbers.
   * @throws {NotFoundError} if params names a channel that does not exist.
   * @throws {ValidationError} if params names a channel that is not in the writer, or
   * if a unit is empty.
   */
  async adaptUnits(params: UnitParams): Promise<Record<channel.Key, string>> {
    this.units = await unitsOfWrite(
      params,
      [...this.byLookup.keys()],
      [...this.byKey.values()],
      this.retrieveChannels,
    );
    return this.units;
  }

  async update(channels: channel.Params): Promise<boolean> {
    const lookups = channel.lookups(channels);
    checkNoTime(lookups);
    const fetched = await this.retrieveChannels(lookups);
    const results = distinct(fetched);
    const newKeys = results.map((c) => c.key);
    const newKeySet = new Set(newKeys);
    this.byLookup = new Map(fetched.map((c, i) => [lookups[i], c]));
    this.namedAsKey = new Map();
    // So a property of a record that names a top-level channel of the writer by digits
    // finds it, and not the channel with that key.
    results.forEach((c) => {
      const key = channel.recordLookup(c.name);
      if (c.group != null || typeof key !== "number") return;
      this.byLookup.set(c.name, c);
      if (key !== c.key && newKeySet.has(key)) this.namedAsKey.set(key, c);
    });
    const previousKeySet = new Set(this.keys);
    if (newKeySet.size === previousKeySet.size && newKeySet.isSubsetOf(previousKeySet))
      return false;
    this.byKey = new Map(results.map((c) => [c.key, c]));
    this.keys = newKeys;
    this.codec.update(
      this.keys,
      results.map((c) => c.dataType),
    );
    return true;
  }

  /**
   * Sets the clock of each stored channel from the clocks that the Core returned for
   * the open of the writer.
   *
   * @param groups - The time groups that the open declared. Then clocks holds the clock
   * of each group, in their order. Without groups, the writer has one clock.
   */
  setClocks(clocks: channel.Key[], groups?: channel.Key[][]): void {
    const stored = this.keys.filter((key) => this.byKey.get(key)?.virtual === false);
    this.clocks = new Map(
      (groups ?? [stored]).flatMap((group, i) =>
        clocks[i] == null ? [] : group.map((key) => [key, clocks[i]]),
      ),
    );
  }

  /**
   * @returns the lookup of each property of a record. One that holds only digits names
   * a channel of the writer by its name first, and is a key otherwise.
   * @throws {ValidationError} if a property is the name of one channel of the writer
   * and the key of another.
   */
  recordLookups(properties: string[]): channel.Lookup[] {
    return properties.map((p) => {
      const lookup = channel.recordLookup(p);
      if (typeof lookup === "string") return lookup;
      const named = this.byLookup.get(p);
      if (named == null) return lookup;
      const keyed = this.byKey.get(lookup);
      if (keyed != null && keyed.key !== named.key)
        throw twoChannelsError(p, named, keyed);
      return p;
    });
  }

  // A Frame does not keep whether its keys came from a record, whose digits can be a
  // name.
  private checkFrameKeys(frame: Frame): void {
    if (this.namedAsKey.size === 0) return;
    frame.columns.forEach((col) => {
      if (typeof col !== "number") return;
      const named = this.namedAsKey.get(col);
      const keyed = this.byKey.get(col);
      if (named != null && keyed != null) throw twoChannelsError(col, named, keyed);
    });
  }

  // The Core takes a series under the key of a clock as the time of the write, so only
  // expandTime may add one.
  private checkColumns(cols: Column[], series: Series[]): void {
    const units = new Map<channel.Payload, string>();
    cols.forEach((col, i) => {
      if (col === TIME) return;
      const ch = this.byKey.get(col);
      if (ch == null) throw notInWriterError(col);
      const { unit } = series[i];
      if (unit !== "") units.set(ch, oneUnit([units.get(ch) ?? "", unit]));
    });
    units.forEach((unit, ch) => {
      if (ch.key in this.units || ch.unit === "" || ch.unit === unit) return;
      // The name of a channel in a folder does not find it.
      const [label] = [...this.byLookup].find(([, c]) => c.key === ch.key) ?? [ch.key];
      const fix = JSON.stringify(this.keys.length === 1 ? unit : { [label]: unit });
      throw new ValidationError(
        `the samples are in ${unit} and channel ${ch.name} is in ${ch.unit}: pass unit: ${fix}`,
      );
    });
  }

  /**
   * @returns a frame of cols and series, with the time of the write under each clock of
   * its channels.
   * @throws {ValidationError} if a column is not in the writer or is in another unit.
   * @throws {ValidationError} if the time is the time of no channel.
   */
  private expandTime(cols: Column[], series: Series[]): Frame {
    this.checkColumns(cols, series);
    if (!cols.includes(TIME)) return new Frame(cols, series);
    const keys: channel.Key[] = [];
    const data: Series[] = [];
    const times: Series[] = [];
    cols.forEach((col, i) => {
      if (col === TIME) {
        times.push(series[i]);
        return;
      }
      keys.push(col);
      data.push(series[i]);
    });
    const clocks = new Set<channel.Key>();
    keys.forEach((key) => {
      const clock = this.clocks.get(key);
      if (clock != null) clocks.add(clock);
    });
    if (clocks.size === 0) throw noClockError();
    clocks.forEach((clock) =>
      times.forEach((time) => {
        keys.push(clock);
        data.push(timeOn(clock, time));
      }),
    );
    return new Frame(keys, data);
  }

  /** Builds the series of a column, and returns it with the key of its channel. */
  private async adaptColumn(
    col: channel.Lookup | channel.Payload,
    data: CrudeSamples | null,
  ): Promise<[Column, Series]> {
    if (col === TIME)
      return [TIME, seriesOf(data, { name: TIME, dataType: DataType.TIMESTAMP })];
    const pld = await this.fetchChannel(col);
    return [pld.key, seriesOf(data, pld)];
  }

  private async fetchChannel(
    ch: channel.Key | channel.Name | channel.Payload,
  ): Promise<channel.Payload> {
    // The channel set is fixed between updates, so cached payloads cannot go stale.
    const lookup = typeof ch === "object" ? util.keyOf("channel", ch) : ch;
    const cached =
      typeof lookup === "number" ? this.byKey.get(lookup) : this.byLookup.get(lookup);
    if (cached != null) return cached;
    const [res] = await this.retrieveChannels([lookup]);
    if (this.byKey.has(res.key)) this.byLookup.set(lookup, res);
    return res;
  }

  /**
   * @returns the key of the channel of the writer that lookup names, or null when it
   * names no channel of the writer.
   */
  private async writerKey(lookup: channel.Name): Promise<channel.Key | null> {
    try {
      const { key } = await this.fetchChannel(lookup);
      return this.byKey.has(key) ? key : null;
    } catch (e) {
      if (NotFoundError.matches(e)) return null;
      throw errors.fromUnknown(e);
    }
  }

  private async adaptToKey(k: channel.Key | channel.Name): Promise<channel.Key> {
    if (typeof k === "number") return k;
    const res = await this.fetchChannel(k);
    return res.key;
  }

  encode(frame: Frame): Uint8Array {
    return this.codec.encode(frame.toPayload());
  }

  async adapt(
    columnsOrData:
      channel.Params | Record<channel.Key | channel.Name, CrudeSamples> | CrudeFrame,
    series?: CrudeSamples | CrudeSamples[],
  ): Promise<Frame> {
    // Only a channel comes with series, as a record or a frame holds its own data.
    const single =
      typeof columnsOrData !== "object" ||
      (series != null && !Array.isArray(columnsOrData));
    if (single) {
      if (series == null)
        throw new ValidationError(`
        Received a single channel name or key but no series.
        `);
      const ch = columnsOrData as channel.Lookup | channel.Payload;
      const col = ch === TIME ? ch : await this.fetchChannel(ch);
      // A json sample can be an array.
      const json = typeof col === "object" && col.dataType.equals(DataType.JSON);
      if (Array.isArray(series))
        if (series.some((s) => s instanceof Series || (!json && Array.isArray(s))))
          throw new ValidationError(`
          Received a single channel name or key but multiple series.
          `);

      const [key, s] = await this.adaptColumn(col, series);
      return this.expandTime([key], [s]);
    }

    if (Array.isArray(columnsOrData)) {
      if (series == null)
        throw new ValidationError(`
          Received an array of channel names or keys but no series.
          `);
      if (!Array.isArray(series))
        throw new ValidationError(`
        Received an array of channel names or keys but no array of series.
        `);
      if (series.length !== columnsOrData.length)
        throw new ValidationError(
          `Received ${columnsOrData.length} channels but ${series.length} series.`,
        );
      const cols: Column[] = [];
      const data: Series[] = [];
      for (let i = 0; i < columnsOrData.length; i++) {
        const [col, s] = await this.adaptColumn(
          columnsOrData[i],
          series[i] as CrudeSamples,
        );
        cols.push(col);
        data.push(s);
      }
      return this.expandTime(cols, data);
    }

    if (columnsOrData instanceof Frame || columnsOrData instanceof Map) {
      const fr = new Frame(columnsOrData);
      if (columnsOrData instanceof Frame) this.checkFrameKeys(fr);
      if (fr.columns.every((col) => typeof col === "number")) {
        this.checkColumns(fr.columns, fr.series);
        return fr;
      }
      const cols = await Promise.all(
        fr.columns.map(async (col): Promise<Column> => {
          if (typeof col === "number" || col === TIME) return col;
          const key = await this.writerKey(col);
          if (key == null) throw notInWriterError(col);
          return key;
        }),
      );
      return this.expandTime(cols, fr.series);
    }

    const cols: Column[] = [];
    const data: Series[] = [];
    const lookups = this.recordLookups(Object.keys(columnsOrData));
    for (const [i, v] of Object.values(columnsOrData).entries()) {
      const [col, s] = await this.adaptColumn(lookups[i], v);
      cols.push(col);
      data.push(s);
    }
    return this.expandTime(cols, data);
  }
}

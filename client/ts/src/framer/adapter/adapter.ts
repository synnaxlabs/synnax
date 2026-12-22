// Copyright 2026 Synnax Labs, Inc.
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
  Series,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";

import { channel } from "@/channel";
import { NotFoundError, ValidationError } from "@/errors";
import { ClockAccess, type ClockReader } from "@/framer/clockAccess";
import { Codec } from "@/framer/codec";
import {
  addTime,
  type CrudeFrame,
  Frame,
  holdsClock,
  setClockAccess,
} from "@/framer/frame";

/**
 * Looks up the channel of each lookup, in order, a repeat included. No lookups return
 * no channels.
 * @throws {NotFoundError} if a lookup finds no channel.
 * @throws {AccessDeniedError} if lookups holds a path, and a lookup finds a channel
 * that the caller cannot retrieve.
 */
export type ChannelRetriever = (
  lookups: channel.Lookup[],
) => Promise<channel.Payload[]>;

/** @returns payloads with each repeated key dropped, in order. */
const distinct = (payloads: channel.Payload[]): channel.Payload[] => [
  ...new Map(payloads.map((p) => [p.key, p])).values(),
];

// The keys below this one belong to channels that no node leases, as a calculation.
const FIRST_LEASED_KEY = 1 << 20;

/**
 * Marks the series of one decoded frame whose alignments hold in that frame only, which
 * are those on the own clock of a calculation in a contiguous read.
 */
export const scopeAlignments = (series: Series[]): void => {
  const scope = Symbol("frame");
  series.forEach((s) => {
    if (s.clock > 0 && s.clock < FIRST_LEASED_KEY) s.scope = scope;
  });
};

export class ReadAdapter {
  private adapter: Map<channel.Key, string> | null;
  private readonly retrieveChannels: ChannelRetriever;
  keys: Set<channel.Key>;
  codec: Codec;
  private fetched: channel.Payload[] = [];
  // clocks holds the clock of each requested channel: its index, or its own key for an
  // index.
  private clocks = new Set<number>();
  // calculated holds the requested channels that calculations write.
  private calculated = new Set<channel.Key>();
  private readonly readClock: ClockReader | undefined;
  private clockAccess: ClockAccess | undefined;

  private constructor(retrieveChannels: ChannelRetriever, readClock?: ClockReader) {
    this.retrieveChannels = retrieveChannels;
    this.readClock = readClock;
    this.adapter = null;
    this.keys = new Set();
    this.codec = new Codec();
  }

  /**
   * @param readClock - Asks the Core to read a clock, so that a frame can tell a time
   * that the caller may not read. Leave it out of a read that asks for no time.
   */
  static async open(
    retrieveChannels: ChannelRetriever,
    channels: channel.Params,
    readClock?: ClockReader,
  ): Promise<ReadAdapter> {
    const adapter = new ReadAdapter(retrieveChannels, readClock);
    await adapter.update(channels);
    adapter.advance();
    return adapter;
  }

  /**
   * Resolves the channels into the keys of the next request.
   * @returns true when the keys changed.
   */
  async update(channels: channel.Params): Promise<boolean> {
    const lookups = channel.lookups(channels);
    const fetched = await this.retrieveChannels(lookups);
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
    this.clocks = new Set(fetched.map((c) => (c.isIndex ? c.key : c.index)));
    this.clocks.delete(0);
    this.calculated = new Set(fetched.filter((c) => c.calculated).map((c) => c.key));
    if (newKeys.size === this.keys.size && newKeys.isSubsetOf(this.keys)) return false;
    this.fetched = distinct(fetched);
    this.keys = newKeys;
    if (this.readClock != null)
      this.clockAccess = new ClockAccess(this.readClock, this.fetched);
    return true;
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
   * Keeps the series of the requested channels, and adds the time series of each clock
   * of a requested channel, so a frame that holds only time still times the samples of
   * an earlier frame. The first lookup picks how every column is keyed. A key keys
   * every column by key. A path keys each column by the text that names it, and a key
   * lookup by its channel's path.
   * @param streamed - Whether a stream sent the frame. The time series beside the
   * samples of calculations alone then repeats stamps that the index streams in a frame
   * of its own, so it times the samples but is no column of the index.
   */
  adapt(frm: Frame, streamed: boolean = false): Frame {
    const out = this.keep(streamed ? this.dropRepeated(frm) : frm);
    frm.forEach((k, s) => {
      if (s.clock === k && this.requestsClock(out, k)) addTime(out, s);
    });
    if (this.clockAccess != null) setClockAccess(out, this.clockAccess);
    return out;
  }

  /**
   * Adapts a frame of a read of stored samples, as adapt does, and asks the Core about
   * each clock whose time the frame lacks, so that the frame can name a refused one.
   */
  async adaptStored(frm: Frame): Promise<Frame> {
    const out = this.adapt(frm);
    const { clockAccess } = this;
    if (clockAccess == null) return out;
    const clocks = new Set<channel.Key>();
    out.series.forEach((s) => {
      if (s.clock !== 0 && s.length > 0) clocks.add(s.clock);
    });
    const missing = [...clocks].filter((c) => !holdsClock(out, c));
    await Promise.all(missing.map(async (c) => await clockAccess.ask(c)));
    return out;
  }

  // Returns frm without the columns of each clock that only calculations name in it.
  private dropRepeated(frm: Frame): Frame {
    const repeated = new Set<channel.Key | channel.Name>();
    const stored = new Set<channel.Key>();
    frm.forEach((k, s) => {
      if (this.calculated.has(k as channel.Key)) repeated.add(s.clock);
      else if (k !== s.clock) stored.add(s.clock);
    });
    stored.forEach((clock) => repeated.delete(clock));
    return repeated.size === 0 ? frm : frm.filter((k) => !repeated.has(k));
  }

  // A channel read across a change of its index holds series on its old clock too.
  private requestsClock(out: Frame, clock: number): boolean {
    return this.clocks.has(clock) || out.series.some((s) => s.clock === clock);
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

/** The key that holds the time of the channels of a write. No write looks it up. */
const TIME = "time";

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
export type CrudeSamples = CrudeSeries | Record<string, unknown>;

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
  return new Series({ data: single ? [data] : (data as CrudeSeries | null), dataType });
};

export class WriteAdapter {
  private byLookup: Map<channel.Lookup, channel.Payload>;
  private byKey: Map<channel.Key, channel.Payload>;
  // The top-level channel whose name is the digits of the key of another channel of the
  // writer, by that key.
  private namedAsKey: Map<channel.Key, channel.Payload>;
  // The clock of each stored channel: the key that its time is under.
  private clocks: Map<channel.Key, channel.Key>;
  // False when the open named a channel "time". Then "time" in a write is that channel.
  private timeReserved: boolean;
  private readonly retrieveChannels: ChannelRetriever;
  keys: channel.Key[];
  codec: Codec;

  private constructor(retrieveChannels: ChannelRetriever) {
    this.retrieveChannels = retrieveChannels;
    this.byLookup = new Map();
    this.byKey = new Map();
    this.namedAsKey = new Map();
    this.clocks = new Map();
    this.timeReserved = true;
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

  async update(channels: channel.Params): Promise<boolean> {
    const lookups = channel.lookups(channels);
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
    this.timeReserved = !lookups.includes(TIME);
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
   * Sets the clock of each channel from the clocks that the Core returned for the open
   * of the writer. The clock of a channel is its index channel. A channel with no index
   * channel takes the clock that is the index of no channel.
   *
   * @param groups - The time groups that the open declared. Then clocks holds the clock
   * of each group, in their order. A channel in no group whose index channel also times
   * a group takes the clock of that group.
   */
  setClocks(clocks: channel.Key[], groups?: channel.Key[][]): void {
    const stored = [...this.byKey.values()].filter((c) => !c.virtual);
    if (groups != null) {
      const grouped = new Map(groups.flatMap((g, i) => g.map((k) => [k, clocks[i]])));
      // The Core copies the time of a group under each index channel of the group, and
      // refuses a write that holds one of them too.
      const byIndex = new Map<channel.Key, channel.Key>();
      stored.forEach((c) => {
        const clock = grouped.get(c.key);
        if (clock != null) byIndex.set(c.index, clock);
      });
      this.clocks = new Map();
      stored.forEach((c) => {
        const clock = c.isIndex
          ? c.key
          : (grouped.get(c.key) ?? byIndex.get(c.index) ?? c.index);
        if (clock !== 0) this.clocks.set(c.key, clock);
      });
      return;
    }
    const indexOf = (c: channel.Payload): channel.Key => (c.isIndex ? c.key : c.index);
    const indexes = new Set(stored.map(indexOf));
    const unnamed = clocks.find((c) => !indexes.has(c)) ?? 0;
    this.clocks = new Map();
    stored.forEach((c) => {
      const clock = indexOf(c) || unnamed;
      if (clock !== 0) this.clocks.set(c.key, clock);
    });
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

  private isTime(col: channel.Lookup): col is typeof TIME {
    return this.timeReserved && col === TIME;
  }

  /**
   * @returns a frame of cols and series, with the time of the write under each clock of
   * its channels. A channel whose index channel is in the frame has its time already.
   * @throws {ValidationError} if the time is the time of no channel.
   */
  private expandTime(cols: Column[], series: Series[]): Frame {
    if (!cols.includes(TIME)) return new Frame(cols, series);
    const keys: channel.Key[] = [];
    const data: Series[] = [];
    const times: Series[] = [];
    cols.forEach((col, i) => {
      if (col === TIME) {
        times.push(series[i]);
        return;
      }
      if (!this.byKey.has(col)) throw notInWriterError(col);
      keys.push(col);
      data.push(series[i]);
    });
    const held = new Set(keys);
    const clocks = new Set<channel.Key>();
    keys.forEach((key) => {
      const clock = this.clocks.get(key);
      if (clock != null && !held.has(clock)) clocks.add(clock);
    });
    if (clocks.size === 0) throw noClockError();
    clocks.forEach((clock) => {
      // The codec takes a key that is no channel of the writer only from a series that
      // names it as its clock.
      const named = this.byKey.has(clock) ? 0 : clock;
      times.forEach((time) => {
        keys.push(clock);
        data.push(timeOn(named, time));
      });
    });
    return new Frame(keys, data);
  }

  /** Builds the series of a column, and returns it with the key of its channel. */
  private async adaptColumn(
    col: channel.Lookup | channel.Payload,
    data: CrudeSamples | null,
  ): Promise<[Column, Series]> {
    if (typeof col !== "object" && this.isTime(col))
      return [TIME, seriesOf(data, { name: TIME, dataType: DataType.TIMESTAMP })];
    const pld = await this.fetchChannel(col);
    return [pld.key, seriesOf(data, pld)];
  }

  private async fetchChannel(
    ch: channel.Key | channel.Name | channel.Payload,
  ): Promise<channel.Payload> {
    // The channel set is fixed between updates, so cached payloads cannot go stale.
    const lookup = typeof ch === "object" ? ch.key : ch;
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
    if (typeof columnsOrData === "string" || typeof columnsOrData === "number") {
      if (series == null)
        throw new ValidationError(`
        Received a single channel name or key but no series.
        `);
      const col = this.isTime(columnsOrData)
        ? columnsOrData
        : await this.fetchChannel(columnsOrData);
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
      if (fr.columns.every((col) => typeof col === "number")) return fr;
      const cols = await Promise.all(
        fr.columns.map(async (col): Promise<Column> => {
          if (typeof col === "number" || this.isTime(col)) return col;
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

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
  map,
  MultiSeries,
  Series,
  type SeriesDigest,
  type SeriesPayload,
  Size,
  type TelemValue,
  TimeRange,
  TimeStamp,
  unique,
} from "@synnaxlabs/x";
import * as z from "zod";

import { channel } from "@/channel";
import { NotFoundError, UnexpectedError, ValidationError } from "@/errors";
import { ClockTimes } from "@/framer/clockTimes";

type ColumnType = "key" | "name" | null;

/** A frame's shape without its samples, for logging and debugging. */
export interface Digest extends Record<channel.Key | channel.Name, SeriesDigest[]> {}

const columnType = (columns: channel.PrimitiveParams): ColumnType => {
  const arrKeys = array.toArray(columns);
  if (arrKeys.length === 0) return null;
  return typeof arrKeys[0] === "number" ? "key" : "name";
};

const validateMatchedColsAndSeries = (
  columns: channel.PrimitiveParams,
  series: Series[],
): void => {
  const colsArr = array.toArray(columns);
  if (colsArr.length === series.length) return;
  const colType = columnType(columns);
  if (colType === null)
    throw new ValidationError(
      "[Frame] - channel keys or names must be provided when constructing a frame.",
    );
  throw new ValidationError(
    `[Frame] - ${colType}s and series must be the same length.
    Got ${colsArr.length} ${colType}s and ${series.length} series.`,
  );
};

/**
 * The key that holds the time of the channels of a write. No write or read looks it up.
 * The framer does not export it.
 */
export const TIME = "time";

/**
 * Checks that no lookup of a read or a writer is "time". The framer does not export it.
 * @throws {ValidationError} if lookups holds "time".
 */
export const checkNoTime = (lookups: channel.Lookup[]): void => {
  if (lookups.includes(TIME))
    throw new ValidationError(
      `"${TIME}" is not a channel. Writes take time under "${TIME}", and frame.time(channel) gives a channel's time.`,
    );
};

/** Anything {@link Frame}'s constructor accepts. */
export type CrudeFrame =
  | Frame
  | CrudePayload
  | Map<channel.Key | channel.Name, Series[] | Series>
  | Record<channel.Key | channel.Name, Series[] | Series>;

/**
 * Adds series to the time of its clock in frame. A read adds the time of the channels
 * it reads, and a time series is never a channel of the frame. The framer does not
 * export it.
 */
export let addTime: (frame: Frame, series: Series) => void;

/**
 * @returns the stamps that the frame holds for the series, or undefined when it holds
 * none. The framer does not export it.
 */
export let heldTime: (frame: Frame, series: Series) => Series | undefined;

/**
 * @returns the time series that the frame holds for the clock. They can time samples
 * that an earlier frame brought. The framer does not export it.
 */
export let clockTimes: (frame: Frame, clock: number) => Series[];

/**
 * A frame is a collection of series mapped to a particular channel. Frames
 * can be keyed by channel name or channel key, but not both.
 *
 * Frames have two important characteristics: alignment and orientation.
 *
 * A frame's alignment defines how correlated the series for different channels in the
 * frame are:
 *
 * - A frame is weakly aligned if the time range occupied by all series of a
 * particular channel is the same for all channels in the frame. This means that the
 * series for a particular channel can have gaps between them.
 *
 * - A strongly aligned frame means that all channels share the same rate/index and
 * there are no gaps in time between series. Strongly aligned frames are natural
 * to interpret, as the values in a particular 'row' of the frame share the same
 * timestamp. All frames written to Synnax must be strongly aligned.
 *
 * - Unaligned frames don't meet the requirements for weakly or strongly aligned frames.
 * Unaligned frames are common when reading from channels that don't have the same
 * index/rate and are continuous in different periods of time.
 *
 * Frames also have an orientation: horizontal, vertical, or square.
 *
 * - Horizontal frames have a single channel, and are strongly aligned by default.
 * A horizontal frame typically has a single array (in which case, it's also 'square'),
 * although it can have multiple series if all the series are continuous in time.
 *
 * - Vertical frames are strongly aligned and have one or more channels, but ONLY a
 * single array per channel. Synnax requires that all frames written to the database are
 * vertical.
 *
 * - Square frames are both horizontal and vertical. Only a frame with a single channel
 * and array can be square.
 */
export class Frame {
  readonly columns: channel.Key[] | channel.Name[] = [];
  readonly series: Series[] = [];
  // #times holds the time series of each clock, by clock key, once the frame holds one.
  #times: Map<number, ClockTimes> | undefined;

  static {
    addTime = (frame, series) => {
      frame.#times ??= new Map();
      map.getOrInsert(frame.#times, series.clock, () => new ClockTimes()).add([series]);
    };
    heldTime = (frame, series) =>
      frame.#times?.get(series.clock)?.at(series) ?? undefined;
    clockTimes = (frame, clock) => [...(frame.#times?.get(clock) ?? [])];
  }

  constructor(
    columnsOrData: channel.PrimitiveParams | CrudeFrame = [],
    series: Series | Series[] = [],
  ) {
    if (columnsOrData instanceof Frame) {
      this.columns = columnsOrData.columns;
      this.series = columnsOrData.series;
      this.#times = columnsOrData.#times;
      return;
    }

    if (columnsOrData instanceof Map) {
      columnsOrData.forEach((v, k) => array.toArray(v).forEach((s) => this.push(k, s)));
      return;
    }

    const isObject = typeof columnsOrData === "object" && !Array.isArray(columnsOrData);

    if (isObject) {
      if ("keys" in columnsOrData && "series" in columnsOrData) {
        const data_ = frameZ.parse(columnsOrData);
        const series = data_.series.map((a) => seriesFromPayload(a));
        validateMatchedColsAndSeries(data_.keys, series);
        this.columns = data_.keys.slice();
        this.series = series;
      } else
        Object.entries(columnsOrData).forEach(([k, v]) => {
          const col = channel.recordLookup(k);
          array.toArray(v).forEach((s) => this.push(col, s));
        });
      return;
    }

    if (
      Array.isArray(columnsOrData) ||
      ["string", "number"].includes(typeof columnsOrData)
    ) {
      const data_ = array.toArray(series);
      const cols = array.toArray(columnsOrData) as channel.Key[] | channel.Name[];
      validateMatchedColsAndSeries(cols, data_);
      data_.forEach((d, i) => this.push(cols[i], d));
      return;
    }

    throw new ValidationError(
      `[Frame] - invalid frame construction parameters. data parameter ust be a frame
    payload, a list of lazy series, a lazy array, a map, or a record keyed by channel
    name. keys parameter must be a set of channel keys or channel names.`,
    );
  }

  /**
   * @returns "key" if the frame columns are channel keys, "name" if the columns are
   * channel names, and null if the frame has no columns.
   */
  get colType(): ColumnType {
    if (this.columns.length === 0) return null;
    const firstKey = this.columns[0];
    return typeof firstKey === "string" ? "name" : "key";
  }

  /**
   * @returns the channel keys if the frame is keyed by channel key, and throws an error
   * otherwise.
   */
  get keys(): channel.Key[] {
    if (this.colType === "name") throw new UnexpectedError("colType is not key");
    return (this.columns as channel.Key[]) ?? [];
  }

  /**
   * @returns the unique channel keys if the frame is keyed by channel key, and throws
   * an error otherwise.
   */
  get uniqueKeys(): channel.Key[] {
    return unique.unique(this.keys);
  }

  /**
   * @returns the channel names if the frame is keyed by channel name, and throws an
   * error otherwise.
   */
  get names(): string[] {
    if (this.colType === "key") throw new UnexpectedError("colType is not name");
    return (this.columns as string[]) ?? [];
  }

  /**
   * @returns the unique channel names if the frame is keyed by channel name, and throws
   * an error otherwise.
   */
  get uniqueNames(): string[] {
    return unique.unique(this.names);
  }

  /** @returns the unique columns in the frame. */
  get uniqueColumns(): channel.Key[] | channel.Name[] {
    return this.colType === "key" ? this.uniqueKeys : this.uniqueNames;
  }

  toPayload(): Payload {
    return {
      series: this.series.map((a) => seriesToPayload(a)),
      keys: [...this.keys],
    };
  }

  /**
   * @returns true if the frame is vertical: it holds one series per channel. Synnax
   * requires that all frames written to the database are vertical.
   */
  get isVertical(): boolean {
    return this.uniqueColumns.length === this.columns.length;
  }

  /**
   * @returns true if the frame is horizontal. Horizontal frames have a single channel,
   * and are strongly aligned by default. A horizontal frame typically has a single
   * array (in which case, it's also 'square'), although it can have multiple series if
   * all the series are continuous in time.
   */
  get isHorizontal(): boolean {
    return this.uniqueColumns.length === 1;
  }

  /**
   * @returns true if the frame is square. Square frames are both horizontal and
   * vertical. Only a frame with a single channel and array can be square.
   */
  get isSquare(): boolean {
    return this.isHorizontal && this.isVertical;
  }

  /**
   * @returns true if the frame is weakly aligned: the series of each channel span the
   * same time range. The series of a channel can have gaps between them.
   */
  get isWeaklyAligned(): boolean {
    if (this.columns.length <= 1) return true;
    const { timeRanges } = this;
    return timeRanges.every((tr) => tr.equals(timeRanges[0]));
  }

  // Gives the column that a channel would have in this frame.
  private columnOf(ch: channel.Lookup | channel.Payload): channel.Lookup {
    if (typeof ch !== "object") return ch;
    const [key] = channel.lookups(ch);
    if (this.colType !== "name") return key;
    // The Core sends the group of a channel even when it hides the path.
    const path = ch.path ?? (ch.group == null ? ch.name : undefined);
    if (path != null) {
      if (this.names.includes(path)) return path;
      // A read keeps the text that the caller gave, in any Unicode form.
      const nfc = path.normalize("NFC");
      return this.names.find((name) => name.normalize("NFC") === nfc) ?? path;
    }
    throw new ValidationError(
      `Channel "${ch.name}" is in a folder and holds no path, and the frame names its ` +
        "columns by path. Retrieve the channel with includePath, use the name that " +
        "the read used, or read by key.",
    );
  }

  /**
   * @returns the time range of the given channel, or of the whole frame without one.
   * @throws {ValidationError} if a channel object has no key, or if it is in a folder,
   * has no path, and the frame is keyed by name.
   */
  timeRange(col?: channel.Lookup | channel.Payload): TimeRange {
    if (col == null) {
      if (this.columns.length === 0) return TimeRange.ZERO;
      let start = TimeStamp.MAX;
      let end = TimeStamp.MIN;
      for (const { timeRange } of this.series) {
        if (timeRange.start.before(start)) start = timeRange.start;
        if (timeRange.end.after(end)) end = timeRange.end;
      }
      return new TimeRange(start, end);
    }
    const group = this.get(col);
    if (group == null) return TimeRange.ZERO;
    return group.timeRange;
  }

  latest(): Record<string, TelemValue | undefined> {
    return this.at(-1);
  }

  get timeRanges(): TimeRange[] {
    return this.uniqueColumns.map((col) => this.timeRange(col));
  }

  /**
   * @returns lazy series matching the given channel.
   * @param ch - the channel, its key, or its name. A frame keyed by name finds a
   * channel object by its path. Only a retrieve with `includePath` sets the path of a
   * channel in a folder.
   * @throws {ValidationError} if ch is "time" and the frame holds no such column. Use
   * {@link Frame.time} for the time of a channel.
   * @throws {ValidationError} if a channel object has no key, or if it is in a folder,
   * has no path, and the frame is keyed by name.
   */
  get(ch: channel.Lookup | channel.Payload): MultiSeries;

  /**
   * @returns a frame with the given channels.
   * @param channels - the channels, their keys, or their names. See the other overload
   * for how a frame finds a channel object.
   */
  get(channels: (channel.Lookup | channel.Payload)[]): Frame;

  get(channels: channel.Params): MultiSeries | Frame {
    if (Array.isArray(channels)) {
      const cols = new Set(channels.map((ch) => this.columnOf(ch)));
      return this.filter((k) => cols.has(k));
    }
    const col = this.columnOf(channels);
    const found = this.series.filter((_, i) => this.columns[i] === col);
    if (found.length === 0) checkNoTime([col]);
    return new MultiSeries(found);
  }

  /**
   * @returns the time of the channel: one time series for each series of the channel,
   * with the same length.
   * @throws {NotFoundError} if the frame holds no time for the channel: the read marked
   * it untimed, or it has no clock.
   * @throws {ValidationError} if a channel object has no key, or if it is in a folder,
   * has no path, and the frame is keyed by name.
   */
  time(channel: channel.Lookup | channel.Payload): MultiSeries;

  /**
   * @returns the time series of one series of the frame, with the same length.
   * @throws {NotFoundError} if the frame holds no time for the series.
   */
  time(series: Series): Series;

  time(target: channel.Lookup | channel.Payload | Series): MultiSeries | Series {
    if (target instanceof Series) return this.timeOf(target, "the series");
    const col = this.columnOf(target);
    return new MultiSeries(
      this.get(col).series.map((s) => this.timeOf(s, col.toString())),
    );
  }

  // Adds the time series that other holds to the frame's own.
  private keepTimes(other: Frame): void {
    other.#times?.forEach((times, clock) => {
      this.#times ??= new Map();
      map.getOrInsert(this.#times, clock, () => new ClockTimes()).add(times);
    });
  }

  private timeOf(series: Series, name: string): Series {
    const time = heldTime(this, series);
    if (time != null) return time;
    if (series.clock === 0)
      throw new NotFoundError(
        `The frame holds no time for ${name}, which has no clock`,
      );
    throw new NotFoundError(
      `The frame holds no time for ${name}. The read marked it untimed, or its stamps ` +
        "are in another frame of the read.",
    );
  }

  /**
   * Pushes a set of series for the given channel onto the frame. A channel object keys
   * an empty frame by key.
   * @throws {ValidationError} if a channel object has no key, or if it is in a folder,
   * has no path, and the frame is keyed by name.
   */
  push(ch: channel.Lookup | channel.Payload, ...v: Series[]): void;

  /** Pushes the frame onto the current frame. */
  push(frame: Frame): void;

  push(chOrFrame: channel.Lookup | channel.Payload | Frame, ...v: Series[]): void {
    if (chOrFrame instanceof Frame) {
      if (
        chOrFrame.colType != null &&
        this.colType !== null &&
        chOrFrame.colType !== this.colType
      )
        throw new ValidationError("keyVariant must match");
      chOrFrame.series.forEach((s, i) => {
        this.series.push(s);
        (this.columns as channel.Key[]).push(chOrFrame.columns[i] as channel.Key);
      });
      this.keepTimes(chOrFrame);
      return;
    }
    const col = this.columnOf(chOrFrame);
    if (typeof col === "string" && this.colType === "key")
      throw new ValidationError("keyVariant must match");
    else if (typeof col !== "string" && this.colType === "name")
      throw new ValidationError("keyVariant must match");
    v.forEach((s) => {
      this.series.push(s);
      (this.columns as channel.Key[]).push(col as channel.Key);
    });
  }

  /**
   * @returns a shallow copy of this frame containing all series in the current frame
   * and the provided frame.
   */
  concat(frame: Frame): Frame {
    const out = new Frame([...this.columns, ...frame.columns] as channel.Key[], [
      ...this.series,
      ...frame.series,
    ]);
    out.keepTimes(this);
    out.keepTimes(frame);
    return out;
  }

  /**
   * @returns true if the frame contains the provided channel.
   * @param ch - the channel, its key, or its name.
   * @throws {ValidationError} if a channel object has no key, or if it is in a folder,
   * has no path, and the frame is keyed by name.
   */
  has(ch: channel.Lookup | channel.Payload): boolean {
    const col = this.columnOf(ch);
    if (typeof col === "string" && this.colType === "key") return false;
    if (typeof col === "number" && this.colType === "name") return false;
    return (this.columns as channel.Key[]).includes(col as channel.Key);
  }

  /**
   * @returns a new frame containing the mapped output of the provided function.
   * @param fn - a function that takes a channel key, series, and index, and returns a
   * new key and series.
   */
  map(
    fn: (
      k: channel.Key | channel.Name,
      arr: Series,
      i: number,
    ) => [channel.Key | channel.Name, Series],
  ): Frame {
    const frame = new Frame();
    this.forEach((k, arr, i) => frame.push(...fn(k, arr, i)));
    frame.keepTimes(this);
    return frame;
  }

  mapFilter(
    fn: (
      k: channel.Key | channel.Name,
      arr: Series,
      i: number,
    ) => [channel.Key | channel.Name, Series, boolean],
  ): Frame {
    const frame = new Frame();
    this.forEach((k, arr, i) => {
      const [newK, newArr, keep] = fn(k, arr, i);
      if (keep) frame.push(newK, newArr);
    });
    frame.keepTimes(this);
    return frame;
  }

  /**
   * Iterates over all series in the current frame.
   * @param fn - a function that takes a channel key and series.
   */
  forEach(fn: (k: channel.Key | channel.Name, arr: Series, i: number) => void): void {
    this.columns.forEach((k, i) => {
      const a = this.series[i];
      fn(k, a, i);
    });
  }

  /**
   * Iterates over all unique columns in the frame.
   * @param fn - a function that takes a channel key, multi-series, and index.
   */
  forEachUnique(
    fn: (k: channel.Key | channel.Name, ms: MultiSeries, i: number) => void,
  ): void {
    this.uniqueColumns.forEach((k, i) => fn(k, this.get(k), i));
  }

  at(index: number, required: true): Record<channel.Key | channel.Name, TelemValue>;

  at(
    index: number,
    required?: false,
  ): Record<channel.Key | channel.Name, TelemValue | undefined>;

  at(
    index: number,
    required = false,
  ): Record<channel.Key | channel.Name, TelemValue | undefined> {
    const res: Record<channel.Key | channel.Name, TelemValue> = {};
    this.uniqueColumns.forEach((k) => {
      res[k] = this.get(k).at(index, required as true);
    });
    return res;
  }

  /**
   * @returns a new frame containing all series in the current frame that pass
   * the provided filter function.
   * @param fn - a function that takes a channel key and series and returns a boolean.
   */
  filter(
    fn: (k: channel.Key | channel.Name, arr: Series, i: number) => boolean,
  ): Frame {
    const frame = new Frame();
    this.columns.forEach((k, i) => {
      const a = this.series[i];
      if (fn(k, a, i)) frame.push(k, a);
    });
    frame.keepTimes(this);
    return frame;
  }

  /** @returns the total number of bytes in the frame. */
  get byteLength(): Size {
    return new Size(this.series.reduce((acc, v) => acc.add(v.byteLength), Size.ZERO));
  }

  /**
   * @returns a digest of information about the structure of the frame for debugging
   * purposes.
   */
  get digest(): Digest {
    // A channel can have the name of an object member, such as "constructor".
    const digest: Digest = Object.create(null);
    this.columns.forEach((k, i) => {
      const sd = this.series[i].digest;
      if (k in digest) digest[k].push(sd);
      else digest[k] = [sd];
    });
    return digest;
  }

  /** @returns the total number of samples in the frame. */
  get length(): number {
    return this.series.reduce((acc, v) => acc + v.length, 0);
  }

  toString(): string {
    let str = `Frame{\n`;
    this.uniqueColumns.forEach((c) => {
      str += `  ${c}: ${this.get(c)
        .series.map((s) => s.toString())
        .join(",")}\n`;
    });
    str += "}";
    return str;
  }
}

/** Zod schema for a frame on the wire. */
export const frameZ = z.object({
  keys: z.union([
    z.null().transform<number[]>(() => []),
    z.number().array().default([]),
  ]),
  series: z.union([
    z.null().transform<z.infer<typeof Series.crudeZ>[]>(() => []),
    Series.crudeZ.array().default([]),
  ]),
});

export interface Payload extends z.infer<typeof frameZ> {}

export interface CrudePayload extends z.input<typeof frameZ> {}

/** Rebuilds a {@link Series} from its wire form. */
export const seriesFromPayload = (series: SeriesPayload): Series => {
  const { dataType, data, timeRange, alignment, alignmentMultiple, clock, unitKey } =
    series;
  return new Series({
    data,
    dataType,
    timeRange,
    alignment,
    alignmentMultiple,
    clock,
    unitKey,
    trusted: true,
  });
};

/** Reduces a {@link Series} to its wire form. */
export const seriesToPayload = (series: Series): SeriesPayload => {
  const { data } = series;
  return {
    timeRange: series.timeRange,
    dataType: series.dataType,
    data:
      data.byteOffset === 0 && data.byteLength === data.buffer.byteLength
        ? data.buffer
        : data.slice().buffer,
    alignment: series.alignment,
    alignmentMultiple: series.alignmentMultiple,
    clock: series.clock === 0 ? undefined : series.clock,
    unitKey: series.unitKey === 0 ? undefined : series.unitKey,
  };
};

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
import {
  AccessDeniedError,
  NotFoundError,
  UnexpectedError,
  ValidationError,
} from "@/errors";
import type { ClockAccess } from "@/framer/clockAccess";

type ColumnType = "key" | "name" | null;

// Returns the stamps at the alignments of series, or null when times, the time series
// of its clock, lack one. Several of times can hold them: a read that asks for an index
// gives its samples in the steps of the index, not in those of the channels on it.
const stampsOf = (times: Series[], series: Series): Series | null => {
  const step = series.alignmentMultiple;
  const pieces: Series[] = [];
  let at = series.alignment;
  let left = series.length;
  do {
    let held: Series | null = null;
    let from = 0;
    let taken = -1;
    for (const time of times) {
      const start = at - time.alignment;
      if (time.alignmentMultiple !== step || start < 0n || start % step !== 0n)
        continue;
      const offset = Number(start / step);
      const count = Math.min(left, time.length - offset);
      if (count <= taken) continue;
      [held, from, taken] = [time, offset, count];
      if (taken === left) break;
    }
    if (held == null || (taken === 0 && left > 0)) return null;
    pieces.push(held.sub(from, from + taken));
    at += BigInt(taken) * step;
    left -= taken;
  } while (left > 0);
  if (pieces.length === 1) return pieces[0];
  const { data, dataType, timeRange } = new MultiSeries(pieces);
  return new Series({
    data,
    dataType,
    timeRange,
    alignment: series.alignment,
    alignmentMultiple: step,
    clock: series.clock,
  });
};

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

/** @returns true if the frame holds a time series of the clock. */
export let holdsClock: (frame: Frame, clock: channel.Key) => boolean;

/**
 * Sets what tells a frame that a read made whether the caller may read a time that the
 * frame lacks. The framer does not export it.
 */
export let setClockAccess: (frame: Frame, access: ClockAccess) => void;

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
  #times: Map<number, Series[]> | undefined;
  #clockAccess: ClockAccess | undefined;

  static {
    addTime = (frame, series) => {
      frame.#times ??= new Map();
      const held = frame.#times.get(series.clock);
      if (held == null) frame.#times.set(series.clock, [series]);
      else held.push(series);
    };
    heldTime = (frame, series) =>
      stampsOf(frame.#times?.get(series.clock) ?? [], series) ?? undefined;
    holdsClock = (frame, clock) => frame.#times?.has(clock) === true;
    setClockAccess = (frame, access) => {
      frame.#clockAccess = access;
    };
  }

  constructor(
    columnsOrData: channel.PrimitiveParams | CrudeFrame = [],
    series: Series | Series[] = [],
  ) {
    if (columnsOrData instanceof Frame) {
      this.columns = columnsOrData.columns;
      this.series = columnsOrData.series;
      this.#times = columnsOrData.#times;
      this.#clockAccess = columnsOrData.#clockAccess;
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

  timeRange(col?: channel.Key | channel.Name): TimeRange {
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
   * @returns lazy series matching the given channel key or name.
   * @param key - the channel key or name.
   */
  get(key: channel.Key | channel.Name): MultiSeries;

  /**
   * @returns a frame with the given channel keys or names.
   * @param keys - the channel keys or names.
   */
  get(keys: channel.Key[] | channel.Name[]): Frame;

  get(key: channel.PrimitiveParams): MultiSeries | Frame {
    if (Array.isArray(key))
      return this.filter((k) => (key as channel.Key[]).includes(k as channel.Key));
    return new MultiSeries(this.series.filter((_, i) => this.columns[i] === key));
  }

  /**
   * @returns the time of the channel: one time series for each series of the channel,
   * with the same length.
   * @throws {AccessDeniedError} if the caller may read the channel but not its time.
   * A live frame can throw NotFoundError first, until the Core answers.
   * @throws {NotFoundError} if the frame holds no time for the channel: the read marked
   * it untimed, or it has no clock.
   */
  time(channel: channel.Key | channel.Name): MultiSeries;

  /**
   * @returns the time series of one series of the frame, with the same length.
   * @throws {AccessDeniedError} if the caller may read the series but not its time.
   * @throws {NotFoundError} if the frame holds no time for the series.
   */
  time(series: Series): Series;

  time(target: channel.Key | channel.Name | Series): MultiSeries | Series {
    if (target instanceof Series) return this.timeOf(target, "the series");
    return new MultiSeries(
      this.get(target).series.map((s) => this.timeOf(s, target.toString())),
    );
  }

  // Adds the time series that other holds to the frame's own.
  private keepTimes(other: Frame): void {
    this.#clockAccess ??= other.#clockAccess;
    other.#times?.forEach((series, clock) => {
      this.#times ??= new Map();
      const held = this.#times.get(clock);
      if (held == null) this.#times.set(clock, [...series]);
      else held.push(...series.filter((s) => !held.includes(s)));
    });
  }

  private timeOf(series: Series, name: string): Series {
    const time = heldTime(this, series);
    if (time != null) return time;
    if (series.clock === 0)
      throw new NotFoundError(
        `The frame holds no time for ${name}, which has no clock`,
      );
    const access = this.#clockAccess;
    if (access?.denies(series.clock) === true) {
      const column = this.columns[this.series.indexOf(series)];
      const ch = (typeof column === "number" ? access.nameOf(column) : column) ?? name;
      throw new AccessDeniedError(
        `No access to the time of ${ch}. Its times are on channel ${series.clock}. ` +
          "Ask an administrator for access to that channel. You can still read the " +
          `values of ${ch}`,
      );
    }
    throw new NotFoundError(
      `The frame holds no time for ${name}. The read marked it untimed, or its stamps ` +
        "are in another frame of the read. To get them in this frame, leave its index " +
        "out of the read",
    );
  }

  /** Pushes a set of series for the given channel onto the frame. */
  push(key: channel.Key | channel.Name, ...v: Series[]): void;

  /** Pushes the frame onto the current frame. */
  push(frame: Frame): void;

  push(keyOrFrame: channel.Key | channel.Name | Frame, ...v: Series[]): void {
    if (keyOrFrame instanceof Frame) {
      if (
        keyOrFrame.colType != null &&
        this.colType !== null &&
        keyOrFrame.colType !== this.colType
      )
        throw new ValidationError("keyVariant must match");
      keyOrFrame.series.forEach((s, i) => {
        this.series.push(s);
        (this.columns as channel.Key[]).push(keyOrFrame.columns[i] as channel.Key);
      });
      this.keepTimes(keyOrFrame);
      return;
    }
    if (typeof keyOrFrame === "string" && this.colType === "key")
      throw new ValidationError("keyVariant must match");
    else if (typeof keyOrFrame !== "string" && this.colType === "name")
      throw new ValidationError("keyVariant must match");
    v.forEach((s) => {
      this.series.push(s);
      (this.columns as channel.Key[]).push(keyOrFrame as channel.Key);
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
   * @returns true if the frame contains the provided channel key or name.
   * @param channel - the channel key or name to check.
   */
  has(channel: channel.Key | channel.Name): boolean {
    if (typeof channel === "string" && this.colType === "key") return false;
    if (typeof channel === "number" && this.colType === "name") return false;
    return (this.columns as channel.Key[]).includes(channel as channel.Key);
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
  const { dataType, data, timeRange, alignment, alignmentMultiple, clock } = series;
  return new Series({
    data,
    dataType,
    timeRange,
    alignment,
    alignmentMultiple,
    clock,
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
  };
};

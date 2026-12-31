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
  DataType,
  map,
  math,
  Series,
  TimeRange,
  TimeStamp,
} from "@synnaxlabs/x";

import { channel } from "@/channel";
import type { dynamic } from "@/framer/cache/dynamic";
import { grid } from "@/framer/cache/grid";
import { insertion } from "@/framer/cache/insertion";

/** The usual grid level of raw blocks: 2^16 milliseconds, about 65.5 seconds. */
export const RAW_LEVEL = 16;

/** A cached part of one channel's samples. */
export interface Block {
  readonly channel: channel.Key;
  /** The span of the block's samples. */
  readonly range: TimeRange;
  /** When the oldest fetch the block answers reads with landed. */
  readonly fetchedAt: TimeStamp;
  /** The bytes of the samples that only the block holds. */
  readonly bytes: number;
  /**
   * The series whose buffers other blocks can hold too. The store counts each such
   * buffer once, while any block holds it.
   */
  readonly shared?: readonly Series[];
  /** True while the block must stay cached, as when a subscription serves it. */
  readonly held: boolean;
  /**
   * True when the fetch saw the channel's samples reach the block's coverage end.
   * Appends land after the channel's newest sample, so none lands in a sealed block.
   */
  readonly sealed: boolean;
  /** The number of subscriptions that serve the block's series. */
  pins: number;
}

/** @returns the tile of the raw block of the level that holds the timestamp. */
export const rawTile = (ts: TimeStamp, level: number = RAW_LEVEL): number =>
  grid.tileAt(ts, level);

/** @returns the store key of the channel's raw block at the tile. */
export const rawKey = (ch: channel.Key, tile: number): string => `${ch}/raw/${tile}`;

const OFFSET_MASK = (1n << 32n) - 1n;

/** @returns the number of the alignment: the stretch of its sample on its clock. */
export const domainOf = (alignment: bigint): bigint => alignment >> 32n;

/** @returns the index of the alignment's sample in its number. */
export const offsetOf = (alignment: bigint): number => Number(alignment & OFFSET_MASK);

/** @returns the samples of the series in the same buffer, at another place or time. */
export const derive = (
  s: Series,
  {
    alignment = s.alignment,
    timeRange = s.timeRange,
  }: { alignment?: bigint; timeRange?: TimeRange },
): Series =>
  new Series({
    data: s.data,
    dataType: s.dataType,
    timeRange,
    sampleOffset: s.sampleOffset,
    alignment,
    alignmentMultiple: s.alignmentMultiple,
    clock: s.clock,
    unitKey: s.unitKey,
    unit: s.unit,
    targetUnit: s.targetUnit,
    trusted: true,
  });

/**
 * @returns the series with the time range of its stamps: from the first to just after
 * the last.
 */
export const withStamps = (s: Series, stamps: Series): Series =>
  derive(s, {
    timeRange: new TimeRange(
      BigInt(stamps.data[0]),
      BigInt(stamps.data[stamps.length - 1]) + 1n,
    ),
  });

/**
 * @returns the position of the first sample of the timestamp series at or after t,
 * searching from lo.
 */
export const search = (s: Series, t: bigint, lo = 0): number =>
  lo + array.partitionPoint(s.length - lo, (i) => BigInt(s.data[lo + i]) >= t);

/** The stamps and samples of one channel that a fetch read in one block. */
export interface Part {
  timestamps: Series[];
  series: Series[];
  /** The end of the span of the part's newest sample, or null with no samples. */
  newestEnd: TimeStamp | null;
}

const cut = (s: Series, tr: TimeRange): Series =>
  derive(s, {
    timeRange: new TimeRange(
      TimeStamp.max(s.timeRange.start, tr.start),
      TimeStamp.min(s.timeRange.end, tr.end),
    ),
  });

/**
 * Splits a fetch's series of one channel at raw block edges by their stamps, and cuts
 * the time range of each part to its block. A series cut in two copies its samples, so
 * a block never holds the buffer of samples another block holds. Each sample keeps its
 * Core alignment.
 * @param series - The fetch's series of the channel.
 * @param times - The stamps of each series, at its alignment and with its length.
 * @param level - The grid level of the raw blocks.
 * @returns the part of each raw block that holds samples, by block tile.
 */
export const split = (
  series: Series[],
  times: Series[],
  level: number = RAW_LEVEL,
): Map<number, Part> => {
  const parts = new Map<number, Part>();
  series.forEach((s, i) => {
    const t = times[i];
    for (let lo = 0; lo < t.length;) {
      const tile = rawTile(new TimeStamp(t.data[lo]), level);
      const range = grid.tileRange({ level, tile });
      const hi = search(t, range.end.valueOf(), lo);
      const part = map.getOrInsert(parts, tile, () => ({
        timestamps: [],
        series: [],
        newestEnd: null,
      }));
      const whole = lo === 0 && hi === t.length;
      const stamps = whole ? t : t.slice(lo, hi);
      part.series.push(cut(whole ? s : s === t ? stamps : s.slice(lo, hi), range));
      part.timestamps.push(cut(stamps, range));
      const end = new TimeStamp(BigInt(t.data[hi - 1]) + 1n);
      if (part.newestEnd == null || end.after(part.newestEnd)) part.newestEnd = end;
      lo = hi;
    }
  });
  return parts;
};

const sumBytes = (series: Series[]): number =>
  math.sum(series.map((s) => s.byteCapacity.valueOf()));

const NO_SERIES: readonly Series[] = [];

const byStart = (a: Series, b: Series): number => {
  const x = a.timeRange.start.valueOf();
  const y = b.timeRange.start.valueOf();
  if (x !== y) return x < y ? -1 : 1;
  if (a.clock !== b.clock) return a.clock - b.clock;
  return a.alignment < b.alignment ? -1 : a.alignment > b.alignment ? 1 : 0;
};

const byAlignment = (a: Series, b: Series): number =>
  a.alignment < b.alignment ? -1 : a.alignment > b.alignment ? 1 : 0;

// Returns true when the time ranges can hold samples of one stretch. A series with no
// time range can be in any.
const meets = (a: TimeRange, b: TimeRange): boolean =>
  a.isZero || b.isZero || a.overlapsWith(b);

// Returns true when a and b are in one alignment space: the same number, and spans that
// can hold the same stretch. A repeated number with other stamps is another space.
const sameSpace = (a: Series, b: Series): boolean =>
  domainOf(a.alignment) === domainOf(b.alignment) && meets(a.timeRange, b.timeRange);

// Returns true when s holds a sample at each alignment of t, in the space of t.
const holds = (s: Series, t: Series): boolean =>
  sameSpace(s, t) &&
  s.alignment <= t.alignment &&
  t.alignmentBounds.upper <= s.alignmentBounds.upper;

// Returns true when the series goes at the end of the list: it starts after the last
// series of the list, in its number, at a later alignment.
const follows = (list: Series[], series: Series): boolean => {
  const last = list.at(-1);
  if (last == null) return true;
  return (
    domainOf(last.alignment) === domainOf(series.alignment) &&
    last.alignmentBounds.upper <= series.alignment &&
    !series.timeRange.start.before(last.timeRange.start)
  );
};

// Adds the series to the ordered list of one clock's series. Samples the list holds
// in the series' space win. Returns the list in time order.
const insertInto = (list: Series[], series: Series): Series[] => {
  if (follows(list, series)) return [...list, series];
  const space = list.filter((s) => sameSpace(s, series)).sort(byAlignment);
  const plan = insertion.buildPlan(
    space.map((s) => s.alignmentBounds),
    series.alignmentBounds,
  );
  if (plan == null) return list;
  const { removeBefore, removeAfter, insertInto: at, deleteInBetween } = plan;
  let s = series.slice(removeBefore, series.length - removeAfter);
  if (s.length === 0) return list;
  // A slice keeps the untrimmed time range, which overlaps the neighbors it was
  // trimmed against.
  if (removeBefore > 0 || removeAfter > 0) {
    const { start, end } = s.timeRange;
    s = derive(s, {
      timeRange: new TimeRange(
        removeBefore > 0 ? space[at - 1].timeRange.end : start,
        removeAfter > 0 ? space[at + deleteInBetween].timeRange.start : end,
      ),
    });
  }
  const dropped = new Set(space.slice(at, at + deleteInBetween));
  const next = list.filter((x) => !dropped.has(x));
  next.push(s);
  return next.sort(byStart);
};

/**
 * One channel's raw samples over one tile of the grid. Each sample keeps its Core
 * alignment, and each clock and number has an alignment space of its own. Fetched
 * series cover the block from its start. While a join writes the stream into the block,
 * the stream's buffer holds the samples after them. The block of a clock's channel also
 * holds stamps of the clock that came with other channels' samples, or that stayed when
 * its own samples expired.
 */
export class Raw implements Block {
  readonly range: TimeRange;
  fetchedAt = TimeStamp.ZERO;
  sealed = false;
  pins = 0;
  /** Fetched samples cover [coveredStart, coveredEnd). */
  coveredStart: TimeStamp;
  coveredEnd: TimeStamp;
  // fetched holds the fetched series of each clock in time order, with no overlap in
  // any alignment space.
  private readonly _fetched = new Map<number, Series[]>();
  // known holds the clocks the block holds a series of or covered a span of.
  private readonly known = new Set<number>();
  // stamps holds stamps of the block's channel, as a clock, that came with the samples
  // of other channels, or that stayed when the block's own samples expired. They tell
  // the times of other channels' samples, and claim no coverage.
  private stamps: Series[] = [];
  private stampBytes = 0;
  private _buffer: dynamic.Dynamic | null = null;
  // liveStamps holds the stamps of the live buffer when no one series of the clock
  // holds them. It grows with the buffer, so a reader that caches by series keeps its
  // cache while the buffer grows.
  private liveStamps: { of: Series; stamps: Series } | null = null;
  /** Settles when the fetch that fills the block lands. */
  pending: Promise<void> | null = null;

  constructor(
    readonly channel: channel.Key,
    readonly tile: number,
    private readonly now: () => TimeStamp = () => TimeStamp.now(),
    level: number = RAW_LEVEL,
  ) {
    this.range = grid.tileRange({ level, tile });
    this.coveredStart = this.range.start;
    this.coveredEnd = this.range.start;
  }

  /** The channel's live buffer while a stream writes into the block. */
  get buffer(): dynamic.Dynamic | null {
    return this._buffer;
  }

  set buffer(buffer: dynamic.Dynamic | null) {
    this._buffer = buffer;
    this.liveStamps = null;
  }

  /** The fetched series of every clock, in time order. */
  get fetched(): readonly Series[] {
    if (this._fetched.size <= 1)
      return this._fetched.values().next().value ?? NO_SERIES;
    return [...this._fetched.values()].flat().sort(byStart);
  }

  /** @returns the fetched series of the clock, in time order. */
  fetchedOf(clock: number): readonly Series[] {
    return this._fetched.get(clock) ?? NO_SERIES;
  }

  /** The clock of the block's newest series, or undefined when it holds none. */
  get newestClock(): number | undefined {
    const live = this.buffer?.leadingBuffer?.clock;
    if (live != null && live !== 0) return live;
    let newest: Series | undefined;
    this._fetched.forEach((list) => {
      const last = list.at(-1);
      if (last == null || last.clock === 0) return;
      if (newest == null || last.timeRange.end.after(newest.timeRange.end))
        newest = last;
    });
    return newest?.clock;
  }

  /** The clocks the block holds a series of or covered a span of. */
  get clocks(): IterableIterator<number> {
    const live = this.buffer?.leadingBuffer?.clock;
    if (live != null) this.known.add(live);
    return this.known.values();
  }

  /** True when the block holds a sample. */
  get counted(): boolean {
    if ((this.buffer?.leadingBuffer?.length ?? 0) > 0) return true;
    for (const series of this._fetched.values())
      if (series.some((s) => s.length > 0)) return true;
    return false;
  }

  get bytes(): number {
    const live = this.buffer?.leadingBuffer?.byteCapacity.valueOf() ?? 0;
    let bytes = live + (this.liveStamps?.stamps.byteCapacity.valueOf() ?? 0);
    bytes += this.stampBytes;
    for (const series of this._fetched.values()) bytes += sumBytes(series);
    return bytes;
  }

  /** True while a join writes the stream's samples into the block. */
  get joined(): boolean {
    return this.buffer != null;
  }

  get held(): boolean {
    return this.pins > 0 || this.buffer != null || this.pending != null;
  }

  /**
   * @returns true when fetched samples cover the part of tr inside the block. A joined
   * block covers every span from coveredStart, since the stream delivers its samples.
   */
  covers(tr: TimeRange): boolean {
    if (TimeStamp.max(tr.start, this.range.start).before(this.coveredStart))
      return false;
    return (
      this.joined || TimeStamp.min(tr.end, this.range.end).beforeEq(this.coveredEnd)
    );
  }

  /**
   * Drops the fetched series of the clock whose span ends at or before start, and moves
   * coveredStart to start.
   */
  trim(clock: number, start: TimeStamp): void {
    const kept = this.fetchedOf(clock).filter(
      (s) => s.timeRange.isZero || s.timeRange.end.after(start),
    );
    if (kept.length > 0) this._fetched.set(clock, kept);
    else this._fetched.delete(clock);
    this.coveredStart = TimeStamp.max(this.coveredStart, start);
  }

  /**
   * Drops the stamps that came with other channels' samples, from the oldest, while
   * they end before start.
   */
  trimStamps(start: TimeStamp): void {
    const at = start.valueOf();
    const { stamps } = this;
    let n = 0;
    while (n < stamps.length && BigInt(stamps[n].data[stamps[n].length - 1]) < at) n++;
    if (n === 0) return;
    this.stampBytes -= sumBytes(stamps.slice(0, n));
    this.stamps = stamps.slice(n);
  }

  /**
   * Splits the fetched series of the clock that holds the alignment, in a span that
   * holds at, in two views of its samples, so that the second starts at the alignment.
   * @param clock - The clock whose series the alignment is in.
   * @param alignment - The Core alignment of the first sample of the second view.
   * @param at - The time of the sample at the alignment.
   */
  split(clock: number, alignment: bigint, at: TimeStamp): void {
    const series = this._fetched.get(clock);
    if (series == null) return;
    const i = series.findIndex(
      (s) =>
        s.alignment < alignment &&
        alignment < s.alignmentBounds.upper &&
        domainOf(s.alignment) === domainOf(alignment) &&
        s.timeRange.start.before(at) &&
        !s.timeRange.end.before(at),
    );
    if (i === -1) return;
    const s = series[i];
    const k = Number(alignment - s.alignment);
    const { start, end } = s.timeRange;
    series.splice(
      i,
      1,
      derive(s.sub(0, k), { timeRange: new TimeRange(start, at) }),
      derive(s.sub(k), { timeRange: new TimeRange(at, end) }),
    );
  }

  /**
   * Moves the coverage to at least end and seals the block. Call it only when the
   * channel's samples reach end.
   * @param through - The piece that reaches end.
   */
  extend(end: TimeStamp, through?: Series): void {
    if (this.coveredEnd.equals(this.range.start)) this.fetchedAt = this.now();
    this.coveredEnd = TimeStamp.max(this.coveredEnd, end);
    if (through != null) this.known.add(through.clock);
    this.sealed = true;
  }

  /**
   * Drops the fetched samples, so reads fetch the block again. Every stamp of a stored
   * clock stays, since the Core never changes one and other channels' samples can need
   * it. On the clock of a calculation only those that came with such samples stay.
   * @returns true if the block held fetched samples or coverage.
   */
  expire(): boolean {
    if (this._fetched.size === 0 && this.coveredEnd.equals(this.range.start))
      return false;
    const stamps = channel.isCalculationClock(this.channel)
      ? []
      : this.fetchedOf(this.channel);
    this._fetched.clear();
    stamps.forEach((s) => this.addStamps(s));
    this.known.clear();
    this.coveredStart = this.range.start;
    this.coveredEnd = this.range.start;
    this.sealed = false;
    return true;
  }

  /**
   * Drops the samples from at on, and moves the coverage end back to at, so reads fetch
   * the block again from there.
   * @param at - The time of the first sample to drop. Kept samples are before it.
   * @param stampsOf - Returns the stamps of a series, or undefined when unknown.
   * @returns false, leaving the block alone, when a series that spans at has no known
   * stamps.
   */
  truncate(at: TimeStamp, stampsOf: (s: Series) => Series | undefined): boolean {
    const next = new Map<number, Series[]>();
    for (const [clock, series] of this._fetched) {
      const kept: Series[] = [];
      for (const s of series) {
        if (!s.timeRange.isZero && !s.timeRange.end.after(at)) {
          kept.push(s);
          continue;
        }
        if (!s.timeRange.isZero && !s.timeRange.start.before(at)) continue;
        const stamps = stampsOf(s);
        if (stamps == null) return false;
        const count = search(stamps, at.valueOf());
        if (count === 0) continue;
        const { start } = s.timeRange;
        kept.push(derive(s.sub(0, count), { timeRange: new TimeRange(start, at) }));
      }
      next.set(clock, kept);
    }
    next.forEach((kept, clock) => {
      if (kept.length > 0) this._fetched.set(clock, kept);
      else this._fetched.delete(clock);
    });
    this.coveredEnd = at;
    this.sealed = false;
    return true;
  }

  /**
   * Adds the series of a fetch from coveredEnd. Samples the block already holds win.
   * The fetch's series of the block's own channel replace the stamps that came with
   * other channels' samples and that they hold.
   * @param series - The fetch's series, in Core alignment.
   * @param coveredEnd - The end of the span the fetch answers for.
   * @param clocks - The clocks the fetch covered, with samples or without.
   */
  fill(series: Series[], coveredEnd: TimeStamp, clocks: Iterable<number> = []): void {
    if (this.coveredEnd.equals(this.range.start)) this.fetchedAt = this.now();
    series.forEach((s) => this.insert(s));
    for (const clock of clocks) this.known.add(clock);
    this.coveredEnd = coveredEnd;
    const own = series.filter((s) => s.clock === this.channel);
    if (own.length === 0 || this.stamps.length === 0) return;
    const kept = this.stamps.filter((t) => !own.some((s) => holds(s, t)));
    if (kept.length === this.stamps.length) return;
    this.stamps = kept;
    this.stampBytes = sumBytes(kept);
  }

  /**
   * Adds stamps of the block's channel, as a clock, that came with other channels'
   * samples. Stamps the block already holds win.
   */
  addStamps(stamps: Series): void {
    if (stamps.length === 0) return;
    // A slice of a read's stamps keeps the time range of the whole read.
    stamps = withStamps(stamps, stamps);
    const own = this.fetchedOf(this.channel);
    const live = this.buffer?.leadingBuffer;
    const held = (s: Series): boolean => holds(s, stamps);
    if (own.some(held) || (live != null && held(live))) return;
    if (follows(this.stamps, stamps)) {
      this.stamps.push(stamps);
      this.stampBytes += stamps.byteCapacity.valueOf();
      return;
    }
    this.stamps = insertInto(this.stamps, stamps);
    this.stampBytes = sumBytes(this.stamps);
  }

  /**
   * @returns the alignment after the samples of the piece's space that the block holds
   * with no gap from the alignment from, across series, or from when it holds none.
   * @param p - The piece.
   * @param from - The alignment the held samples start at or before.
   */
  heldTo(p: Series, from: bigint): bigint {
    const spans = this.fetchedOf(p.clock).map((s) => ({ s, span: s.timeRange }));
    const live = this.buffer?.leadingBuffer;
    const range = this.buffer?.dataTimeRange;
    if (live != null && range != null && live.length > 0 && live.clock === p.clock)
      spans.push({ s: live, span: range });
    let upper = from;
    // The series of one space are in alignment order, so the held samples chain.
    for (const { s, span } of spans)
      if (
        domainOf(s.alignment) === domainOf(p.alignment) &&
        s.alignment <= upper &&
        (p.timeRange.isZero || span.isZero || span.end.after(p.timeRange.start))
      ) {
        const { upper: hi } = s.alignmentBounds;
        if (hi > upper) upper = hi;
      }
    return upper;
  }

  /**
   * @returns the samples of the piece that the block does not hold yet: those after
   * the samples of the piece's space that the block holds with no gap from the piece's
   * start, across series. Their time range spans their own stamps.
   * @param p - The piece.
   * @param stamps - The stamps of the piece, at its alignment and with its length.
   */
  unheld(p: Series, stamps: Series): Series {
    const held = Number(this.heldTo(p, p.alignment) - p.alignment);
    if (held <= 0) return p;
    if (held >= p.length) return p.sub(0, 0);
    return derive(p.sub(held), {
      timeRange: new TimeRange(
        BigInt(stamps.data[held]),
        BigInt(stamps.data[stamps.length - 1]) + 1n,
      ),
    });
  }

  /**
   * @returns the series whose samples overlap tr in time order, the stream's buffer
   * last. The buffer's span ends at its last stamped write, not at its open end.
   * @param stampBlock - Returns the stamp block of a clock with the same tile. When
   * given, each series ends at the end of tr, by the stamps of its own clock.
   */
  seriesIn(tr: TimeRange, stampBlock?: (clock: number) => Raw | undefined): Series[] {
    const spans = this.fetched.map((s) => ({ s, span: s.timeRange }));
    const live = this.buffer?.leadingBuffer;
    const range = this.buffer?.dataTimeRange;
    if (live != null && range != null && live.length > 0)
      spans.push({ s: live, span: range });
    return spans
      .filter(({ span }) => span.overlapsWith(tr))
      .flatMap(({ s, span }) => {
        if (stampBlock == null || !span.end.after(tr.end)) return [s];
        const stamps = s.clock === this.channel ? s : stampBlock(s.clock)?.stampsOf(s);
        if (stamps == null) return [s];
        const count = Math.min(search(stamps, tr.end.valueOf()), s.length);
        if (count <= 0) return [];
        const { start } = s.timeRange;
        return [derive(s.sub(0, count), { timeRange: new TimeRange(start, tr.end) })];
      });
  }

  // Returns the series of stamps that can hold the series' stamps. The list is in time
  // order, and a number's series that repeats it start after the ones before, so the
  // search stops at the first series of the number that ends before the series.
  private stampsNear(s: Series): Series[] {
    const list = this.stamps;
    let hi = list.length;
    if (!s.timeRange.isZero) {
      const end = s.timeRange.end.valueOf();
      let lo = 0;
      while (lo < hi) {
        const mid = (lo + hi) >>> 1;
        if (list[mid].timeRange.start.valueOf() < end) lo = mid + 1;
        else hi = mid;
      }
    }
    const near: Series[] = [];
    const domain = domainOf(s.alignment);
    for (let i = hi - 1; i >= 0; i--) {
      const t = list[i];
      if (domainOf(t.alignment) !== domain) continue;
      if (t.alignmentBounds.upper <= s.alignment) break;
      near.push(t);
    }
    return near;
  }

  /**
   * @returns the stamps of the block's channel at the Core alignments of the series, in
   * its space, or undefined when the block does not hold each of them. Call it only on
   * a block of the series' clock.
   */
  stampsOf(s: Series): Series | undefined {
    const live = this.buffer?.leadingBuffer;
    const own = this.fetchedOf(this.channel);
    const from = s.alignment;
    const to = from + BigInt(s.length);
    const sources = [...own, ...this.stampsNear(s)];
    if (live != null) sources.push(live);
    const inSpace = sources
      .filter(
        (t) =>
          t.length > 0 &&
          domainOf(t.alignment) === domainOf(from) &&
          t.alignment < to &&
          t.alignmentBounds.upper > from &&
          meets(t.timeRange, s.timeRange),
      )
      .sort(byAlignment);
    const parts: Series[] = [];
    let at = from;
    for (const t of inSpace) {
      const lo = t.alignment;
      if (lo > at) break;
      const hi = t.alignmentBounds.upper;
      if (hi <= at) continue;
      const end = hi < to ? hi : to;
      parts.push(t.sub(Number(at - lo), Number(end - lo)));
      at = end;
      if (at === to) break;
    }
    if (at !== to) return undefined;
    if (parts.length === 1) return parts[0];
    const data = new BigInt64Array(s.length);
    let i = 0;
    for (const p of parts) {
      data.set(p.data as BigInt64Array, i);
      i += p.length;
    }
    return new Series({
      data,
      dataType: DataType.TIMESTAMP,
      timeRange: s.timeRange,
      alignment: s.alignment,
      clock: this.channel,
    });
  }

  /**
   * @param s - A series of the block's channel.
   * @param clock - The block of the series' clock in the same tile.
   * @returns the stamps of the series' samples, or undefined when the clock block does
   * not hold a stamp of each sample. The stamps of the live buffer stay one series
   * while the buffer grows.
   */
  timeOf(s: Series, clock: Raw): Series | undefined {
    // A variable-length buffer counts its capacity in bytes, not samples.
    if (s !== this.buffer?.leadingBuffer || s.dataType.isVariable)
      return clock.stampsOf(s);
    if (this.liveStamps?.of !== s) {
      this.liveStamps = null;
      const all = clock.stampsOf(s);
      if (all == null || clock.owns(all)) return all;
      const stamps = Series.alloc({
        capacity: s.capacity,
        dataType: DataType.TIMESTAMP,
        timeRange: s.timeRange,
        alignment: s.alignment,
        clock: clock.channel,
      });
      stamps.write(all);
      this.liveStamps = { of: s, stamps };
      return stamps;
    }
    const { stamps } = this.liveStamps;
    if (stamps.length < s.length) {
      const rest = clock.stampsOf(s.sub(stamps.length));
      if (rest == null) return undefined;
      stamps.write(rest);
    }
    return stamps;
  }

  // Returns true when s is one of the series the block holds of its own channel.
  private owns(s: Series): boolean {
    return s === this.buffer?.leadingBuffer || this.fetchedOf(this.channel).includes(s);
  }

  // Adds the series to the alignment space of its clock and number.
  private insert(series: Series): void {
    this.known.add(series.clock);
    this._fetched.set(
      series.clock,
      insertInto(this._fetched.get(series.clock) ?? [], series),
    );
  }
}

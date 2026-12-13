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

import type { channel } from "@/channel";
import { UnexpectedError } from "@/errors";
import type { dynamic } from "@/framer/cache/dynamic";
import { grid } from "@/framer/cache/grid";
import { insertion } from "@/framer/cache/insertion";

/** The grid level of raw blocks: 2^16 milliseconds, about 65.5 seconds. */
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

/** @returns the tile of the raw block that holds the timestamp. */
export const rawTile = (ts: TimeStamp): number => grid.tileAt(ts, RAW_LEVEL);

/** @returns the store key of the channel's raw block at the tile. */
export const rawKey = (ch: channel.Key, tile: number): string => `${ch}/raw/${tile}`;

const OFFSET_MASK = (1n << 32n) - 1n;

/** @returns the alignment of the sample at the offset of the domain. */
export const alignmentOf = (domain: number | bigint, offset: number): bigint =>
  (BigInt(domain) << 32n) | BigInt(offset);

/** @returns the domain of the alignment: a Core domain, or a raw block tile. */
export const domainOf = (alignment: bigint): bigint => alignment >> 32n;

/** @returns the sample offset of the alignment in its domain. */
export const offsetOf = (alignment: bigint): number => Number(alignment & OFFSET_MASK);

const derive = (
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
  });

/** A series in block alignment, with its stretch: the domain of its Core alignment. */
export interface Placed {
  series: Series;
  stretch: bigint;
}

// A run of index samples with consecutive Core alignments.
interface Segment {
  start: bigint;
  end: bigint;
  offset: number;
}

/**
 * Sets block alignment on a fetch's series of one channel and one clock in one block.
 * Block alignment is (tile << 32) | offset, where offset counts the clock's stamps from
 * the block start.
 * @param tile - The raw block the series are in.
 * @param base - The clock's stamps in the block before the fetch's start.
 * @param timestamps - The fetch's stamps of the clock in the block, in time order.
 * @param series - The fetch's series of the channel on the clock in the block.
 * @returns the non-empty series, with block alignment.
 * @throws {UnexpectedError} if a series has no index samples with its Core alignment.
 */
export const align = (
  tile: number,
  base: number,
  timestamps: Series[],
  series: Series[],
): Placed[] => {
  const segments: Segment[] = [];
  let offset = base;
  for (const s of timestamps) {
    const last = segments.at(-1);
    const end = s.alignment + BigInt(s.length);
    if (last?.end === s.alignment) last.end = end;
    else segments.push({ start: s.alignment, end, offset });
    offset += s.length;
  }
  // A repeated Core number starts a new space, so a series below the part of the
  // cursor's segment already taken pairs with a later segment.
  let cursor = 0;
  let taken: bigint | null = null;
  return series
    .filter((s) => s.length > 0)
    .map((s) => {
      const { lower, upper } = s.alignmentBounds;
      let g = cursor;
      while (
        g < segments.length &&
        (lower < segments[g].start ||
          segments[g].end < upper ||
          (g === cursor && taken != null && lower < taken))
      )
        g++;
      if (g === segments.length)
        throw new UnexpectedError(
          `no index samples share alignment ${lower} in raw block ${tile}`,
        );
      cursor = g;
      taken = upper;
      const seg = segments[g];
      return {
        series: derive(s, {
          alignment: alignmentOf(tile, seg.offset + Number(lower - seg.start)),
        }),
        stretch: domainOf(s.alignment),
      };
    });
};

/**
 * @returns the position of the first sample of the timestamp series at or after t,
 * searching from lo.
 */
export const search = (s: Series, t: bigint, lo = 0): number =>
  lo + array.partitionPoint(s.length - lo, (i) => BigInt(s.data[lo + i]) >= t);

/** @returns the number of samples of the timestamp series stamped before ts. */
export const countBefore = (timestamps: Series[], ts: TimeStamp): number =>
  timestamps.reduce((count, s) => count + search(s, ts.valueOf()), 0);

/** The stamps of a clock and samples of one channel that a fetch read in one block. */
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
 * Splits a fetch's series of one channel at raw block edges, and cuts the time range of
 * each part to its block. A series cut in two copies its samples, so a block never
 * holds the buffer of samples another block holds. Samples with no index sample of the
 * same Core alignment stay out, as when the Core commits a channel before its index.
 * @param timestamps - The fetch's stamps of the series' clock, in time order.
 * @param series - The fetch's series of the channel on the clock, in time order.
 * @returns the part of each raw block that holds index samples, by block tile, in
 * block order.
 */
export const split = (timestamps: Series[], series: Series[]): Map<number, Part> => {
  const parts = new Map<number, Part>();
  // edges holds the stamps of each part and their Core alignment bounds, in order.
  const edges: Array<{
    part: Part;
    range: TimeRange;
    stamps: Series;
    lower: bigint;
    upper: bigint;
  }> = [];
  for (const ts of timestamps)
    for (let lo = 0; lo < ts.length;) {
      const tile = rawTile(new TimeStamp(ts.data[lo]));
      const range = grid.tileRange({ level: RAW_LEVEL, tile });
      const hi = search(ts, range.end.valueOf(), lo);
      const part = map.getOrInsert(parts, tile, () => ({
        timestamps: [],
        series: [],
        newestEnd: null,
      }));
      const stamps = cut(ts.slice(lo, hi), range);
      part.timestamps.push(stamps);
      const lower = ts.alignment + BigInt(lo);
      edges.push({ part, range, stamps, lower, upper: lower + BigInt(hi - lo) });
      lo = hi;
    }
  // A series takes the edges from the cursor on that its Core alignments overlap. A
  // repeated Core number starts a new space, so a series below the part of the cursor's
  // edge already taken, or an edge below the one before it, starts a later run.
  let e = 0;
  let taken: bigint | null = null;
  for (const s of series) {
    const { lower, upper } = s.alignmentBounds;
    let i = e;
    while (
      i < edges.length &&
      (edges[i].upper <= lower ||
        upper <= edges[i].lower ||
        (i === e && taken != null && lower < taken))
    )
      i++;
    for (let prev: bigint | null = null; i < edges.length; i++) {
      const edge = edges[i];
      if (upper <= edge.lower || (prev != null && edge.lower < prev)) break;
      const from = edge.lower > lower ? edge.lower : lower;
      const to = edge.upper < upper ? edge.upper : upper;
      edge.part.series.push(
        cut(s.slice(Number(from - lower), Number(to - lower)), edge.range),
      );
      edge.part.newestEnd = new TimeStamp(
        BigInt(edge.stamps.data[Number(to - 1n - edge.lower)]) + 1n,
      );
      prev = edge.upper;
      e = i;
      taken = to;
    }
  }
  return parts;
};

const sumBytes = (series: Series[]): number =>
  math.sum(series.map((s) => s.byteCapacity.valueOf()));

const NO_SERIES: readonly Series[] = [];

// The offset at which the samples of a clock start a stretch.
interface Mark {
  offset: number;
  stretch: bigint;
}

// Returns the stretch of the sample at the offset.
const stretchAt = (marks: Mark[], offset: number): bigint | undefined =>
  marks.findLast((m) => m.offset <= offset)?.stretch;

const byStart = (a: Series, b: Series): number => {
  const x = a.timeRange.start.valueOf();
  const y = b.timeRange.start.valueOf();
  if (x !== y) return x < y ? -1 : 1;
  return a.clock - b.clock;
};

const NO_COUNTS: ReadonlyMap<number, number> = new Map();

/**
 * One channel's raw samples over one level 16 tile of the grid, in block alignment.
 * Fetched series cover the block from its start. While a join writes the stream into
 * the block, the stream's buffer holds the samples after them.
 */
export class Raw implements Block {
  readonly range: TimeRange;
  fetchedAt = TimeStamp.ZERO;
  sealed = false;
  pins = 0;
  /** Fetched samples cover [coveredStart, coveredEnd). */
  coveredStart: TimeStamp;
  coveredEnd: TimeStamp;
  // fetched holds the fetched series of each clock in alignment order, with no overlap.
  // Each clock has an alignment space of its own.
  private readonly _fetched = new Map<number, Series[]>();
  // counts holds the stamps of each clock in [range.start, coveredEnd), with an entry
  // for every clock the block holds a series or a count of.
  private readonly counts = new Map<number, number>();
  // marks holds the offsets at which each clock's stretches start, in offset order.
  // Each write marks the offsets it covers, so a cut keeps its samples' stretches.
  private readonly marks = new Map<number, Mark[]>();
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
  ) {
    this.range = grid.tileRange({ level: RAW_LEVEL, tile });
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

  /** @returns the fetched series of the clock, in alignment order. */
  fetchedOf(clock: number): readonly Series[] {
    return this._fetched.get(clock) ?? NO_SERIES;
  }

  /** The clocks the block holds a series or a stamp count of. */
  get clocks(): IterableIterator<number> {
    return this.counts.keys();
  }

  /** @returns the stamps of the clock in [range.start, coveredEnd). */
  count(clock: number): number {
    return this.counts.get(clock) ?? 0;
  }

  /** True when the coverage holds a stamp of any clock. */
  get counted(): boolean {
    for (const c of this.counts.values()) if (c > 0) return true;
    return false;
  }

  get bytes(): number {
    const live = this.buffer?.leadingBuffer?.byteCapacity.valueOf() ?? 0;
    let bytes = live + (this.liveStamps?.stamps.byteCapacity.valueOf() ?? 0);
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
   * Drops the fetched series of the clock that end at or before the alignment, and
   * moves coveredStart to start. Alignments and counts stay the same.
   * @param clock - The clock whose series the alignment is in.
   * @param alignment - The block alignment of the first sample to keep.
   * @param start - The time of the sample at the alignment.
   */
  trim(clock: number, alignment: bigint, start: TimeStamp): void {
    const kept = this.fetchedOf(clock).filter(
      (s) => s.alignmentBounds.upper > alignment,
    );
    if (kept.length > 0) this._fetched.set(clock, kept);
    else this._fetched.delete(clock);
    this.coveredStart = TimeStamp.max(this.coveredStart, start);
  }

  /**
   * Splits the fetched series of the clock that holds the alignment in two views of its
   * samples, so that the second starts at the alignment.
   * @param clock - The clock whose series the alignment is in.
   * @param alignment - The block alignment of the first sample of the second view.
   * @param at - The time of the sample at the alignment.
   */
  split(clock: number, alignment: bigint, at: TimeStamp): void {
    const series = this._fetched.get(clock);
    if (series == null) return;
    const i = series.findIndex(
      (s) => s.alignment < alignment && alignment < s.alignmentBounds.upper,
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
   * @param through - The piece that reaches end. The count of its clock becomes the
   * block offset after its last sample.
   */
  extend(end: TimeStamp, through?: Series): void {
    if (this.coveredEnd.equals(this.range.start)) this.fetchedAt = this.now();
    this.coveredEnd = TimeStamp.max(this.coveredEnd, end);
    if (through != null)
      this.counts.set(through.clock, offsetOf(through.alignment) + through.length);
    this.sealed = true;
  }

  /**
   * Drops the fetched samples, so reads fetch the block again.
   * @returns true if the block held fetched samples or coverage.
   */
  expire(): boolean {
    if (this._fetched.size === 0 && this.coveredEnd.equals(this.range.start))
      return false;
    this._fetched.clear();
    this.counts.clear();
    this.coveredStart = this.range.start;
    this.coveredEnd = this.range.start;
    this.sealed = false;
    return true;
  }

  /**
   * Drops the samples from at on, and moves the coverage end back to at, so reads fetch
   * the block again from there.
   * @param at - The time of the first sample to drop. Kept samples are before it.
   * @param offsets - The block offset of the first stamp at or after at, of every clock
   * of the block. The count of each clock becomes its offset.
   */
  truncate(at: TimeStamp, offsets: ReadonlyMap<number, number>): void {
    offsets.forEach((offset, clock) => {
      const alignment = alignmentOf(this.tile, offset);
      this.split(clock, alignment, at);
      const kept = (this._fetched.get(clock) ?? []).filter(
        (s) => s.alignment < alignment,
      );
      const newest = kept.at(-1);
      if (newest?.timeRange.end.after(at) === true)
        kept[kept.length - 1] = derive(newest, {
          timeRange: new TimeRange(newest.timeRange.start, at),
        });
      if (kept.length > 0) this._fetched.set(clock, kept);
      else this._fetched.delete(clock);
      this.counts.set(clock, offset);
    });
    this.coveredEnd = at;
    this.sealed = false;
  }

  /**
   * @returns the block offset of the first index sample stamped at or after t, or null
   * when the block's samples cannot tell it. Call it only on a block of an index
   * channel.
   */
  indexOffset(t: TimeStamp): number | null {
    if (!t.after(this.coveredStart)) return null;
    if (!this.joined && this.coveredEnd.before(t)) return null;
    const live = this.buffer?.leadingBuffer;
    const fetched = this.fetched;
    const series = (live == null ? fetched : [...fetched, live]).filter(
      (s) => s.length > 0,
    );
    const v = t.valueOf();
    const after = series.find((s) => BigInt(s.data[s.length - 1]) >= v);
    if (after != null) return offsetOf(after.alignment) + search(after, v);
    const last = series.at(-1);
    return last == null ? null : offsetOf(last.alignment) + last.length;
  }

  /**
   * Adds the series of a fetch from coveredEnd. Samples the block already holds win.
   * @param series - The fetch's series in block alignment.
   * @param coveredEnd - The end of the span the fetch answers for.
   * @param counts - The stamps of each clock in the block before coveredEnd. Clocks it
   * leaves out keep their counts.
   */
  fill(
    series: Series[],
    coveredEnd: TimeStamp,
    counts: ReadonlyMap<number, number> = NO_COUNTS,
  ): void {
    if (this.coveredEnd.equals(this.range.start)) this.fetchedAt = this.now();
    series.forEach((s) => this.insert(s));
    this.coveredEnd = coveredEnd;
    counts.forEach((count, clock) => this.counts.set(clock, count));
  }

  /**
   * @returns the series whose samples overlap tr in time order, the stream's buffer
   * last. The buffer's span ends at its last stamped write, not at its open end.
   * @param stamps - Returns the stamp block of a clock with the same tile. When given,
   * each series ends at the end of tr, by the stamps of its own clock.
   */
  seriesIn(tr: TimeRange, stamps?: (clock: number) => Raw | undefined): Series[] {
    const spans = this.fetched.map((s) => ({ s, span: s.timeRange }));
    const live = this.buffer?.leadingBuffer;
    const range = this.buffer?.dataTimeRange;
    if (live != null && range != null && live.length > 0)
      spans.push({ s: live, span: range });
    let ends: Map<number, bigint | null> | undefined;
    return spans
      .filter(({ span }) => span.overlapsWith(tr))
      .flatMap(({ s, span }) => {
        if (stamps == null || !span.end.after(tr.end)) return [s];
        ends ??= new Map();
        const end = map.getOrInsert(ends, s.clock, () => {
          const block = stamps(s.clock);
          return block == null
            ? null
            : alignmentOf(this.tile, block.offsetAt(tr.end.valueOf()));
        });
        if (end == null) return [s];
        const count = Math.min(Number(end - s.alignment), s.length);
        if (count <= 0) return [];
        const { start } = s.timeRange;
        return [derive(s.sub(0, count), { timeRange: new TimeRange(start, tr.end) })];
      });
  }

  /**
   * @returns the stamps of the block's channel at the block offsets of the series, or
   * undefined when the block does not hold each of them. Call it only on a block of the
   * series' clock.
   */
  stampsOf(s: Series): Series | undefined {
    const from = offsetOf(s.alignment);
    const to = from + s.length;
    const live = this.buffer?.leadingBuffer;
    const own = this.fetchedOf(this.channel);
    const parts: Series[] = [];
    let at = from;
    for (const t of live == null ? own : [...own, live]) {
      const lo = offsetOf(t.alignment);
      if (lo > at) break;
      const hi = lo + t.length;
      if (hi <= at) continue;
      const end = Math.min(hi, to);
      parts.push(t.sub(at - lo, end - lo));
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
        glBufferUsage: "dynamic",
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

  /** Records the stretch of the placed series' samples. */
  mark({ series: s, stretch }: Placed): void {
    if (s.length === 0) return;
    const from = offsetOf(s.alignment);
    const to = from + s.length;
    const marks = this.marks.get(s.clock) ?? [];
    const after = stretchAt(marks, to);
    const next = marks.filter((m) => m.offset < from);
    const add = (offset: number, stretch: bigint): void => {
      if (next.at(-1)?.stretch !== stretch) next.push({ offset, stretch });
    };
    add(from, stretch);
    if (after != null) add(to, after);
    marks.filter((m) => m.offset > to).forEach((m) => add(m.offset, m.stretch));
    this.marks.set(s.clock, next);
  }

  /** @returns the stretch of the series' first sample, or undefined when unknown. */
  stretchOf(s: Series): bigint | undefined {
    const marks = this.marks.get(s.clock);
    return marks == null ? undefined : stretchAt(marks, offsetOf(s.alignment));
  }

  /** @returns the block offset of the first index sample stamped at or after t. */
  offsetAt(t: bigint): number {
    const live = this.buffer?.leadingBuffer;
    const fetched = this.fetched;
    const series = live == null ? fetched : [...fetched, live];
    return series.reduce(
      (offset, s) =>
        s.length > 0 && BigInt(s.data[0]) <= t
          ? Math.max(offset, offsetOf(s.alignment) + search(s, t))
          : offset,
      0,
    );
  }

  /**
   * @returns the piece, starting where the block's newest fetched series of its clock
   * ends, or at the block's start, as a read starts a run's samples.
   */
  continued(p: Series): Series {
    const start = this.fetchedOf(p.clock).at(-1)?.timeRange.end ?? this.range.start;
    return derive(p, { timeRange: new TimeRange(start, p.timeRange.end) });
  }

  /** Ends the clock's newest fetched series at the block's end, as reads cut a run. */
  cutNewest(clock: number): void {
    const newest = this.fetchedOf(clock).at(-1);
    if (newest != null) newest.timeRange.end = this.range.end;
  }

  // Adds the series to the alignment space of its clock.
  private insert(series: Series): void {
    if (!this.counts.has(series.clock)) this.counts.set(series.clock, 0);
    const fetched = this._fetched.get(series.clock) ?? [];
    const plan = insertion.buildPlan(
      fetched.map((s) => s.alignmentBounds),
      series.alignmentBounds,
    );
    if (plan == null) return;
    const { removeBefore, removeAfter, insertInto, deleteInBetween } = plan;
    let s = series.slice(removeBefore, series.length - removeAfter);
    if (s.length === 0) return;
    // A slice keeps the untrimmed time range, which overlaps the neighbors it was
    // trimmed against.
    if (removeBefore > 0 || removeAfter > 0) {
      const { start, end } = s.timeRange;
      s = derive(s, {
        timeRange: new TimeRange(
          removeBefore > 0 ? fetched[insertInto - 1].timeRange.end : start,
          removeAfter > 0 ? fetched[insertInto + deleteInBetween].timeRange.start : end,
        ),
      });
    }
    fetched.splice(insertInto, deleteInBetween, s);
    this._fetched.set(series.clock, fetched);
  }
}

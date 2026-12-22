// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { array, type bounds, DataType, Series, TimeStamp } from "@synnaxlabs/x";

const INITIAL_SIZE = 16;

/**
 * The stamps of the writes to a channel with no index, one record per write. The Core
 * stamps a write's samples 1ns apart. The caller forgets the writes it no longer holds.
 */
export class Stamps {
  private starts: BigUint64Array;
  private lengths: Uint32Array;
  private stamps: BigInt64Array;
  private head = 0;
  private length = 0;

  constructor() {
    this.starts = new BigUint64Array(INITIAL_SIZE);
    this.lengths = new Uint32Array(INITIAL_SIZE);
    this.stamps = new BigInt64Array(INITIAL_SIZE);
  }

  /**
   * Records the write the series carries. A series with no samples or no time range
   * records nothing. A write that starts at or before a recorded one replaces the
   * records from there on.
   */
  record(series: Series): void {
    const { length, alignment: lower } = series;
    if (length === 0 || series.timeRange.isZero) return;
    while (this.length > 0 && this.startAt(this.length - 1) >= lower) this.length--;
    if (this.length === this.size) this.grow();
    const i = this.slot(this.length);
    this.starts[i] = lower;
    this.lengths[i] = length;
    this.stamps[i] = series.timeRange.start.valueOf();
    this.length++;
  }

  /** Forgets the writes whose samples all come before the alignment. */
  forget(before: bigint): void {
    while (this.length > 0) {
      const i = this.slot(0);
      if (this.starts[i] + BigInt(this.lengths[i]) > before) return;
      this.head = (this.head + 1) % this.size;
      this.length--;
    }
  }

  /** @returns the stamp of the sample at alignment, else null. */
  at(alignment: bigint): TimeStamp | null {
    const i = this.recordOf(alignment);
    return i == null
      ? null
      : new TimeStamp(this.stamps[i] + alignment - this.starts[i]);
  }

  /** @returns the stamps of the samples at the alignments, else undefined. */
  timeOf({ lower, upper }: Span): Series | undefined {
    const data = new BigInt64Array(Number(upper - lower));
    for (let at = lower; at < upper;) {
      const i = this.recordOf(at);
      if (i == null) return undefined;
      const start = this.starts[i];
      const end = start + BigInt(this.lengths[i]);
      for (; at < upper && at < end; at++)
        data[Number(at - lower)] = this.stamps[i] + at - start;
    }
    return new Series({ data, dataType: DataType.TIMESTAMP, alignment: lower });
  }

  // Returns the slot of the record that holds the sample at alignment, else null.
  private recordOf(alignment: bigint): number | null {
    const lo = array.partitionPoint(this.length, (i) => this.startAt(i) > alignment);
    if (lo === 0) return null;
    const i = this.slot(lo - 1);
    return alignment - this.starts[i] < BigInt(this.lengths[i]) ? i : null;
  }

  // Copies the records in order into arrays twice the size, from slot 0.
  private grow(): void {
    const size = this.size * 2;
    const starts = new BigUint64Array(size);
    const lengths = new Uint32Array(size);
    const stamps = new BigInt64Array(size);
    for (let i = 0; i < this.length; i++) {
      const j = this.slot(i);
      starts[i] = this.starts[j];
      lengths[i] = this.lengths[j];
      stamps[i] = this.stamps[j];
    }
    this.starts = starts;
    this.lengths = lengths;
    this.stamps = stamps;
    this.head = 0;
  }

  private get size(): number {
    return this.starts.length;
  }

  private slot(i: number): number {
    return (this.head + i) % this.size;
  }

  private startAt(i: number): bigint {
    return this.starts[this.slot(i)];
  }
}

type Span = bounds.Bounds<bigint>;

const spanOf = (s: Series): Span => s.alignmentBounds;

// Returns the position of the first of the sorted, disjoint items that ends after
// alignment.
const firstEndingAfter = <T>(
  items: T[],
  spanOfItem: (item: T) => Span,
  alignment: bigint,
): number =>
  array.partitionPoint(items.length, (i) => spanOfItem(items[i]).upper > alignment);

// Returns the spans sorted, with the ones that touch or overlap joined.
const merge = (spans: Span[]): Span[] => {
  const sorted = [...spans].sort((a, b) => (a.lower < b.lower ? -1 : 1));
  const merged: Span[] = [];
  for (const { lower, upper } of sorted) {
    const last = merged.at(-1);
    if (last == null || lower > last.upper) merged.push({ lower, upper });
    else if (upper > last.upper) last.upper = upper;
  }
  return merged;
};

// Returns true when the span overlaps one of the sorted, disjoint spans.
const overlaps = (spans: Span[], span: Span): boolean => {
  const first = spans[firstEndingAfter(spans, (s) => s, span.lower)];
  return first != null && first.lower < span.upper;
};

/**
 * Holds the index samples that time a data channel's samples. A data sample shares its
 * alignment with the index sample written with it.
 */
export class Index {
  // series is sorted by alignment, and no two series overlap.
  private series: Series[] = [];

  /**
   * Keeps each index series that overlaps one of the data spans, replacing the stamps
   * held over its alignments.
   */
  add(index: Series[], data: Span[]): void {
    const spans = merge(data);
    for (const s of index) {
      const span = spanOf(s);
      if (s.length === 0 || !overlaps(spans, span)) continue;
      const from = firstEndingAfter(this.series, spanOf, span.lower);
      let to = from;
      while (to < this.series.length && spanOf(this.series[to]).lower < span.upper)
        to++;
      const next = [s];
      if (to > from) {
        const [first, last] = [this.series[from], this.series[to - 1]];
        const before = Number(span.lower - first.alignment);
        const after = Number(span.upper - last.alignment);
        if (before > 0) next.unshift(first.sub(0, before));
        if (after < last.length) next.push(last.sub(after));
      }
      this.series.splice(from, to - from, ...next);
    }
  }

  /** @returns the stamp of the index sample at alignment, else null. */
  at(alignment: bigint): TimeStamp | null {
    const s = this.series[firstEndingAfter(this.series, spanOf, alignment)];
    const value = s?.atAlignment(alignment);
    return value == null ? null : new TimeStamp(value as bigint);
  }

  /** @returns the stamps of the index samples at the alignments, else undefined. */
  timeOf(span: Span): Series | undefined {
    const parts: Series[] = [];
    let at = span.lower;
    let i = firstEndingAfter(this.series, spanOf, at);
    for (; at < span.upper && i < this.series.length; i++) {
      const s = this.series[i];
      const { lower, upper } = spanOf(s);
      if (lower > at) return undefined;
      const end = upper < span.upper ? upper : span.upper;
      parts.push(s.sub(Number(at - lower), Number(end - lower)));
      at = end;
    }
    if (at < span.upper) return undefined;
    if (parts.length === 1) return parts[0];
    const data = new BigInt64Array(Number(span.upper - span.lower));
    let offset = 0;
    for (const p of parts) {
      data.set(p.data as BigInt64Array, offset);
      offset += p.length;
    }
    return new Series({ data, dataType: DataType.TIMESTAMP, alignment: span.lower });
  }

  /** Drops every index series that overlaps none of the data spans. */
  retain(data: Span[]): void {
    const spans = merge(data);
    this.series = this.series.filter((s) => overlaps(spans, spanOf(s)));
  }
}

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type breaker,
  type Series,
  sync,
  TimeRange,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";

import type { channel } from "@/channel";
import { UnsupportedError } from "@/errors";
import { block } from "@/framer/cache/block";
import { type Frame, heldTime } from "@/framer/frame";
import { createBreaker, isDefinitive } from "@/framer/retry";

/** One stored sample with its time, each a series of one sample spanning its stamp. */
export interface Sample {
  series: Series;
  time: Series;
  stamp: TimeStamp;
}

/** How a part of a plot retries its failed reads and reports their ends. */
export interface ReadHooks {
  breaker?: breaker.Config;
  /** Receives a read that landed. */
  landed: () => void;
  /** Receives a failed read, and whether the failure is definitive. */
  failed: (e: unknown, definitive: boolean) => void;
  /** Receives the end of a failed read's wait, after which it can start again. */
  retry: () => void;
}

export interface NeighborProps extends ReadHooks {
  key: channel.Key;
  /** Reads count stored samples of each channel in the time range. */
  read: (keys: channel.Key[], count: number, tr: TimeRange) => Promise<Frame>;
  /** True when read returns the newest samples, so the sample is the last one. */
  newest: boolean;
}

interface Held {
  tr: TimeRange;
  sample: Sample | null;
  // True once a history change named the range. It draws until it reads again.
  stale: boolean;
  // True once late samples landed nearer. It draws until it reads again.
  late: boolean;
}

/**
 * Holds the stored sample of a channel nearest one edge of a time range: the newest one
 * in it, or the oldest. A range reads once, until a history change in it.
 */
export class Neighbor {
  private held: Held | null = null;
  // The read in flight, which a history change in its range makes stale on landing, and
  // late samples in it make late. A refresh replaces a held sample for late ones.
  private reading: (Pick<Held, "tr" | "stale" | "late"> & { refresh: boolean }) | null =
    null;
  // waiting holds off reads while a failed read waits out the breaker. stopped holds
  // them off once it outlasts the breaker, and rejected once a failure is definitive.
  private failure: "waiting" | "stopped" | "rejected" | null = null;
  private generation = 0;
  private readonly notifier = new sync.Notifier();
  private readonly breaker: breaker.Breaker;

  constructor(private readonly props: NeighborProps) {
    this.breaker = createBreaker(this.notifier, props.breaker);
  }

  /** True while a read of the range is in flight, other than for late samples. */
  get pending(): boolean {
    return this.reading?.refresh === false;
  }

  /**
   * Reads the range unless it is held and fresh, it is being read, or reads are held
   * off.
   * @param tr - The range, or null for none.
   */
  update(tr: TimeRange | null): void {
    if (tr == null || this.failure != null) return;
    if (this.reading?.tr.equals(tr) === true) return;
    const { held } = this;
    const same = held?.tr.equals(tr) === true;
    if (same && !held.stale && !held.late) return;
    void this.read(tr, same && !held.stale);
  }

  /**
   * @returns the held sample when it is also the nearest one of tr: it lies in tr, and
   * tr reaches no further past it than the range it came from. A sample of an earlier
   * range stands in this way until tr lands.
   */
  sampleIn(tr: TimeRange | null): Sample | undefined {
    if (tr == null || this.held?.sample == null) return undefined;
    const { sample, tr: from } = this.held;
    const further = this.props.newest
      ? tr.end.after(from.end)
      : tr.start.before(from.start);
    return !further && tr.contains(sample.stamp) ? sample : undefined;
  }

  /** Marks the held sample and the read in flight stale where tr overlaps them. */
  invalidate(tr: TimeRange): void {
    if (this.held?.tr.overlapsWith(tr) === true) this.held.stale = true;
    if (this.reading?.tr.overlapsWith(tr) === true) this.reading.stale = true;
  }

  /** Lets the range read again when late samples in tr can be nearer. */
  outdate(tr: TimeRange): void {
    if (this.reading?.tr.overlapsWith(tr) === true) this.reading.late = true;
    if (this.held?.tr.overlapsWith(tr) !== true) return;
    const stamp = this.held.sample?.stamp;
    const nearer =
      stamp == null ||
      (this.props.newest ? tr.end.after(stamp) : tr.start.before(stamp));
    if (nearer) this.held.late = true;
  }

  /** Lets a range that a definitive failure stopped read again. */
  reset(): void {
    if (this.failure === "rejected") this.failure = null;
  }

  close(): void {
    this.generation++;
    this.reading = null;
    this.notifier.notify();
  }

  private async read(tr: TimeRange, refresh: boolean): Promise<void> {
    const generation = ++this.generation;
    const reading = { tr, stale: false, late: false, refresh };
    this.reading = reading;
    try {
      const frame = await this.props.read([this.props.key], 1, tr);
      if (generation !== this.generation) return;
      const { stale, late } = reading;
      this.held = { tr, sample: this.pick(frame), stale, late };
      this.reading = null;
      this.breaker.reset();
      this.props.landed();
    } catch (e) {
      if (generation !== this.generation) return;
      this.reading = null;
      // The Core stores no samples for a calculation over virtual channels.
      if (UnsupportedError.matches(e)) {
        this.held = { tr, sample: null, stale: false, late: false };
        this.props.landed();
        return;
      }
      const definitive = isDefinitive(e);
      this.failure = definitive ? "rejected" : "waiting";
      this.props.failed(e, definitive);
      if (definitive) return;
      const retry = await this.breaker.wait();
      if (generation !== this.generation) return;
      this.failure = retry ? null : "stopped";
      if (retry) this.props.retry();
    }
  }

  // Returns the newest or oldest sample the frame holds for the channel, or null when
  // it holds none or no time for it.
  private pick(frame: Frame): Sample | null {
    const { series } = frame.get(this.props.key);
    const s = this.props.newest
      ? series.findLast((s) => s.length > 0)
      : series.find((s) => s.length > 0);
    if (s == null) return null;
    const time = heldTime(frame, s);
    if (time == null) return null;
    const i = this.props.newest ? s.length - 1 : 0;
    const stamp = new TimeStamp(time.at(i) as bigint);
    const span = new TimeRange(stamp, stamp.add(TimeSpan.nanoseconds(1)));
    return {
      series: block.derive(s.sub(i, i + 1), { timeRange: span }),
      time: block.derive(time.sub(i, i + 1), { timeRange: span }),
      stamp,
    };
  }
}

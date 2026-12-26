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
  DataType,
  deep,
  type destructor,
  MultiSeries,
  Series,
  sync,
  TimeRange,
  TimeSpan,
  TimeStamp,
  type Window,
} from "@synnaxlabs/x";

import type { channel } from "@/channel";
import { NotFoundError, UnsupportedError, ValidationError } from "@/errors";
import type { ChannelRetriever } from "@/framer/adapter";
import type { reader } from "@/framer/cache/reader";
import { spans as cacheSpans } from "@/framer/cache/spans";
import { LOADING, NO_HISTORY, READ_FAILED, SUCCESS } from "@/framer/cache/status";
import type { store as cacheStore } from "@/framer/cache/store";
import type { streamer as cacheStreamer } from "@/framer/cache/streamer";
import { type Frame, heldTime } from "@/framer/frame";
import { createBreaker, isDefinitive } from "@/framer/retry";
import type { PointsLimit, Snapshot } from "@/framer/subscription";
import { status } from "@/status";

export interface Props {
  /** Reports the history changes that make the points out of date. */
  store: cacheStore.Store;
  streamer: cacheStreamer.Multiplexed;
  /** Reads reduced ranges. */
  reduced: reader.Reduced;
  /** Reads the newest count stored samples of each channel in the time range. */
  readLatest: (keys: channel.Key[], count: number, tr: TimeRange) => Promise<Frame>;
  retrieveChannels: ChannelRetriever;
  now: () => TimeStamp;
  /** Retry behavior for failed reads. */
  breaker?: breaker.Config;
}

// The groups that a read asks for in each span. The Core groups by the number of
// samples, so one group for each span would leave some spans with none.
const GROUPS_PER_SPAN = 2;
// A dynamic window reads this part of its span more, so it starts full when the newest
// sample is a little old.
const SLACK = 10;
// The longest wait of one timer.
const MAX_WAIT = TimeSpan.hours(1);

const merge = (a: TimeRange | null, b: TimeRange): TimeRange =>
  a == null ? b : TimeRange.merge(a, b);

// Returns the series with its stamps. A series that came with no time spreads over its
// time range, or sits at now when it has none, as the Core stamps a write.
const timed = (
  series: Series,
  time: Series | undefined,
  now: () => TimeStamp,
): cacheSpans.Timed => {
  if (time != null) return { series, time };
  const { length, timeRange } = series;
  const { start, end } = timeRange.isZero ? now().spanRange(1) : timeRange;
  const [from, span] = [start.valueOf(), end.valueOf() - start.valueOf()];
  const data = new BigInt64Array(length);
  for (let i = 0; i < length; i++) data[i] = from + (span * BigInt(i)) / BigInt(length);
  return { series, time: new Series({ data, dataType: DataType.TIMESTAMP }) };
};

/**
 * Serves one channel under a points limit. It streams first and then reads the window
 * reduced, so no sample falls between the two. It keeps no raw sample.
 */
export class Points {
  private spans: cacheSpans.Spans;
  private demand: cacheStreamer.Demand | null = null;
  // found is true once the channel is found, and readable while the Core stores it.
  private found = false;
  private readable = true;
  // due is what to read next: a range, or the window as it is when the read starts.
  private due: TimeRange | "window" | null = "window";
  // late is the range to read again once it commits, since a sample written before the
  // stream's ack can commit after the read.
  private late: TimeRange | null = null;
  // readFrom is the start of the oldest span read.
  private readFrom = TimeStamp.MAX;
  // landed is true once the first read of the request ended. Until then, previous
  // serves the points of the request before it.
  private landed = false;
  private previous: Snapshot | null = null;
  private failure: status.Status | null = null;
  private pumping = false;
  private abort = new AbortController();
  // woken ends the wait for late to commit, and closed the wait of the breaker.
  private woken = new sync.Notifier();
  private closed = new sync.Notifier();
  private readonly stopInvalidations: destructor.Destructor;
  private readonly statuses = {
    loading: status.create(LOADING),
    success: status.create(SUCCESS),
  };
  // snapshot is the value last served, or null after a change.
  private snapshot: Snapshot | null = null;

  constructor(
    private readonly props: Props,
    readonly key: channel.Key,
    private window: Window,
    private limit: PointsLimit,
    private readonly notify: () => void,
  ) {
    this.spans = this.createSpans();
    // The store also reports the frames that the stream missed, and every channel once
    // a dropped stream opens again.
    this.stopInvalidations = props.store.onInvalidate((ch, tr) => {
      if (ch == null) this.read("window");
      else if (ch === key) this.read(tr);
    });
    this.stream();
    void this.pump();
  }

  /** Replaces the window and limit. The points held serve until the new ones land. */
  update(window: Window, limit: PointsLimit): void {
    if (deep.equal(window, this.window) && deep.equal(limit, this.limit)) return;
    if (this.landed) this.previous = this.value();
    this.stop();
    [this.window, this.limit] = [window, limit];
    this.spans = this.createSpans();
    [this.due, this.late] = ["window", null];
    this.readFrom = TimeStamp.MAX;
    this.landed = false;
    this.failure = null;
    this.abort = new AbortController();
    [this.woken, this.closed] = [new sync.Notifier(), new sync.Notifier()];
    this.stream();
    void this.pump();
    this.changed();
  }

  /**
   * @returns the points of the window. The snapshot stays the same object until its
   * points or status change.
   */
  value(): Snapshot {
    const status = this.status();
    if (this.snapshot?.status === status) return this.snapshot;
    if (!this.landed && this.previous != null)
      this.snapshot = { ...this.previous, status };
    else {
      const { series, time } = this.spans.points();
      const empty = series.length === 0;
      this.snapshot = {
        series: new MultiSeries(empty ? [] : [series]),
        time: new MultiSeries(empty ? [] : [time]),
        status,
        end: this.spans.end ?? undefined,
      };
    }
    return this.snapshot;
  }

  /** Releases the channel's stream. */
  close(): void {
    this.stop();
    this.stopInvalidations();
    this.demand?.close();
    this.demand = null;
  }

  private createSpans(): cacheSpans.Spans {
    const { count, aggregation } = this.limit;
    return new cacheSpans.Spans({ window: this.window, count, aggregation });
  }

  private stop(): void {
    this.abort.abort();
    this.woken.notify();
    this.closed.notify();
    this.pumping = false;
  }

  private changed(): void {
    this.snapshot = null;
    this.notify();
  }

  // True while the window reaches past the commit point, where only the stream serves
  // it.
  private get streaming(): boolean {
    if (this.window.variant === "dynamic") return true;
    const { end } = new TimeRange(this.window.timeRange);
    return end.after(this.props.store.commitPoint(this.key));
  }

  private stream(): void {
    if (!this.streaming) {
      this.demand?.close();
      this.demand = null;
      return;
    }
    if (this.demand != null) return;
    const { key, props } = this;
    this.demand = props.streamer.demand([key], (frame, timeOf) => {
      let grew = false;
      frame.get(key)?.forEach((s) => {
        if (s.length === 0 || !s.dataType.isNumeric) return;
        this.spans.add(timed(s, s.clock === key ? s : timeOf(s), props.now));
        grew = true;
      });
      if (grew) this.changed();
    });
    this.demand.onStatusChange(() => this.changed());
  }

  // Asks for a read. A range that a running read covers reads again after it, since the
  // read can hold samples from before the change.
  private read(range: TimeRange | "window"): void {
    if (range === "window" || this.due === "window") this.due = "window";
    else this.due = merge(this.due, range);
    this.woken.notify();
    void this.pump();
  }

  // Reads until nothing is due and nothing is late.
  private async pump(): Promise<void> {
    if (this.pumping) return;
    this.pumping = true;
    const { signal } = this.abort;
    const { woken } = this;
    const { store } = this.props;
    const brk = createBreaker(this.closed, this.props.breaker);
    for (;;) {
      const { due, late } = this;
      const next = due ?? late;
      if (next == null) break;
      if (due == null) {
        const committed = store.commitPoint(this.key);
        if (late!.end.after(committed)) {
          const left = committed.span(late!.end);
          await woken.wait(left.greaterThan(MAX_WAIT) ? MAX_WAIT : left);
          if (signal.aborted) return;
          continue;
        }
        this.late = null;
      } else this.due = null;
      try {
        await this.resolve(signal);
        if (!signal.aborted && this.readable)
          if (due == null) await this.fetch(late!, signal);
          else await this.fill(due, signal);
        if (!signal.aborted && (this.readable || this.window.variant === "static"))
          await this.extend(signal);
        if (signal.aborted) return;
        this.failure = null;
        this.land();
        brk.reset();
      } catch (e) {
        if (signal.aborted) return;
        // The Core stores no samples for a calculation over virtual channels.
        const unsupported = UnsupportedError.matches(e);
        this.failure = unsupported
          ? status.create(NO_HISTORY)
          : status.fromException(e, READ_FAILED);
        if (unsupported || isDefinitive(e)) {
          [this.due, this.late] = [null, null];
          this.land();
          continue;
        }
        this.changed();
        this.read(next);
        const retry = await brk.wait();
        if (signal.aborted) return;
        if (!retry) [this.due, this.late] = [null, null];
      }
    }
    this.pumping = false;
  }

  private land(): void {
    this.landed = true;
    this.previous = null;
    this.stream();
    this.changed();
  }

  // Reads what is due. A dynamic window that ended long ago reads from now again, since
  // a change can bring newer samples.
  private async fill(due: TimeRange | "window", signal: AbortSignal): Promise<void> {
    // The stream delivers every sample written after the ack. A calculation found after
    // its window seemed to commit has no stream until this read lands.
    if (this.demand != null) await this.props.streamer.waitAcked([this.key], signal);
    const { window } = this;
    if (window.variant === "static") {
      const bound = new TimeRange(window.timeRange);
      return await this.fetch(due === "window" ? bound : due.boundBy(bound), signal);
    }
    const span = new TimeSpan(window.timeSpan);
    const now = this.props.now();
    const { end } = this.spans;
    if (due !== "window" && end?.after(now.sub(span)) === true) {
      const start = end.sub(span);
      // The spans before the window are gone.
      this.readFrom = TimeStamp.max(this.readFrom, start);
      return await this.fetch(due.boundBy(new TimeRange(start, now)), signal);
    }
    this.readFrom = TimeStamp.MAX;
    await this.fetch(new TimeRange(now.sub(span).sub(span.div(SLACK)), now), signal);
  }

  // Reads what the window lacks after a read. A dynamic window ends at its newest
  // sample, which can be older than the range read.
  private async extend(signal: AbortSignal): Promise<void> {
    const { window, spans, props } = this;
    if (window.variant === "static") {
      // The rest of a window that ends later reads once it commits, which ends the
      // stream.
      const { start, end } = new TimeRange(window.timeRange);
      const committed = props.store.commitPoint(this.key);
      if (this.late == null && this.streaming)
        this.late = new TimeRange(TimeStamp.max(start, committed), end);
      return;
    }
    const newest = spans.end ?? (await this.newest());
    const end = spans.end ?? newest;
    if (signal.aborted || end == null) return;
    const span = new TimeSpan(window.timeSpan);
    const start = end.sub(span);
    if (this.readFrom.after(start))
      await this.fetch(new TimeRange(start, TimeStamp.min(this.readFrom, end)), signal);
  }

  // Reads the range, and marks the part of it that can still commit as late.
  private async fetch(tr: TimeRange, signal: AbortSignal): Promise<void> {
    if (!tr.end.after(tr.start)) return;
    const { spans, limit, key } = this;
    const { reduced, store, now } = this.props;
    const committed = store.commitPoint(key);
    const until = TimeStamp.min(tr.end, now());
    const range = spans.align(tr);
    const frame = await reduced.read({
      keys: [key],
      range,
      pointLimit: spans.countIn(range) * GROUPS_PER_SPAN * spans.pointsPerSpan,
      aggregation: limit.aggregation,
    });
    if (signal.aborted) return;
    spans.replace(
      range,
      frame.get(key).series.map((s) => timed(s, heldTime(frame, s), now)),
      committed,
    );
    this.readFrom = TimeStamp.min(this.readFrom, range.start);
    if (this.streaming && until.after(committed) && until.after(tr.start))
      this.late = merge(
        this.late,
        new TimeRange(TimeStamp.max(tr.start, committed), until),
      );
  }

  // Returns the time just after the newest stored sample, or null with none.
  private async newest(): Promise<TimeStamp | null> {
    const { key } = this;
    const frame = await this.props.readLatest([key], 1, TimeRange.MAX);
    const series = frame.get(key);
    return series.length === 0 ? null : series.timeRange.end;
  }

  // Finds the channel. A virtual channel that no calculation writes has no history.
  private async resolve(signal: AbortSignal): Promise<void> {
    if (this.found) return;
    const [payload] = await this.props.retrieveChannels([this.key]);
    if (signal.aborted) return;
    if (payload == null) throw new NotFoundError(`channel ${this.key} not found`);
    if (!payload.dataType.isNumeric)
      throw new ValidationError(
        `cannot draw a ${payload.dataType.toString()} channel: its samples are not numbers`,
      );
    this.props.store.setChannel(payload);
    this.found = true;
    this.readable = !payload.virtual || payload.calculated;
  }

  private status(): status.Status {
    const worst = status.worst(this.demand?.status(this.key), this.failure);
    if (worst != null && worst.variant !== "success") return worst;
    return this.landed ? this.statuses.success : this.statuses.loading;
  }
}

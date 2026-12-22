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
  bounds,
  type breaker,
  DataType,
  deep,
  MultiSeries,
  resolveWindow,
  Series,
  sync,
  TimeRange,
  TimeSpan,
  TimeStamp,
  type Window,
} from "@synnaxlabs/x";

import { channel } from "@/channel";
import { NotFoundError, UnsupportedError } from "@/errors";
import type { ChannelRetriever } from "@/framer/adapter";
import { block } from "@/framer/cache/block";
import { dynamic } from "@/framer/cache/dynamic";
import { reader as cacheReader } from "@/framer/cache/reader";
import { stamps as cacheStamps } from "@/framer/cache/stamps";
import { LOADING, NO_HISTORY, READ_FAILED, SUCCESS } from "@/framer/cache/status";
import { store } from "@/framer/cache/store";
import type { streamer as cacheStreamer } from "@/framer/cache/streamer";
import { type Frame, heldTime } from "@/framer/frame";
import { createBreaker, isDefinitive } from "@/framer/retry";
import type { Snapshot } from "@/framer/subscription";
import { status } from "@/status";

// Returns the read's stamps as one series at alignment, since a read's alignments
// differ from those of the streamed series it stamps.
const realign = (times: MultiSeries, alignment: bigint, tr: TimeRange): Series => {
  const data = new BigInt64Array(times.length);
  let i = 0;
  for (const t of times) data[i++] = t as bigint;
  return new Series({ data, dataType: DataType.TIMESTAMP, alignment, timeRange: tr });
};

export interface Props {
  /** Reports the history changes that make the samples read go out of date. */
  store: store.Store;
  streamer: cacheStreamer.Multiplexed;
  /**
   * Reads the newest count stored samples of each channel in the time range. With
   * contiguous, the Core can number the samples of a calculation anew in the frame.
   */
  readLatest: (
    keys: channel.Key[],
    count: number,
    tr: TimeRange,
    contiguous?: boolean,
  ) => Promise<Frame>;
  retrieveChannels: ChannelRetriever;
  now: () => TimeStamp;
  /** Retry behavior for failed reads. */
  breaker?: breaker.Config;
}

// Past this many samples, Latest drops samples that no value served.
const UNSERVED_CAP = 100_000;
// Bounds on the samples of a buffer that streamed series grow into.
const MIN_BUFFER = 1_024;
const MAX_BUFFER = 65_536;
// How long a series waits to read its clock again after a read that did not stamp it.
const CLOCK_RETRY = TimeSpan.seconds(5);
// The most reads of the clock that one series gets.
const CLOCK_TRIES = 3;

// The reads of the clock for the held series over span. A read that does not stamp the
// series counts a try and waits until retryAt, which is unset while a read runs.
interface ClockRead {
  span: bounds.Bounds<bigint>;
  tries: number;
  retryAt?: TimeStamp;
}

// A running read of the newest stored samples.
interface Load {
  // abort ends the load's wait for the stream's ack.
  abort: AbortController;
  // mark is where the series streamed while the load runs start.
  mark: number;
  // end bounds a read after a history change, so every sample after it streams.
  end?: TimeStamp;
  // repeated is true when the read returns samples that already counted as appended,
  // so they do not count again.
  repeated?: boolean;
  // after starts the read after the samples held, since they already counted.
  after?: TimeStamp;
  // dropped is true when frames may have dropped before the load lands, so a read of
  // the samples after its read follows.
  dropped?: boolean;
}

/**
 * Serves the newest samples of one channel: a read of its newest stored samples, and
 * every newer sample the stream delivers. Streamed samples serve while the read waits
 * or fails, and a stream drop reads the newest samples again.
 */
export class Latest {
  // series holds the closed series, oldest first. The buffer's leading buffer holds the
  // newest samples after them, while streamed series continue it.
  private series: Series[] = [];
  private closedTotal = 0;
  // lastFound is the position among the held series of the last one that timeAt found.
  private lastFound = 0;
  private buffer: dynamic.Dynamic;
  // unserved counts the newest samples that no value served.
  private unserved = 0;
  private appended = 0;
  // taken is true once consumers may have taken the samples held: a read of the
  // request landed, or a value served streamed samples under an error or warning.
  private taken = false;
  private running: Load | null;
  // demand is the channel's stream, null while the window does not stream.
  private demand: cacheStreamer.Demand | null = null;
  private readonly stopInvalidations: () => void;
  // found is true once the channel is found.
  private found = false;
  // clockStamps holds the stamps of each series held on a clock: those that came with
  // it from the stream or a read, those its clock's stream carried in the same frame,
  // and those a read of its clock returned. Each add replaces the stamps held over its
  // alignments, so a stamp that two paths deliver counts once.
  private clockStamps = new cacheStamps.Index();
  // clock is the clock whose stream the latest demands, from the first time read of a
  // series on it.
  private clock: channel.Key | null = null;
  private clockDemand: cacheStreamer.Demand | null = null;
  // clockReads holds the clock reads in flight and the ones that wait to run again.
  private clockReads: ClockRead[] = [];
  // clockRefused is true once the Core refuses a read of the clock, which it then
  // refuses every time.
  private clockRefused = false;
  // stamps records each write until the channel turns out to have a clock, since
  // streamed series can arrive before it is found. A live channel with no clock keeps
  // them.
  private stamps: cacheStamps.Stamps | null;
  // carried is the held series that the stream carried before the load, and its stamps.
  // A Core that restarts gives the alignments of unstored samples again, so a later
  // write can have the alignments of this series.
  private carried: { series: Series; stamps: cacheStamps.Stamps } | null = null;
  // seedable is true for a channel the Core stores nothing of, null until known.
  private seedable: boolean | null = null;
  // The newest series streamed before the channel was known.
  private pending: Series | null = null;
  // dedupe is how fresh finds repeated samples: by Core alignment for a stored channel,
  // and by time for one a calculation writes, whose alignments depend on how its inputs
  // split into series. A channel that only streams repeats no sample.
  private dedupe: "alignment" | "time" | null = null;
  private failure: status.Status | null = null;
  private readonly notifier = new sync.Notifier();
  private readonly statuses = {
    loading: status.create(LOADING),
    success: status.create(SUCCESS),
  };
  // snapshot is the value last served, or null after a change. It also goes out of date
  // when a series leaves the window. A growing leading buffer leaves it in date.
  private snapshot: Snapshot | null = null;
  // shown is true when a value served samples streamed since the running load began,
  // under an error or warning. Consumers may have taken them, so the read must not land
  // before them.
  private shown = false;

  constructor(
    private readonly props: Props,
    readonly key: channel.Key,
    private window: Window | undefined,
    private count: number,
    private readonly notify: () => void,
  ) {
    this.buffer = this.createBuffer();
    this.stamps = new cacheStamps.Stamps();
    this.stream();
    // A miss reaches the reader through its drop handler, which keeps the samples held.
    this.stopInvalidations = props.store.onInvalidate((ch, tr, missed) => {
      if (!missed && (ch == null || ch === key)) this.changed(tr);
    });
    this.running = { abort: new AbortController(), mark: 0 };
    void this.load(this.running);
  }

  /**
   * Replaces the window and count, reading the newest samples again. An equal window
   * and count do nothing.
   */
  update(window: Window | undefined, count: number): void {
    if (count === this.count && deep.equal(window, this.window)) return;
    this.window = window;
    this.count = count;
    this.taken = false;
    this.stream();
    this.clear();
    this.restart(0);
  }

  /**
   * @returns the newest samples, trimmed to the count and the window. The snapshot
   * stays the same object until its samples or status change. A stream that only grows
   * the newest series keeps the snapshot's series and moves its end.
   */
  value(): Snapshot {
    const snapshot = this.current();
    const { running } = this;
    if (
      running != null &&
      snapshot.status.variant !== "loading" &&
      (this.buffer.leadingBuffer != null || this.series.length > running.mark)
    )
      [this.shown, this.taken] = [true, true];
    return snapshot;
  }

  /**
   * @returns the Core's stamp of the held sample at alignment: from the stamps of its
   * series' clock that came with it, or, for a channel with no clock, from the write
   * that carried it. It answers for each held sample. Null until the channel is found,
   * and when no sample it answers for has the alignment.
   */
  timeAt(alignment: bigint): TimeStamp | null {
    if (!this.found) return null;
    const s = this.seriesAt(alignment);
    if (s == null) return null;
    if (s.clock === this.key) {
      const value = s.atAlignment(alignment);
      return value == null ? null : new TimeStamp(value as bigint);
    }
    if (s.clock === 0) return this.stampsOf(s)?.at(alignment) ?? null;
    this.streamClock(s.clock);
    const stamp = this.clockStamps.at(alignment);
    if (stamp == null) void this.readClock(s.clock, alignment);
    return stamp;
  }

  // Returns the newest held series with the sample at alignment. A reader takes the
  // samples in order, so the last series found and the one after it come before a
  // search. The carried series does not, since a newer one can have its alignments.
  private seriesAt(alignment: bigint): Series | undefined {
    const { series, buffer } = this;
    const at = (i: number): Series | undefined =>
      i === series.length ? (buffer.leadingBuffer ?? undefined) : series[i];
    const holds = (i: number): boolean => {
      const s = at(i);
      return s != null && bounds.contains(s.alignmentBounds, alignment);
    };
    const hints = (i: number): boolean => holds(i) && at(i) !== this.carried?.series;
    let i = this.lastFound;
    if (!hints(i) && !hints(++i))
      for (i = series.length; i >= 0; i--) if (holds(i)) break;
    if (i < 0) return undefined;
    this.lastFound = i;
    return at(i);
  }

  /** Releases the channel's stream. */
  close(): void {
    this.clockDemand?.close();
    this.clockDemand = null;
    this.clock = null;
    this.clockStamps = new cacheStamps.Index();
    this.clockReads = [];
    this.found = false;
    this.restart(null);
    this.stopInvalidations();
    this.demand?.close();
    this.demand = null;
    this.clear();
  }

  // True while the window reaches past the commit point, where only the stream serves
  // it.
  private get streaming(): boolean {
    if (this.window?.variant !== "static") return true;
    const now = this.props.now();
    return resolveWindow(this.window, now).end.after(
      now.sub(cacheReader.COMMIT_MARGIN),
    );
  }

  // Demands the stream of the channel, and of its clock once time is read, while the
  // window streams. It ends both when the window stops streaming.
  private stream(): void {
    if (!this.streaming) {
      this.demand?.close();
      this.demand = null;
      this.clockDemand?.close();
      this.clockDemand = null;
      return;
    }
    if (this.clock != null && this.clockDemand == null)
      this.clockDemand = this.demandClock(this.clock);
    if (this.demand != null) return;
    const { key, props } = this;
    this.demand = props.streamer.demand([key], (frame, timeOf) => {
      const series = frame.get(key);
      if (series == null) return;
      const taken = this.addStamps(series, timeOf, this.end());
      const last = series.at(-1);
      if (last != null && last.length > 0)
        if (this.seedable === true) props.store.recordStreamed(key, last);
        else if (this.seedable == null) this.pending = last;
      this.push(taken, true);
      this.notify();
    });
    this.demand.onStatusChange((_, s) => {
      // A reconnect resets the tries of the series still missing stamps.
      if (s.variant === "success")
        this.clockReads = this.clockReads.filter((r) => r.retryAt == null);
      this.notify();
    });
    this.demand.onDrop(() => this.reload());
  }

  private current(): Snapshot {
    if (this.snapshot == null || this.props.now().valueOf() >= this.leavesAt())
      return this.rebuild();
    const status = this.status();
    const reading = this.running != null;
    if (
      this.unserved === 0 &&
      status === this.snapshot.status &&
      reading === this.snapshot.reading
    )
      return this.snapshot;
    this.unserved = 0;
    this.snapshot = this.create(this.snapshot.series, status, reading);
    return this.snapshot;
  }

  // Returns a snapshot of the series. Its time stays the same object while the series
  // do not grow.
  private create(
    series: MultiSeries,
    status: status.Status,
    reading: boolean,
  ): Snapshot {
    let known: MultiSeries | undefined;
    const time = (): MultiSeries | undefined => {
      if (known?.length !== series.length) known = this.timeOf(series.series);
      return known;
    };
    return {
      series,
      get time() {
        return time();
      },
      status,
      end: this.end(),
      appended: this.appended,
      reading,
    };
  }

  // Returns the stamps of each held series, or undefined until the stamps of each are
  // known.
  private timeOf(held: Series[]): MultiSeries | undefined {
    if (!this.found) return undefined;
    const times: Series[] = [];
    for (const s of held) {
      let time: Series | undefined;
      if (s.clock === this.key) time = s;
      else if (s.clock === 0) time = this.stampsOf(s)?.timeOf(s.alignmentBounds);
      else {
        this.streamClock(s.clock);
        time = this.clockStamps.timeOf(s.alignmentBounds);
        if (time == null) void this.readClock(s.clock, s.alignment);
      }
      if (time == null) return undefined;
      times.push(time);
    }
    return new MultiSeries(times);
  }

  // Returns the stamps of the writes that hold a series with no clock.
  private stampsOf(s: Series): cacheStamps.Stamps | null {
    return s === this.carried?.series ? this.carried.stamps : this.stamps;
  }

  // Keeps the stamps that came with each series on a clock. Returns the series without
  // the samples of a calculation's own clock stamped before end. Those are repeats, and
  // their stamps can have the numbers of other samples held.
  private addStamps(
    series: Iterable<Series>,
    timeOf: (s: Series) => Series | undefined,
    end?: TimeStamp,
  ): Series[] {
    const taken: Series[] = [];
    for (let s of series) {
      let time = s.clock === 0 || s.clock === this.key ? undefined : timeOf(s);
      if (time != null && end != null && channel.isCalculationClock(s.clock)) {
        const repeated = block.search(time, end.valueOf());
        if (repeated === s.length) continue;
        [s, time] = [s.sub(repeated), time.sub(repeated)];
      }
      if (time != null) this.clockStamps.add([time], [s.alignmentBounds]);
      taken.push(s);
    }
    return taken;
  }

  private rebuild(): Snapshot {
    this.trim();
    this.unserved = 0;
    const series = this.held();
    const spans = series.map((s) => s.alignmentBounds);
    this.clockStamps.retain(spans);
    this.clockReads = this.clockReads.filter((r) =>
      spans.some((s) => bounds.overlapsWith(s, r.span)),
    );
    this.snapshot = this.create(
      new MultiSeries(series),
      this.status(),
      this.running != null,
    );
    return this.snapshot;
  }

  // Returns when the window's start passes the front series' end or the leading
  // buffer's start, which trim then drops or closes.
  private leavesAt(): bigint {
    if (this.window?.variant !== "dynamic") return TimeStamp.MAX.valueOf();
    const span = BigInt(this.window.timeSpan);
    const first = this.series.at(0);
    const leading = this.buffer.leadingBuffer;
    let at = TimeStamp.MAX.valueOf();
    if (first != null && !first.timeRange.isZero) at = first.timeRange.end.valueOf();
    else if (leading != null) at = leading.timeRange.start.valueOf();
    return at + span;
  }

  // Reads the samples written after the newest one held, since frames may have dropped.
  // A drop while a load runs reads them once that load lands.
  private reload(): void {
    this.closeLeading();
    if (this.running != null) this.running.dropped = true;
    else this.restart(this.series.length, { after: this.end() });
    this.snapshot = null;
    this.notify();
  }

  // Drops the samples held and reads them again up to the newest, since a history
  // change can delete them. A change that ends before every sample held cannot reach
  // the newest count. A change while an earlier change's read waits keeps its bound.
  private changed(tr: TimeRange): void {
    const first = this.series.at(0) ?? this.buffer.leadingBuffer;
    if (
      this.total >= this.count &&
      first != null &&
      !first.timeRange.isZero &&
      !tr.end.after(first.timeRange.start)
    )
      return;
    const end = this.end() ?? this.running?.end;
    const repeated = this.taken && end != null;
    // The read of the samples after a drop still runs, once this read lands.
    const dropped = this.running?.dropped === true || this.running?.after != null;
    // Samples no consumer took count again when the read returns them.
    if (!repeated) this.appended -= this.total;
    this.clear();
    this.restart(0, { end, repeated, dropped });
    this.notify();
  }

  // Ends the running load, then starts one whose streamed series start at mark, unless
  // mark is null.
  private restart(
    mark: number | null,
    read: Pick<Load, "end" | "repeated" | "after" | "dropped"> = {},
  ): void {
    this.running?.abort.abort();
    this.notifier.notify();
    this.running =
      mark == null ? null : { abort: new AbortController(), mark, ...read };
    if (this.running != null) void this.load(this.running);
  }

  private clear(): void {
    this.buffer.close();
    this.buffer = this.createBuffer();
    this.series = [];
    this.lastFound = 0;
    this.closedTotal = 0;
    this.unserved = 0;
    this.shown = false;
    this.snapshot = null;
    this.carried = null;
    if (this.stamps != null) this.stamps = new cacheStamps.Stamps();
  }

  // Keeps the stamps of writes only for a live channel with no clock. A calculated
  // channel names no clock, so its series tell whether it has one.
  private setFound(p: channel.Payload): void {
    if (this.found) return;
    this.found = true;
    if (!p.virtual || p.isIndex || p.index !== 0) this.stamps = null;
  }

  // Returns the closed series and the leading buffer, oldest first.
  private held(): Series[] {
    const leading = this.buffer.leadingBuffer;
    return leading == null ? [...this.series] : [...this.series, leading];
  }

  // Streams the clock while the window streams. A series on another clock moves the
  // stream to its clock. A calculation's own clock is no channel, so its stamps come
  // only with its samples.
  private streamClock(clock: channel.Key): void {
    if (this.clock === clock || channel.isCalculationClock(clock)) return;
    this.clockDemand?.close();
    this.clockDemand = null;
    this.clock = clock;
    if (this.demand != null) this.clockDemand = this.demandClock(clock);
  }

  // Streams the clock, keeping the clock series written with this channel's samples.
  private demandClock(clock: channel.Key): cacheStreamer.Demand {
    return this.props.streamer.demand([clock], (frame) => {
      const data = frame.get(this.key);
      const written = frame.get(clock);
      if (data == null || written == null) return;
      this.clockStamps.add(
        written,
        data.filter((s) => s.clock === clock).map((s) => s.alignmentBounds),
      );
      this.notify();
    });
  }

  // Reads the clock over the held series with the sample at alignment. The read pairs
  // by position, since a streamed series' alignments differ from its read's.
  private async readClock(clock: channel.Key, alignment: bigint): Promise<void> {
    const series = this.held().find((s) =>
      bounds.contains(s.alignmentBounds, alignment),
    );
    const stamps = this.clockStamps;
    if (series == null || this.clockRefused || channel.isCalculationClock(clock))
      return;
    const prev = this.clockReads.find((r) => bounds.contains(r.span, alignment));
    const running = prev != null && prev.retryAt == null;
    const waiting = prev?.retryAt?.after(this.props.now()) ?? false;
    if (running || waiting || (prev?.tries ?? 0) >= CLOCK_TRIES) return;
    const tr =
      series === this.buffer.leadingBuffer
        ? this.buffer.dataTimeRange
        : series.timeRange;
    if (tr == null || tr.isZero) return;
    // The leading buffer can grow while the read waits.
    const { length } = series;
    const read: ClockRead = { span: series.alignmentBounds, tries: prev?.tries ?? 0 };
    this.clockReads = [...this.clockReads.filter((r) => r !== prev), read];
    try {
      const times = (await this.props.readLatest([clock], length, tr)).get(clock);
      if (this.clockStamps !== stamps) return;
      if (times.length === length) {
        stamps.add([realign(times, read.span.lower, tr)], [read.span]);
        this.clockReads = array.remove(this.clockReads, read);
        return this.notify();
      }
      read.tries++;
    } catch (e) {
      this.clockRefused = isDefinitive(e) || UnsupportedError.matches(e);
      read.tries++;
    }
    read.retryAt = this.props.now().add(CLOCK_RETRY);
  }

  private createBuffer(): dynamic.Dynamic {
    const size = bounds.clamp({ lower: MIN_BUFFER, upper: MAX_BUFFER }, this.count);
    // A value keeps every series it served, so a closed buffer stays the same object.
    return new dynamic.Dynamic({
      dynamicBufferSize: size,
      now: this.props.now,
      compactionDisabled: true,
    });
  }

  private get total(): number {
    return this.closedTotal + (this.buffer.leadingBuffer?.length ?? 0);
  }

  // Reads the newest stored samples after the stream acks the channel, so the stream
  // delivers every sample the read misses. A virtual channel has none, so it starts
  // from the newest series the stream carried for another request, and streams.
  private async load(run: Load): Promise<void> {
    const { signal } = run.abort;
    const { retrieveChannels, streamer, now } = this.props;
    const brk = createBreaker(this.notifier, this.props.breaker);
    let contiguous = true;
    while (this.running === run)
      try {
        const [payload] = await retrieveChannels([this.key]);
        if (payload == null) throw new NotFoundError(`channel ${this.key} not found`);
        this.props.store.setChannel(payload);
        if (this.running === run) this.setFound(payload);
        let read: Series[] = [];
        let seed: Series | null = null;
        let frame: Frame | null = null;
        if (!payload.virtual) this.dedupe = "alignment";
        else this.dedupe = store.calculated(payload) ? "time" : null;
        this.seedable = this.dedupe == null;
        if (this.seedable && this.pending != null)
          this.props.store.recordStreamed(this.key, this.pending);
        this.pending = null;
        if (this.dedupe != null) {
          if (this.demand != null) await streamer.waitAcked([this.key], signal);
          if (this.running !== run) return;
          let tr =
            this.window == null ? TimeRange.MAX : resolveWindow(this.window, now());
          if (run.end != null)
            tr = new TimeRange(tr.start, TimeStamp.min(tr.end, run.end));
          if (run.after != null)
            tr = new TimeRange(
              TimeStamp.min(TimeStamp.max(tr.start, run.after), tr.end),
              tr.end,
            );
          frame = await this.props.readLatest([this.key], this.count, tr, contiguous);
          read = frame.get(this.key).series;
          // The samples that a value served stay, with exact numbers. A number of this
          // frame can equal one of them and name another sample, so read exact numbers.
          if (this.running === run && this.shown && read.some((s) => s.scope != null)) {
            contiguous = false;
            continue;
          }
        } else if (this.total === 0) {
          seed = this.props.store.newestStreamed(this.key);
          if (seed != null) read = [seed];
        }
        if (this.running !== run) return;
        this.land(read, frame);
        if (seed != null && this.stamps != null) {
          this.carried = { series: seed, stamps: new cacheStamps.Stamps() };
          this.carried.stamps.record(seed);
        }
        this.failure = null;
        return this.notify();
      } catch (e) {
        if (this.running !== run) return;
        this.snapshot = null;
        // The Core stores no samples for a calculation over virtual channels.
        if (UnsupportedError.matches(e)) {
          this.failure = status.create(NO_HISTORY);
          this.land([]);
          return this.notify();
        }
        this.failure = status.fromException(e, READ_FAILED);
        this.notify();
        if (isDefinitive(e)) return this.land([]);
        if (!(await brk.wait())) {
          if (this.running === run) this.land([]);
          return this.notify();
        }
      }
  }

  // Puts the read before the series streamed while it ran, keeping each sample once.
  // The streamed samples count again as they land after the read.
  private land(read: Series[], frame: Frame | null = null): void {
    const addStamps = (): void => {
      if (frame != null) this.addStamps(read, (s) => heldTime(frame, s));
    };
    this.taken = true;
    const dropped = this.running?.dropped ?? false;
    if (this.shown) {
      [this.running, this.shown] = [null, false];
      addStamps();
      this.push(read, false);
      if (dropped) this.reload();
      return;
    }
    const repeated = this.running?.repeated ?? false;
    this.closeLeading();
    const spliced = this.series.splice(this.running?.mark ?? 0);
    spliced.forEach((s) => {
      this.closedTotal -= s.length;
      this.appended -= s.length;
    });
    // The stamps of the read replace those of the streamed samples with equal numbers,
    // which the read holds too, so those go first.
    const end = read.at(-1)?.timeRange.end;
    const streamed =
      this.dedupe !== "time" || end == null
        ? spliced
        : spliced.flatMap((s) => this.after(s, end) ?? []);
    addStamps();
    this.running = null;
    const { appended } = this;
    this.push(read, false);
    if (repeated) this.appended = appended;
    // Frames may have dropped between the read and the streamed series, so the next
    // read starts after the newest sample of this read, not after a streamed one.
    if (dropped) {
      this.closeLeading();
      this.restart(this.series.length, { after: this.end() });
    }
    this.push(streamed, false);
    this.unserved = this.total;
    this.snapshot = null;
  }

  // Appends the series the latest accepts. A live write records its stamp once, before
  // the buffer joins it to others.
  private push(series: Series[], live: boolean): void {
    for (const s of series) {
      const fresh = this.fresh(s);
      if (fresh == null) continue;
      if (live && fresh.clock === 0) this.stamps?.record(fresh);
      this.unserved += fresh.length;
      this.appended += fresh.length;
      this.append(fresh);
    }
    this.trim();
  }

  // Grows the leading buffer with a series that continues the newest one, and closes a
  // series that does not as it is.
  private append(s: Series): void {
    const newest = this.newest();
    if (
      newest == null ||
      s.timeRange.isZero ||
      s.alignment !== newest.alignment + BigInt(newest.length)
    ) {
      this.closeLeading();
      return this.closeSeries(s);
    }
    const { flushed, allocated } = this.buffer.write(new MultiSeries([s]));
    flushed.series.forEach((f) => this.closeSeries(f));
    if (flushed.series.length > 0 || allocated.series.length > 0) this.snapshot = null;
  }

  private closeLeading(): void {
    const flushed = this.buffer.flush();
    if (flushed != null) this.closeSeries(flushed);
  }

  private closeSeries(s: Series): void {
    this.series.push(s);
    this.closedTotal += s.length;
    this.snapshot = null;
  }

  private newest(): Series | undefined {
    return this.buffer.leadingBuffer ?? this.series.at(-1);
  }

  // Returns the samples of s newer than the newest sample held, or null if it has none.
  // Under alignment dedupe, alignments decide in the newest sample's domain. Otherwise,
  // the ends of the time ranges decide, and a series with no time range stays. A series
  // that starts at or after the end of a static window never enters.
  private fresh(s: Series): Series | null {
    if (s.length === 0) return null;
    const timed = !s.timeRange.isZero;
    if (
      timed &&
      this.window?.variant === "static" &&
      !s.timeRange.start.before(resolveWindow(this.window, this.props.now()).end)
    )
      return null;
    const newest = this.newest();
    if (newest == null || this.dedupe == null) return s;
    if (
      this.dedupe === "alignment" &&
      block.domainOf(s.alignment) === block.domainOf(newest.alignment)
    ) {
      const overlap = newest.alignment + BigInt(newest.length) - s.alignment;
      if (overlap >= BigInt(s.length)) return null;
      return overlap > 0n ? s.sub(Number(overlap)) : s;
    }
    const end = this.end();
    if (!timed || end == null) return s;
    return this.after(s, end);
  }

  // Returns the samples of s stamped at or after end, or null if it has none. Only the
  // clock of a calculation gives each stamp one sample, so a series on another clock
  // that ends after end stays whole.
  private after(s: Series, end: TimeStamp): Series | null {
    const { start, end: last } = s.timeRange;
    if (s.timeRange.isZero) return s;
    if (!last.after(end)) return null;
    if (!start.before(end) || !channel.isCalculationClock(s.clock)) return s;
    const stamps = this.clockStamps.timeOf(s.alignmentBounds);
    return stamps == null ? s : s.sub(block.search(stamps, end.valueOf()));
  }

  // Closes the leading buffer once the window starts after its first sample, and drops
  // whole series from the front that end before the window or that the rest of the
  // samples replace under the count. A series no value served stays until the samples
  // pass the cap.
  private trim(): void {
    if (this.window != null) {
      const { start } = resolveWindow(this.window, this.props.now());
      const leading = this.buffer.leadingBuffer;
      if (leading != null && !leading.timeRange.start.after(start)) this.closeLeading();
      while (this.series.length > 0) {
        const { timeRange } = this.series[0];
        if (timeRange.isZero || timeRange.end.after(start)) break;
        this.drop();
      }
    }
    const cap = Math.max(this.count, UNSERVED_CAP);
    while (this.series.length > 0) {
      const { length } = this.series[0];
      const { total } = this;
      if (total - length < this.count) break;
      if (total - this.unserved < length && total <= cap) break;
      this.drop();
    }
  }

  private drop(): void {
    const dropped = this.series.shift()!;
    const { length, alignment, alignmentBounds } = dropped;
    this.lastFound = Math.max(0, this.lastFound - 1);
    if (dropped === this.carried?.series) this.carried = null;
    else if (this.stamps != null) {
      const domain = block.domainOf(alignment);
      const next = this.held().find((s) => block.domainOf(s.alignment) === domain);
      this.stamps.forget(next?.alignment ?? alignmentBounds.upper);
    }
    if (this.running != null) this.running.mark = Math.max(0, this.running.mark - 1);
    this.closedTotal -= length;
    this.unserved = Math.min(this.unserved, this.total);
    this.snapshot = null;
  }

  // Returns the end of the newest sample's span, or undefined without a time range.
  private end(): TimeStamp | undefined {
    const newest = this.newest();
    if (newest == null) return undefined;
    if (newest === this.buffer.leadingBuffer) return this.buffer.dataTimeRange?.end;
    return newest.timeRange.isZero ? undefined : newest.timeRange.end;
  }

  private status(): status.Status {
    const worst = status.worst(this.demand?.status(this.key), this.failure);
    if (worst != null && worst.variant !== "success") return worst;
    return this.running != null ? this.statuses.loading : this.statuses.success;
  }
}

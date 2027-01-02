// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type Aggregation,
  type breaker,
  deep,
  type destructor,
  errors,
  MultiSeries,
  resolveWindow,
  scheduler,
  type Series,
  sync,
  TimeRange,
  TimeSpan,
  TimeStamp,
  type Window,
} from "@synnaxlabs/x";

import type { channel } from "@/channel";
import { UnsupportedError, ValidationError } from "@/errors";
import type { ChannelRetriever } from "@/framer/adapter";
import { block } from "@/framer/cache/block";
import { grid } from "@/framer/cache/grid";
import type { join } from "@/framer/cache/join";
import { Neighbor, type Sample } from "@/framer/cache/plot/neighbor";
import { type Held, Tiles } from "@/framer/cache/plot/tiles";
import type { reader as cacheReader } from "@/framer/cache/reader";
import { LOADING, READ_FAILED, SUCCESS } from "@/framer/cache/status";
import type { store as cacheStore } from "@/framer/cache/store";
import type { streamer as cacheStreamer } from "@/framer/cache/streamer";
import { tile as cacheTile } from "@/framer/cache/tile";
import type { Frame } from "@/framer/frame";
import { createBreaker, isDefinitive } from "@/framer/retry";
import type { PlotLimit, Snapshot } from "@/framer/subscription";
import { status } from "@/status";

export interface Props {
  store: cacheStore.Store;
  joins: join.Joins;
  reader: cacheReader.Reader;
  tiles: cacheTile.Reader;
  streamer: cacheStreamer.Multiplexed;
  joiner: join.Joiner;
  retrieveChannels: ChannelRetriever;
  /** Reads the newest count stored samples of each channel in the time range. */
  readLatest: (keys: channel.Key[], count: number, tr: TimeRange) => Promise<Frame>;
  /** Reads the oldest count stored samples of each channel in the time range. */
  readEarliest: (keys: channel.Key[], count: number, tr: TimeRange) => Promise<Frame>;
  now: () => TimeStamp;
  /** Retry behavior for failed reads. */
  breaker?: breaker.Config;
  /**
   * The shortest time between two reads of a tile for samples that arrive late.
   * @default TimeSpan.seconds(1)
   */
  lateInterval?: TimeSpan;
}

const DEFAULT_LATE_INTERVAL = TimeSpan.seconds(1);

interface Memo {
  snapshot: Snapshot;
  // The store's epoch of the channel when the snapshot was built.
  epoch: number;
  // When the clock moves the window across a grid edge.
  validUntil: bigint;
  // The samples a waiting join held when the snapshot was built.
  tail: Series[];
  // The time of each served series, while each is known.
  times?: Series[];
  // The position of the served series that the stream grows, or -1.
  growing: number;
  // True when the stream grew that series since the last value.
  grown: boolean;
}

// The stream and join of a window that reaches past the commit point.
interface Live {
  demand: cacheStreamer.Demand;
  leave: destructor.Destructor;
  // Ends the wait of a raw read for the stream's ack.
  abort: AbortController;
}

// The wait for late samples of a static window that no longer streams. It ends once
// the channel holds a sample after the window, since the Core signals each write
// before one.
interface LateWait {
  // The stream of the channel, while a late sample can come.
  demand?: cacheStreamer.Demand;
  // Ends the wait for the stream's ack.
  abort: AbortController;
}

// The read of the newest stored sample of a window that streams: of any sample for a
// dynamic window, and of one in the window for a static one. A read supersedes the one
// before it, and keeps what that one found until it lands.
interface Newest {
  // The end of the sample's span. It is null when there is none, and undefined until
  // the first read lands.
  end?: TimeStamp | null;
  failure: status.Status | null;
}

// The ranges whose nearest stored samples join the tiles to the samples past them, or
// null for a side that has none.
interface Near {
  before: TimeRange | null;
  after: TimeRange | null;
}

// The series that draw in time order, with the time of each while it is known.
interface Drawn {
  series: Series[];
  time?: Series[];
}

const nonEmpty = (tr: TimeRange): TimeRange | null =>
  tr.start.before(tr.end) ? tr : null;

const keyOf = (tr: TimeRange | null): string =>
  tr == null ? "" : `${tr.start.valueOf()}-${tr.end.valueOf()}`;

const inBound = (sample: Sample | undefined, bound?: TimeRange): sample is Sample =>
  sample != null && (bound?.contains(sample.stamp) ?? true);

// Returns the start of the tile of the level after the one that holds ts.
const nextEdge = (ts: TimeStamp, level: number): bigint =>
  grid.tileRange({ level, tile: grid.tileAt(ts, level) + 1 }).start.valueOf();

// slideKey returns the parts of a limit that a slide keeps. Two limits with equal keys
// differ only in their view and bound, which move a subscription inside its tiles.
const slideKey = ({ view, bound, ...rest }: PlotLimit): Partial<PlotLimit> => rest;

/**
 * Serves one channel under a plot limit: reduced tiles across the window, and raw
 * samples at its edge when it reaches the commit point. The edge streams through a join
 * until the window's end commits, so it holds each sample once. Under a view, the
 * stored sample nearest each side of the tiles joins them to the samples past them.
 */
export class Plot {
  private resolved = false;
  // parked holds the failure that stops the channel for good.
  private parked: status.Status | null = null;
  private readFailure: status.Status | null = null;
  // rejection holds the failure of the last tile a definitive failure stopped.
  private rejection: status.Status | null = null;
  private live: Live | null = null;
  // lateWait is null until the ended window misses samples at the end of a tile.
  private lateWait: LateWait | null = null;
  private readonly tiles: Tiles;
  private readonly stopInvalidations: destructor.Destructor;
  // boundary is where tiles end and raw samples begin. It trails rawFrom until the
  // tiles that replace the samples before it land, so no span goes blank.
  private boundary = TimeStamp.ZERO;
  // steps holds each rawFrom past the boundary whose tiles a rebuild asked for, oldest
  // first.
  private steps: TimeStamp[] = [];
  // raw holds the raw samples last served, which stand in for blocks being read again.
  private raw: Series[] = [];
  // rawTimes holds the stamps that each raw series drew with. A stand-in keeps them
  // after its clock's block yields to history.
  private readonly rawTimes = new WeakMap<Series, Series>();
  // rawRead is reading while a raw read or its backoff runs, and stopped once the read
  // outlasts the breaker.
  private rawRead: "idle" | "reading" | "stopped" = "idle";
  private loading = true;
  private pins = new Set<block.Block>();
  private closed = false;
  private readonly notifier = new sync.Notifier();
  private readonly breaker: breaker.Breaker;
  private readonly statuses = {
    loading: status.create(LOADING),
    success: status.create(SUCCESS),
  };
  // memo holds the value last served, or null after a change. It also goes out of date
  // when the store changes the series of the channel's raw blocks, or when the clock
  // reaches its validUntil.
  private memo: Memo | null = null;
  // newest counts only while the window streams.
  private newest: Newest = { failure: null };
  // tileKeys holds what tilesOf gave for the limit since the last rebuild or boundary
  // move, so a view that slides works out its tiles once per update.
  private tileKeys: string | null = null;
  // before and after hold the stored samples nearest the tiles on each side, which join
  // the tiles to the samples past them, or draw a view that holds no sample.
  private readonly before: Neighbor;
  private readonly after: Neighbor;
  // late spans the streamed samples that the tiles can miss.
  private late: TimeRange | null = null;
  private readonly readLate: scheduler.ThrottledFn<[]>;

  constructor(
    private readonly props: Props,
    readonly key: channel.Key,
    private window: Window,
    private limit: PlotLimit,
    private readonly notify: () => void,
  ) {
    this.breaker = createBreaker(this.notifier, props.breaker);
    const hooks = {
      breaker: props.breaker,
      landed: () => {
        this.readFailure = null;
        this.changed();
      },
      failed: (e: unknown, definitive: boolean) => {
        this.fail(e);
        if (definitive) this.rejection = this.readFailure;
      },
      retry: () => this.changed(),
    };
    this.tiles = new Tiles({ ...hooks, reader: props.tiles, store: props.store });
    const neighbor = { ...hooks, key };
    this.before = new Neighbor({ ...neighbor, read: props.readLatest, newest: true });
    this.after = new Neighbor({ ...neighbor, read: props.readEarliest, newest: false });
    this.readLate = scheduler.throttle(
      () => this.outdate(),
      props.lateInterval ?? DEFAULT_LATE_INTERVAL,
    );
    this.stopInvalidations = props.store.onInvalidate((ch, tr) => {
      if (ch != null && ch !== this.key) return;
      this.tiles.invalidate(tr);
      this.before.invalidate(tr);
      this.after.invalidate(tr);
      if (this.streaming && this.resolved) void this.readStored();
      // A delete can leave the window's end open again.
      if (this.lateWait?.demand == null) this.endLateWait();
      this.changed();
    });
    void this.resolve();
  }

  private get dynamic(): boolean {
    return this.window.variant === "dynamic";
  }

  // True while the window reaches past the commit point, where only the stream serves
  // it.
  private get streaming(): boolean {
    if (this.dynamic) return true;
    return this.home().end.after(this.props.store.commitPoint(this.key));
  }

  /**
   * Replaces the window and limit. Held tiles stand in until the new ones land. Tiles a
   * definitive failure stopped read again only under a new aggregation or point count.
   * A view that moves inside the tiles it draws keeps the snapshot.
   */
  update(window: Window, limit: PlotLimit): void {
    const moved = !deep.equal(window, this.window);
    const wasDynamic = this.dynamic;
    if (!moved && deep.equal(limit, this.limit)) return;
    const prev = this.limit;
    const slid = !moved && deep.equal(slideKey(prev), slideKey(limit));
    const prevKeys = slid ? (this.tileKeys ?? this.tilesOf()) : null;
    this.window = window;
    this.limit = limit;
    this.tileKeys = slid ? this.tilesOf() : null;
    if (prevKeys != null && prevKeys === this.tileKeys) return;
    this.memo = null;
    if (
      limit.count !== prev.count ||
      limit.aggregation !== prev.aggregation ||
      limit.extremesKept !== prev.extremesKept
    ) {
      this.tiles.reset();
      this.rejection = null;
      this.before.reset();
      this.after.reset();
    }
    if (!this.resolved) return;
    if (moved) this.endLateWait();
    this.stream();
    if (moved) this.moveBoundary();
    // A dynamic window reads the newest sample of any time, which a new span keeps.
    if (moved && this.streaming && !(wasDynamic && this.dynamic)) {
      this.newest = { failure: null };
      void this.readStored();
    }
  }

  /**
   * @returns the samples to draw for the current window and limit. The snapshot stays
   * the same object until its samples or status change. A stream that only grows the
   * newest series keeps the snapshot's series and moves its end.
   */
  value(): Snapshot {
    const now = this.props.now();
    const { memo } = this;
    if (
      memo == null ||
      memo.epoch !== this.props.store.epoch(this.key) ||
      now.valueOf() >= memo.validUntil
    )
      return this.rebuild(now);
    const status = this.status();
    if (!memo.grown && status === memo.snapshot.status) return memo.snapshot;
    const end = this.end(memo.tail);
    // The rebuild cuts the stream's buffer at a static window's end.
    if (!this.dynamic && end?.after(this.home().end)) return this.rebuild(now);
    memo.grown = false;
    const { series } = memo.snapshot;
    let { time } = memo.snapshot;
    if (memo.times != null && memo.growing >= 0) {
      const grew = this.rawTime(series.series[memo.growing]);
      memo.times = grew == null ? undefined : memo.times.with(memo.growing, grew);
      time = memo.times == null ? undefined : new MultiSeries(memo.times);
    }
    memo.snapshot = { ...memo.snapshot, time, status, end };
    return memo.snapshot;
  }

  // Reconciles the tiles, raw samples, reads, and pins with the window as of now, and
  // caches the snapshot they make.
  private rebuild(now: TimeStamp): Snapshot {
    this.tileKeys = null;
    const epoch = this.props.store.epoch(this.key);
    if (!this.resolved) {
      const snapshot = {
        series: new MultiSeries([]),
        status: this.status(),
        streaming: this.streaming,
      };
      this.memo = {
        snapshot,
        epoch,
        validUntil: TimeStamp.MAX.valueOf(),
        tail: [],
        growing: -1,
        grown: false,
      };
      return snapshot;
    }
    this.stream();
    const home = this.home();
    this.cutoff(home);
    const view = this.view(home);
    // advance finds where tiles end from the raw samples, so they update first.
    const fillingBlocks = this.refreshRaw(home);
    const extremesKept = this.limit.extremesKept === true;
    const next = this.advance(view, home, extremesKept);
    const targets = this.targets(view, home, extremesKept);
    const near = this.near(targets, home);
    if (this.limit.settling !== true) {
      this.tiles.request(targets);
      this.before.update(near.before);
      this.after.update(near.after);
    }
    // A held tile that reaches past tilesEnd covers raw samples the window still draws.
    const rawRange = this.rawRange(home);
    const drawEnd = rawRange.start.before(rawRange.end)
      ? this.tilesEnd(this.boundary)
      : undefined;
    const tiles = this.tiles.choose(targets, drawEnd);
    const drawn = this.drawn(near, targets, tiles);
    const { raw, tail, filling } = this.rawEdge(home, fillingBlocks);
    this.tiles.prune(
      [...tiles.map((t) => t.spec), ...targets, ...next],
      this.targets(home, home, extremesKept),
    );
    if (
      !this.streaming &&
      this.lateWait == null &&
      !this.tiles.pending &&
      this.tiles.open
    )
      void this.awaitLate();
    const tailSeries = tail.map((h) => h.series);
    const tiled = drawn.flatMap((d) => d.series);
    const series = [...tiled, ...raw, ...tailSeries];
    this.pin(home);
    if (this.loading && !filling && this.tiles.has(targets)) this.loading = false;
    const leading = this.props.store.open(this.key)?.buffer?.leadingBuffer;
    const growing = leading == null ? -1 : raw.indexOf(leading);
    const times = this.times(drawn, raw, tail);
    const snapshot = {
      series: new MultiSeries(series),
      time: times == null ? undefined : new MultiSeries(times),
      stretches: this.stretches(tiled, raw, tail),
      status: this.status(),
      end: this.end(tailSeries),
      streaming: this.streaming,
    };
    this.memo = {
      snapshot,
      epoch: this.props.store.epoch(this.key),
      validUntil: this.edgeAfter(now, home),
      tail: tailSeries,
      times,
      growing: growing < 0 ? -1 : tiled.length + growing,
      grown: false,
    };
    return snapshot;
  }

  // Returns the time of each series served from the tiles and their neighbors, raw
  // samples, and tail, or undefined while the time of one is unknown.
  private times(
    drawn: Drawn[],
    raw: Series[],
    tail: join.Held[],
  ): Series[] | undefined {
    const rawTimes = raw.map((s) => {
      const time = this.rawTime(s) ?? this.rawTimes.get(s);
      if (time != null) this.rawTimes.set(s, time);
      return time;
    });
    const times: Series[] = [];
    for (const { time } of drawn) {
      if (time == null) return undefined;
      times.push(...time);
    }
    for (const time of rawTimes) {
      if (time == null) return undefined;
      times.push(time);
    }
    for (const { time } of tail) {
      if (time == null) return undefined;
      times.push(time);
    }
    return times;
  }

  // Returns the stretch of each series served from the tiles and their neighbors, raw
  // samples, and tail: the number of its Core alignment.
  private stretches(tiled: Series[], raw: Series[], tail: join.Held[]): bigint[] {
    return [
      ...[...tiled, ...raw].map((s) => block.domainOf(s.alignment)),
      ...tail.map((h) => h.stretch),
    ];
  }

  // Returns the stamps of a raw series from the block of its clock, or the series when
  // the channel is its own clock.
  private rawTime(s: Series): Series | undefined {
    if (s.clock === 0) return undefined;
    if (s.clock === this.key) return s;
    const tile = block.rawTile(s.timeRange.start);
    const clock = this.props.store.findRaw(s.clock, tile);
    if (clock == null) return undefined;
    const open = this.props.store.open(this.key);
    return open == null ? clock.stampsOf(s) : open.timeOf(s, clock);
  }

  // Returns when the clock next moves the window across a grid edge that changes its
  // raw blocks, its tiles, or the commit point.
  private edgeAfter(now: TimeStamp, home: TimeRange): bigint {
    const commitMargin = this.props.store.commitMargin(this.key);
    const margin = commitMargin.valueOf();
    const committed = now.sub(commitMargin);
    let until = nextEdge(now, block.RAW_LEVEL);
    const commit = nextEdge(committed, block.RAW_LEVEL) + margin;
    if (commit < until) until = commit;
    if (!this.dynamic) {
      const end = home.end.valueOf() + margin;
      return home.end.after(committed) && end < until ? end : until;
    }
    const span = home.span.valueOf();
    const start = nextEdge(home.start, grid.level(home)) + span;
    if (start < until) until = start;
    // A window drops its first raw series once the window starts after it.
    const first = this.raw[0]?.timeRange.end.valueOf();
    if (first != null && first + span < until) until = first + span;
    return until;
  }

  // Marks the snapshot out of date and tells the consumer.
  private changed(): void {
    this.memo = null;
    this.notify();
  }

  /** Releases every tile, block, and stream the channel holds. */
  close(): void {
    this.closed = true;
    this.notifier.notify();
    this.stopInvalidations();
    this.readLate.cancel();
    this.before.close();
    this.after.close();
    this.props.store.repin(this.pins, new Set());
    this.pins.clear();
    this.tiles.close();
    this.raw = [];
    this.endLive();
    this.endLateWait();
  }

  private home(): TimeRange {
    return resolveWindow(this.window, this.props.now());
  }

  // Returns the view of the limit, or the home view when it has none. Tiles stop at
  // the commit point, so a static window that streams sizes them by its span up to
  // now.
  private view(home: TimeRange): TimeRange {
    const { view } = this.limit;
    if (view != null && view.start.before(view.end)) return view;
    if (this.dynamic || !this.streaming) return home;
    const now = this.props.now();
    if (!home.start.before(now)) return home;
    return new TimeRange(home.start, TimeStamp.min(home.end, now));
  }

  // Returns the keys of the tiles a rebuild draws and advances to under the view of the
  // limit, which is all a rebuild takes from the view.
  private tilesOf(): string {
    const home = this.home();
    const view = this.view(home);
    const extremesKept = this.limit.extremesKept === true;
    const targets = this.targets(view, home, extremesKept);
    const near = this.near(targets, home);
    return [
      ...[
        ...targets,
        ...this.targets(view, home, extremesKept, this.rawFrom(home)),
      ].map((spec) => cacheTile.requestKey(spec)),
      keyOf(near.before),
      keyOf(near.after),
      inBound(this.before.sampleIn(near.before), this.limit.bound),
      inBound(this.after.sampleIn(near.after), this.limit.bound),
    ].join();
  }

  // Resolves the channel, then streams and joins the window's edge. A failure
  // that is definitive or outlasts the breaker stops the channel for good.
  private async resolve(): Promise<void> {
    while (!this.closed)
      try {
        const [payload] = await this.props.retrieveChannels([this.key]);
        if (this.closed) return;
        if (payload.virtual && !payload.calculated)
          throw new ValidationError(
            `virtual channel ${payload.name} has no samples to draw`,
          );
        this.props.store.setChannel(payload);
        this.resolved = true;
        this.moveBoundary();
        this.stream();
        if (this.streaming) void this.readStored();
        this.breaker.reset();
        this.readFailure = null;
        this.changed();
        return;
      } catch (e) {
        if (this.closed) return;
        this.fail(e);
        if (isDefinitive(e) || !(await this.breaker.wait())) {
          this.parked = this.readFailure;
          return;
        }
      }
  }

  // Reads the end of the newest stored sample's span, of any time for a dynamic window
  // and in the window for a static one. The read stops once a newer one starts or the
  // window stops streaming. A failure that is definitive or outlasts the breaker stops
  // the channel for good.
  private async readStored(): Promise<void> {
    const read = { ...this.newest };
    this.newest = read;
    const current = (): boolean =>
      !this.closed && read === this.newest && this.streaming;
    const brk = createBreaker(this.notifier, this.props.breaker);
    const tr = this.dynamic ? TimeRange.MAX : this.home();
    while (current())
      try {
        const frame = await this.props.readLatest([this.key], 1, tr);
        if (!current()) return;
        const newest = frame.get(this.key).series.findLast((s) => !s.timeRange.isZero);
        read.end = newest?.timeRange.end ?? null;
        read.failure = null;
        if (newest != null && newest.clock !== 0)
          this.joinClock(this.props.store.clock(this.key) ?? newest.clock);
        this.changed();
        return;
      } catch (e) {
        if (!current()) return;
        // The Core stores no samples for a calculation over virtual channels.
        if (UnsupportedError.matches(e)) {
          read.end = null;
          read.failure = null;
          this.changed();
          return;
        }
        read.failure = status.fromException(e, READ_FAILED);
        this.changed();
        if (isDefinitive(e) || !(await brk.wait())) {
          this.parked = read.failure;
          return;
        }
      }
  }

  // Streams and joins the channel while the window streams, and releases both once it
  // does not.
  private stream(): void {
    const { streaming } = this;
    if (streaming) this.endLateWait();
    if (streaming === (this.live != null)) {
      this.joinClock();
      return;
    }
    if (this.live != null) return this.endLive();
    const demand = this.props.streamer.demand([this.key], (frame, timeOf) => {
      const series = frame.get(this.key);
      if (series == null) return;
      this.recordLate(series, timeOf);
      // A waiting join holds the frame, which adds to the held samples drawn.
      if (!this.props.joins.joined(this.key)) this.memo = null;
      else if (this.memo != null) this.memo.grown = true;
      this.notify();
    });
    demand.onStatusChange(() => this.notify());
    const leave = this.join(this.props.store.clock(this.key));
    this.live = { demand, leave, abort: new AbortController() };
  }

  // Records the streamed samples where tiles draw, or where one was read. A writer on
  // time sends none. Returns the end of the newest sample.
  private recordLate(series: Series[], timeOf: join.TimeOf): TimeStamp {
    let newest = TimeStamp.MIN;
    const tiledTo = this.props.store.tiledTo(this.key);
    for (const s of series) {
      let { timeRange } = s;
      if (timeRange.isZero) {
        const time = s.length === 0 ? undefined : timeOf(s);
        if (time == null) continue;
        ({ timeRange } = block.withStamps(s, time));
      }
      const { start, end } = timeRange;
      if (end.after(newest)) newest = end;
      if (!start.before(this.boundary) && !start.before(tiledTo)) continue;
      this.late = this.late == null ? timeRange : TimeRange.merge(this.late, timeRange);
      this.readLate();
    }
    return newest;
  }

  // Reads the tiles that miss late samples again, and moves the end to the samples.
  private outdate(): void {
    const { late, newest } = this;
    if (late == null) return;
    this.late = null;
    this.props.tiles.outdate(this.key, late);
    this.before.outdate(late);
    this.after.outdate(late);
    if (this.tiles.outdate(late)) {
      this.late = late;
      this.readLate();
    }
    if (newest.end !== undefined) {
      const home = this.home();
      const end = TimeStamp.min(late.end, home.end);
      if (this.dynamic || end.after(home.start))
        newest.end = TimeStamp.max(newest.end ?? end, end);
    }
    this.changed();
  }

  // Streams the channel until a sample after the window comes, if none is stored, and
  // reads the tiles again for the samples in the window. No signal names a sample after
  // the newest one.
  private async awaitLate(): Promise<void> {
    const wait: LateWait = { abort: new AbortController() };
    this.lateWait = wait;
    const { signal } = wait.abort;
    const { streamer } = this.props;
    const { start, end } = this.home();
    const held = TimeStamp.max(start, this.tiles.newestEnd);
    const brk = createBreaker(this.notifier, this.props.breaker);
    while (!signal.aborted)
      try {
        const frame = await this.props.readLatest([this.key], 1, TimeRange.MAX);
        if (signal.aborted) return;
        this.readFailure = null;
        const { series } = frame.get(this.key);
        if (series.some((s) => s.timeRange.end.after(end))) return this.changed();
        wait.demand = streamer.demand([this.key], (frame, timeOf) => {
          const series = frame.get(this.key);
          if (series == null) return;
          if (!this.recordLate(series, timeOf).after(end)) return;
          wait.demand?.close();
          wait.demand = undefined;
        });
        await streamer.waitAcked([this.key], signal);
        // The tiles can miss a sample from before the ack. It follows each one they
        // hold, or the stream recorded it before the window ended.
        const missed = new TimeRange(TimeStamp.min(held, end), end);
        this.late = this.late == null ? missed : TimeRange.merge(this.late, missed);
        this.outdate();
        return;
      } catch (e) {
        // The Core stores no samples for a calculation over virtual channels.
        if (signal.aborted || UnsupportedError.matches(e)) return;
        wait.demand?.close();
        wait.demand = undefined;
        this.fail(e);
        if (isDefinitive(e)) return void (this.parked = this.readFailure);
        if (await brk.wait()) continue;
        if (signal.aborted) return;
        // The next rebuild waits again.
        this.lateWait = null;
        return this.changed();
      }
  }

  private endLateWait(): void {
    this.lateWait?.abort.abort();
    this.lateWait?.demand?.close();
    this.lateWait = null;
  }

  private endLive(): void {
    this.live?.demand.close();
    this.live?.leave();
    this.live?.abort.abort();
    this.live = null;
  }

  // Joins the channel to its clock, or with no known clock, to the clock of its first
  // streamed series.
  private join(clock?: number): destructor.Destructor {
    return this.props.joiner.join(this.key, clock ?? null, () => this.changed());
  }

  // Moves a join that waits for its first streamed series to the clock, once known.
  private joinClock(clock = this.props.store.clock(this.key)): void {
    const { live } = this;
    if (live == null || clock == null || this.props.joins.has(this.key)) return;
    live.leave();
    live.leave = this.join(clock);
  }

  // rawFrom is where raw samples start. A dynamic window no wider than two raw blocks
  // draws only raw samples, from the edge of its level's tile before its start. Other
  // windows draw them from the raw block edge before the commit point, or from the end
  // of a static window once the end commits. They keep the block before that edge while
  // it holds the newest sample, since a tile would miss the samples of a writer that
  // trails the commit point. Raw samples never start before the floor of the store.
  private rawFrom(home: TimeRange): TimeStamp {
    const committed = this.props.store.commitPoint(this.key);
    if (!this.dynamic && !home.end.after(committed)) return home.end;
    const floor = this.floor()?.start ?? TimeStamp.MIN;
    const level = grid.level(home);
    if (this.dynamic && level <= block.RAW_LEVEL)
      return TimeStamp.max(
        grid.tileRange({ level, tile: grid.tileAt(home.start, level) }).start,
        floor,
      );
    let tile = block.rawTile(committed);
    if (this.props.store.newestBlock(this.key) === tile - 1) tile--;
    const edge = grid.tileRange({ level: block.RAW_LEVEL, tile }).start;
    return TimeStamp.max(home.start, edge, floor);
  }

  private floor(): cacheStore.Floor | undefined {
    const clock = this.props.store.clock(this.key);
    return clock == null ? undefined : this.props.store.floor(clock);
  }

  private moveBoundary(): void {
    this.boundary = this.rawFrom(this.home());
    this.steps = [];
    this.tileKeys = null;
  }

  // Moves the boundary to at most one raw block behind rawFrom, so a window that never
  // draws stops growing.
  private cutoff(home: TimeRange): void {
    const floor = this.rawFrom(home).sub(grid.tileSpan(block.RAW_LEVEL));
    this.boundary = TimeStamp.max(this.boundary, floor);
  }

  // Returns the span raw samples serve: from the boundary to the end of a static
  // window, or on for a dynamic one.
  private rawRange(home: TimeRange, boundary: TimeStamp = this.boundary): TimeRange {
    return new TimeRange(boundary, this.dynamic ? TimeStamp.MAX : home.end);
  }

  // tilesEnd is where tiles stop for the boundary: the boundary, or the start of a raw
  // series that crosses it, so no span draws twice.
  private tilesEnd(boundary: TimeStamp): TimeStamp {
    // A raw series ends within its block, though an open one's range ends at MAX.
    const first = this.raw.find((s) => {
      const { end } = grid.tileRange({
        level: block.RAW_LEVEL,
        tile: block.rawTile(s.timeRange.start),
      });
      return TimeStamp.min(s.timeRange.end, end).after(boundary);
    });
    return first == null ? boundary : TimeStamp.min(boundary, first.timeRange.start);
  }

  // Returns where tiles start and end: from the start of a static window to the start
  // of raw samples. A view may reach past a static window, as on a zoom out, so it cuts
  // tiles only where raw samples start. Either is undefined where tiles do not stop.
  private cut(
    home: TimeRange,
    boundary: TimeStamp,
  ): { start?: TimeStamp; end?: TimeStamp } {
    const viewed = this.limit.view != null;
    const start = this.dynamic || viewed ? undefined : home.start;
    const raw = this.rawRange(home, boundary);
    const end =
      viewed && !raw.start.before(raw.end) ? undefined : this.tilesEnd(boundary);
    return { start, end };
  }

  private targets(
    view: TimeRange,
    home: TimeRange,
    extremesKept: boolean,
    boundary: TimeStamp = this.boundary,
  ): cacheTile.Spec[] {
    const aggregation: Aggregation = extremesKept ? "min_max" : this.limit.aggregation;
    // End moves while the window streams, so the tile it cuts splits into whole finer
    // tiles, which each read once. When end passes the edge of a coarser tile, that
    // tile reads once and replaces them.
    const { start, end } = this.cut(home, boundary);
    const { bound } = this.limit;
    const tiled = new TimeRange(
      TimeStamp.max(view.start, start ?? view.start, bound?.start ?? view.start),
      TimeStamp.min(view.end, end ?? view.end, bound?.end ?? view.end),
    );
    if (!tiled.start.before(tiled.end)) return [];
    const level = grid.level(view);
    const floor = this.streaming ? block.RAW_LEVEL : level;
    return grid
      .tiles(tiled, level)
      .flatMap((tile) =>
        end == null ? [{ level, tile }] : grid.cover({ level, tile }, end, floor),
      )
      .filter((p) => start == null || grid.tileRange(p).end.after(start))
      .map((p) => {
        const tile =
          start != null && grid.tileRange(p).start.before(start) ? { ...p, start } : p;
        return {
          ...tile,
          key: this.key,
          pointLimit: grid.pointLimit({
            tile,
            view,
            points: this.limit.count,
            drawn: this.limit.aggregation,
            aggregation,
          }),
          aggregation,
        };
      });
  }

  // Returns the ranges whose nearest stored samples join the targets to the samples
  // past them: from where tiles may start to the first target, and from the last
  // target to where tiles may end. Their edges are tile edges, so a view that moves
  // inside its tiles reads neither again. A limit with no view, as an xy line sends,
  // reads neither: nothing clips a sample from before a live window off an axis that
  // is not time.
  private near(targets: cacheTile.Spec[], home: TimeRange): Near {
    if (targets.length === 0 || this.limit.view == null)
      return { before: null, after: null };
    const { start, end } = this.cut(home, this.boundary);
    return {
      before: nonEmpty(
        new TimeRange(start ?? TimeStamp.MIN, grid.tileRange(targets[0]).start),
      ),
      after: nonEmpty(
        new TimeRange(grid.tileRange(targets.at(-1)!).end, end ?? TimeStamp.MAX),
      ),
    };
  }

  // Returns the series to draw from the tiles and the neighbors on each side, in time
  // order. A neighbor draws when it lies in the bound and past the chosen tiles, as
  // one that a stand-in tile covers draws in it.
  private drawn(near: Near, targets: cacheTile.Spec[], tiles: Held[]): Drawn[] {
    const drawn: Drawn[] = tiles.map((t) => ({
      series: t.series.series,
      time: t.time?.series,
    }));
    if (targets.length === 0) return drawn;
    const ranges = tiles.map((t) => grid.tileRange(t.spec));
    const first = TimeStamp.min(
      grid.tileRange(targets[0]).start,
      ...ranges.map((r) => r.start),
    );
    const last = TimeStamp.max(
      grid.tileRange(targets.at(-1)!).end,
      ...ranges.map((r) => r.end),
    );
    const { bound } = this.limit;
    const before = this.before.sampleIn(near.before);
    const after = this.after.sampleIn(near.after);
    if (inBound(before, bound) && before.stamp.before(first))
      drawn.unshift({ series: [before.series], time: [before.time] });
    if (inBound(after, bound) && !after.stamp.before(last))
      drawn.push({ series: [after.series], time: [after.time] });
    return drawn;
  }

  // Moves the boundary to the newest rawFrom it reached whose tiles arrived, so a
  // floor that moves faster than its tiles land still moves it. Returns the tiles of
  // each newer rawFrom.
  private advance(
    view: TimeRange,
    home: TimeRange,
    extremesKept: boolean,
  ): cacheTile.Spec[] {
    const rawFrom = this.rawFrom(home);
    if (rawFrom.after(this.steps.at(-1) ?? this.boundary)) this.steps.push(rawFrom);
    this.steps = this.steps.filter((step) => step.after(this.boundary));
    const specs: cacheTile.Spec[] = [];
    for (let i = this.steps.length - 1; i >= 0; i--) {
      const next = this.targets(view, home, extremesKept, this.steps[i]);
      if (this.tiles.has(next)) {
        this.boundary = this.steps[i];
        this.steps = this.steps.slice(i + 1);
        break;
      }
      if (this.limit.settling !== true) this.tiles.request(next);
      specs.push(...next);
    }
    return specs;
  }

  // Returns the last raw block of the raw range tr: the block of now, or of the newest
  // stored sample when a writer's clock runs ahead of the Core's. A static window stops
  // at its end.
  private lastBlock(tr: TimeRange): number {
    const now = block.rawTile(this.props.now());
    const last = Math.max(now, this.props.store.newestBlock(this.key));
    if (this.dynamic) return last;
    return Math.min(block.rawTile(tr.end.sub(TimeSpan.nanoseconds(1))), last);
  }

  // Sets raw to the samples of the raw range, and returns the blocks of it that wait
  // for their samples. While the window streams, the join fills the blocks from the
  // commit point on, and reads fill the rest. A block being filled shows the samples it
  // showed before, and so does a span the store dropped until its tiles land.
  private refreshRaw(home: TimeRange): Set<number> {
    if (this.parked != null) return new Set();
    const tr = this.rawRange(home);
    if (!tr.start.before(tr.end)) {
      this.raw = [];
      return new Set();
    }
    const { store } = this.props;
    const now = this.props.now();
    const last = this.lastBlock(tr);
    const kept = this.floor()?.kept ?? TimeStamp.MIN;
    const stored = new TimeRange(TimeStamp.max(tr.start, kept), tr.end);
    // A waiting join's catch-up read fills the blocks from its first held sample on.
    const joinFrom = this.streaming
      ? this.props.joins.catchUpFrom(this.key, now)
      : Infinity;
    const current = block.rawTile(now);
    const blocks: block.Raw[] = [];
    // A block after the one of now only draws once it holds samples.
    for (let i = block.rawTile(stored.start); i <= last; i++) {
      const b = i <= current ? store.raw(this.key, i) : store.findRaw(this.key, i);
      if (b != null) blocks.push(b);
    }
    // A calculation's block that the stream left yields to history once the commit
    // point passes it. Its samples stay drawn until the read lands.
    for (const b of blocks)
      if (b.tile < joinFrom) store.yieldToHistory(this.key, b.tile);
    // A channel with no known clock waits for the read of its newest stored sample,
    // which names the clock to join. Once that read finds none, its edge blocks wait
    // for nothing until a streamed series names the clock.
    const waiting =
      this.live != null &&
      (this.props.joins.has(this.key)
        ? !this.props.joins.joined(this.key)
        : this.newest.end === undefined);
    const filling = new Set(
      blocks
        .filter((b) => (b.tile < joinFrom ? !b.covers(stored) : waiting))
        .map((b) => b.tile),
    );
    const unread = blocks.filter((b) => b.tile < joinFrom && !b.covers(stored));
    if (unread.length > 0)
      this.readRaw(new TimeRange(unread[0].range.start, unread.at(-1)!.range.end));
    const fresh = blocks
      .filter((b) => !filling.has(b.tile))
      .flatMap((b) => b.seriesIn(stored, (clock) => store.findRaw(clock, b.tile)));
    const standIns = this.raw.filter(
      (s) =>
        (filling.has(block.rawTile(s.timeRange.start)) ||
          s.timeRange.start.before(kept)) &&
        !fresh.some((f) => f.timeRange.overlapsWith(s.timeRange)),
    );
    this.raw = [...fresh, ...standIns]
      .filter((s) => s.timeRange.overlapsWith(tr))
      .sort((a, b) => TimeRange.sort(a.timeRange, b.timeRange));
    return filling;
  }

  // Returns the raw samples of the raw range, the tail of samples a waiting join holds
  // in it, and whether a block of it waits for its samples. The tail shows the stream
  // until the join catches up.
  private rawEdge(
    home: TimeRange,
    fillingBlocks: Set<number>,
  ): { raw: Series[]; tail: join.Held[]; filling: boolean } {
    if (this.parked != null) return { raw: [], tail: [], filling: false };
    const tr = this.rawRange(home);
    if (!tr.start.before(tr.end)) {
      this.raw = [];
      return { raw: [], tail: [], filling: false };
    }
    this.raw = this.raw.filter((s) => s.timeRange.overlapsWith(tr));
    const first = block.rawTile(tr.start);
    const filling = [...fillingBlocks].some((i) => i >= first);
    const tail =
      this.live == null
        ? []
        : this.props.joins
            .held(this.key, tr.end)
            .filter(
              ({ series: s }) => s.timeRange.isZero || s.timeRange.overlapsWith(tr),
            )
            // A writer can fill an earlier span after later samples streamed.
            .sort((a, b) => TimeRange.sort(a.series.timeRange, b.series.timeRange));
    return { raw: this.raw, tail, filling };
  }

  // While the window streams, the read waits for the stream's ack: a read before it can
  // miss samples that a lagging writer stamps before the commit point. Once the window
  // stops streaming, its samples are committed, so the read stops waiting.
  private readRaw(tr: TimeRange): void {
    if (this.rawRead !== "idle") return;
    const { reader, streamer } = this.props;
    const { live } = this;
    this.rawRead = "reading";
    let after: "idle" | "stopped" = "idle";
    const read = async (): Promise<void> => {
      if (live != null)
        try {
          await streamer.waitAcked([this.key], live.abort.signal);
        } catch (e) {
          if (!live.abort.signal.aborted) throw errors.fromUnknown(e);
        }
      if (!this.closed) await reader.fill(tr, this.key);
    };
    read()
      .then(() => {
        if (this.closed) return;
        this.breaker.reset();
        this.readFailure = null;
      })
      .catch(async (e: unknown) => {
        if (this.closed) return;
        this.fail(e);
        if (isDefinitive(e)) return void (this.parked = this.readFailure);
        if (!(await this.breaker.wait())) after = "stopped";
      })
      .finally(() => {
        if (this.closed) return;
        this.rawRead = after;
        this.changed();
      });
  }

  // Pins the tiles and raw blocks the snapshot serves, and unpins the rest.
  private pin(home: TimeRange): void {
    const next = new Set<block.Block>(this.tiles.blocks());
    const raw = this.rawRange(home);
    if (raw.start.before(raw.end)) {
      const { store } = this.props;
      // The blocks of each clock find where the window's end cuts the channel's
      // samples, and tell their times.
      for (
        let i = block.rawTile(raw.start), last = this.lastBlock(raw);
        i <= last;
        i++
      ) {
        const b = store.findRaw(this.key, i);
        if (b == null) continue;
        next.add(b);
        for (const clock of b.clocks) {
          if (clock === 0 || clock === this.key) continue;
          const stamps = store.findRaw(clock, i);
          if (stamps != null) next.add(stamps);
        }
      }
    }
    this.props.store.repin(this.pins, next);
    this.pins = next;
  }

  // Returns the end of the newest sample's span: the newest drawn, or the newest stored
  // when a window that streams has a newer one.
  private end(tail: Series[]): TimeStamp | undefined {
    const drawn = this.drawnTime(tail);
    const stored = this.streaming ? this.newest.end : null;
    if (stored == null) return drawn;
    return drawn == null ? stored : TimeStamp.max(drawn, stored);
  }

  private drawnTime(tail: Series[]): TimeStamp | undefined {
    const newest = tail.findLast((s) => !s.timeRange.isZero);
    if (newest != null) return newest.timeRange.end;
    const last = this.raw.at(-1);
    if (last == null) return undefined;
    const buffer = this.props.store.open(this.key)?.buffer;
    if (last !== buffer?.leadingBuffer) return last.timeRange.end;
    return buffer.dataTimeRange?.end;
  }

  private status(): status.Status {
    const worst = status.worst(
      this.parked,
      this.rejection,
      this.readFailure,
      this.streaming ? this.newest.failure : null,
      this.props.joiner.status(this.key),
      this.live?.demand.status(this.key),
    );
    if (worst != null && worst.variant !== "success") return worst;
    const loading =
      this.loading ||
      this.tiles.pending ||
      this.before.pending ||
      this.after.pending ||
      (this.streaming && this.newest.end === undefined);
    return loading ? this.statuses.loading : this.statuses.success;
  }

  private fail(e: unknown): void {
    this.readFailure = status.fromException(e, READ_FAILED);
    this.loading = false;
    this.changed();
  }
}

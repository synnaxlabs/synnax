// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { EOF, Unreachable } from "@synnaxlabs/freighter";
import {
  type Aggregation,
  array,
  caseconv,
  type CrudeRate,
  DataType,
  disposable,
  errors,
  Rate,
  type Reduction,
  Series,
  sleep,
  TimeRange,
  TimeSpan,
  TimeStamp,
  unique,
} from "@synnaxlabs/x";

import { channel } from "@/channel";
import { AccessDeniedError, NotFoundError, ValidationError } from "@/errors";
import { framer } from "@/framer";
import { ReadAdapter } from "@/framer/adapter";
import { addTime } from "@/framer/testutil";
import { query } from "@/query";

// Samples per series in an unreduced read, matching an iterator response.
const CHUNK = 1e5;
// An alignment domain holds at most 2^32 samples. Each restart starts a new one.
const DOMAIN = 1n << 32n;
// The node that stores every channel of the Core.
const NODE = 1;
// A channel's key holds its node above 20 bits.
const HISTORY_CHANGE_KEY = NODE << 20;
const INDEX_KEY = HISTORY_CHANGE_KEY + 1;

export interface SyntheticCoreProps {
  /** The rate of the time channel. */
  rate: CrudeRate;
  /** The time of the first sample. */
  start: TimeStamp;
  /** The time on the Core's clock. Every sample before it is written. */
  now: TimeStamp;
  /**
   * The number of float32 channels sampled on the time channel.
   * @default 1
   */
  channels?: number;
  /** Adds a calculated channel on the clock of data_0, and a virtual channel. */
  derived?: boolean;
  /** How long the Core takes to ack a stream update after it applies the keys. */
  ackDelay?: TimeSpan;
  /** Streams the data samples in a frame after the frame of their times. */
  dataFramedApart?: boolean;
  /** Streams data series with no time range. */
  dataUntimed?: boolean;
  /**
   * The text of sample i of a channel retyped to string or bytes.
   * @default the sample's index as text
   */
  text?: (i: number) => string;
  /**
   * How far the newest written sample trails the Core's clock, as for a writer that
   * stamps its samples late.
   */
  lag?: TimeSpan;
  /** When the writer stops, as when a test ends. No sample at or after it exists. */
  end?: TimeStamp;
  /**
   * Hides the time channel from a client that retrieves channels. The data channels
   * keep its clock.
   */
  clockOnly?: boolean;
}

// A span of a channel's samples rewritten with values moved by delta.
interface Rewrite {
  key: channel.Key;
  tr: TimeRange;
  delta: number;
}

// A span of samples [from, to) in which the channels wrote no samples.
interface Pause {
  keys: Set<channel.Key>;
  from: number;
  to: number;
}

/**
 * A Core in memory that serves one time channel and float32 channels sampled on it at
 * a fixed rate. Reads follow the Core's group sizes, group anchors, alignments, and
 * time ranges, but reduced points of a data channel are not reductions of its raw
 * samples. A read costs time in proportion to the points it returns, so years of
 * samples are cheap to hold.
 */
export class SyntheticCore {
  readonly index: channel.Channel;
  readonly data: channel.Channel[];
  /**
   * A calculated channel of data_0, when derived channels were asked for. The Core
   * stamps its series with the clock of data_0.
   */
  readonly calculated?: channel.Channel;
  /** A virtual channel with no clock, when derived channels were asked for. */
  readonly virtual?: channel.Channel;
  /** The channel history changes stream on. */
  readonly historyChange: channel.Channel;
  /** The number of reads the Core has served, reduced or not. */
  reads = 0;
  /** The node the feeds of the Core connect to, or undefined before it is known. */
  node: number | undefined = NODE;
  readonly channels = {
    retrieve: async (key: channel.Key | channel.Path): Promise<channel.Channel> => {
      const ch = this.visible().find((c) => c.key === key || c.handle === key);
      if (ch == null || this.deleted.has(ch.key))
        throw new NotFoundError(`channel ${key} not found`);
      return ch;
    },
    /** Watches a channel. Only a {@link SyntheticCore.delete} of it changes it. */
    watch: (
      key: channel.Key,
    ): Pick<query.Live<channel.Channel>, "getCached" | "onChange"> => ({
      getCached: () => {
        const ch = this.all().find((c) => c.key === key);
        if (ch == null || !this.deleted.has(key)) return ch;
        return new query.Deleted(ch, this.clock);
      },
      onChange: (handler) => {
        const handlers = this.watchers.get(key) ?? new Set();
        this.watchers.set(key, handlers.add(handler));
        return () => handlers.delete(handler);
      },
    }),
  };

  private readonly start: bigint;
  private readonly period: bigint;
  private clock: TimeStamp;
  private readonly streamers = new Set<SyntheticStreamer>();
  // restarts holds the first sample of each domain after the first.
  private readonly restarts: number[] = [];
  private readonly pauses: Pause[] = [];
  private readonly rewrites: Rewrite[] = [];
  private readonly dataTypes = new Map<channel.Key, DataType>();
  private readonly units = new Map<channel.Key, { unit: string; unitKey: number }>();
  private disconnected = false;
  private readonly ackDelay: TimeSpan;
  private readonly dataFramedApart: boolean;
  private readonly dataUntimed: boolean;
  private readonly text: (i: number) => string;
  private readonly lag: TimeSpan;
  private end?: TimeStamp;
  private readonly clockOnly: boolean;
  private readonly denied = new Set<channel.Key>();
  private readonly deleted = new Set<channel.Key>();
  private readonly watchers = new Map<
    channel.Key,
    Set<query.ChangeHandler<channel.Channel>>
  >();

  constructor({
    rate,
    start,
    now,
    channels = 1,
    derived = false,
    ackDelay = TimeSpan.ZERO,
    dataFramedApart = false,
    dataUntimed = false,
    text = (i) => String(i),
    lag = TimeSpan.ZERO,
    end,
    clockOnly = false,
  }: SyntheticCoreProps) {
    this.start = start.valueOf();
    this.period = new Rate(rate).period.valueOf();
    this.clock = now;
    this.ackDelay = ackDelay;
    this.dataFramedApart = dataFramedApart;
    this.dataUntimed = dataUntimed;
    this.text = text;
    this.lag = lag;
    this.end = end;
    this.clockOnly = clockOnly;
    this.index = new channel.Channel({
      key: INDEX_KEY,
      handle: "time",
      dataType: DataType.TIMESTAMP,
      leaseholder: NODE,
    });
    this.data = Array.from(
      { length: channels },
      (_, i) =>
        new channel.Channel({
          key: INDEX_KEY + 1 + i,
          handle: `data_${i}`,
          dataType: DataType.FLOAT32,
          leaseholder: NODE,
        }),
    );
    if (derived) {
      this.calculated = new channel.Channel({
        key: INDEX_KEY + 1 + channels,
        handle: "calculated",
        dataType: DataType.FLOAT32,
        virtual: true,
        calculated: true,
      });
      this.virtual = new channel.Channel({
        key: INDEX_KEY + 2 + channels,
        handle: "virtual",
        dataType: DataType.FLOAT32,
        virtual: true,
      });
    }
    this.historyChange = new channel.Channel({
      key: HISTORY_CHANGE_KEY,
      handle: "sy_history_change",
      dataType: DataType.JSON,
      virtual: true,
    });
    this.checkDomain();
  }

  /** @returns the time on the Core's clock. */
  now = (): TimeStamp => this.clock;

  /**
   * Looks up the payload of each of the Core's channels with the given keys or handles,
   * in order. A string is the handle of a channel.
   * @throws {NotFoundError} if a lookup finds no channel.
   */
  retrieveChannels: framer.ChannelRetriever = async (lookups) =>
    lookups.map((l) => {
      const ch = this.visible().find((c) => c.key === l || c.handle === l);
      if (ch == null) throw new NotFoundError(`channel ${l} not found`);
      return ch.payload;
    });

  /** Changes the data type of every sample of a channel, as a recalculation does. */
  retype(key: channel.Key, dataType: DataType): void {
    this.dataTypes.set(key, dataType);
  }

  /** Deletes a channel. A watch of it receives its corpse, and a retrieve rejects. */
  delete(key: channel.Key): void {
    const ch = this.all().find((c) => c.key === key);
    if (ch == null) throw new NotFoundError(`channel ${key} not found`);
    this.deleted.add(key);
    const corpse = new query.Deleted(ch, this.clock);
    this.watchers.get(key)?.forEach((handler) => handler(corpse));
  }

  /** Rejects each stream of the channel, as the Core does for a user without access. */
  deny(key: channel.Key): void {
    this.denied.add(key);
  }

  /**
   * Moves the values of a channel's samples in the time range by delta, and streams the
   * history change.
   */
  rewrite(key: channel.Key, tr: TimeRange, delta: number): void {
    this.rewrites.push({ key, tr, delta });
    this.streamHistoryChanges([{ key, timeRange: tr }]);
  }

  /** Gives a unit to the samples that later reads and streams of a channel serve. */
  setUnit(key: channel.Key, unit: string): void {
    this.units.set(key, { unit, unitKey: (this.units.get(key)?.unitKey ?? 0) + 1 });
  }

  /**
   * Corrects the text of the unit that the samples of a data channel have now. The
   * record of the channel changes at once, and samples that were served before keep the
   * old text.
   */
  labelUnit(key: channel.Key, text: string): void {
    const at = this.data.findIndex((c) => c.key === key);
    if (at === -1) throw new NotFoundError(`data channel ${key} not found`);
    const unitKey = this.units.get(key)?.unitKey ?? 0;
    this.units.set(key, { unit: text, unitKey });
    const units = { ...this.data[at].units, [unitKey]: text };
    const ch = new channel.Channel({ ...this.data[at].payload, units });
    this.data[at] = ch;
    this.watchers.get(key)?.forEach((handler) => handler(ch));
  }

  /** Streams the history change of a channel that got another unit. */
  changeUnit(key: channel.Key): void {
    this.streamHistoryChanges([{ key, timeRange: TimeRange.MAX, unitChanged: true }]);
  }

  /** Deletes every index and data sample from the time on, and streams the change. */
  truncate(from: TimeStamp): void {
    this.end = this.end == null ? from : TimeStamp.min(this.end, from);
    const timeRange = new TimeRange(from, TimeStamp.MAX);
    this.streamHistoryChanges(
      [this.index, ...this.data].map(({ key }) => ({ key, timeRange })),
    );
  }

  private streamHistoryChanges(
    changes: { key: channel.Key; timeRange: TimeRange; unitChanged?: boolean }[],
  ): void {
    const signal = new Series({
      data: [caseconv.camelToSnake(changes)],
      dataType: DataType.JSON,
    });
    this.stream(new framer.Frame(this.historyChange.key, signal));
  }

  /** Streams the frame to every open streamer. Reads never return its samples. */
  stream(frame: framer.Frame): void {
    const times = frame.series.filter((s, i) => s.clock === frame.columns[i]);
    this.streamers.forEach((s) => s.push(frame, times));
  }

  /**
   * Restarts the Core: open streams end, and samples written from now on start a new
   * alignment domain.
   */
  restart(): void {
    this.restarts.push(this.written());
    this.drop();
  }

  /** Ends every open stream, and fails every read and stream open until reconnect. */
  disconnect(): void {
    this.disconnected = true;
    this.drop();
  }

  /** Lets reads and stream opens through again. */
  reconnect(): void {
    this.disconnected = false;
  }

  /** Opens a feed that reads and streams from the Core, unless props replace them. */
  openFeed(props: Partial<framer.FeedProps> = {}): framer.Feed {
    return new framer.Feed({
      now: this.now,
      readRemote: async (tr, keys, reduction) =>
        await this.readTimed(tr, keys, reduction),
      retrieveChannels: this.retrieveChannels,
      openStreamer: async (config) => this.openStreamer(config),
      readLatest: async (keys, count, tr) =>
        await this.readLatestTimed(keys, count, tr),
      readEarliest: async (keys, count, tr) =>
        await this.readEarliestTimed(keys, count, tr),
      node: () => this.node,
      ...props,
    });
  }

  /**
   * Advances the clock by the span, and streams the samples written within it to every
   * open streamer.
   * @param streamed - False drops the samples from the stream, as a relay that falls
   * behind does, and sends a missed marker in their place to each streamer that asked
   * for one.
   */
  advance(span: TimeSpan, streamed = true): void {
    const from = this.written();
    this.clock = this.clock.add(span);
    this.checkDomain();
    const to = this.written();
    if (to === from) return;
    const index = new framer.Frame();
    this.raw(this.index.key, from, to).forEach((s) => index.push(this.index.key, s));
    const data = this.dataFramedApart ? new framer.Frame() : index;
    this.data.forEach(({ key }) =>
      this.raw(key, from, to).forEach((s) =>
        data.push(
          key,
          new Series({
            ...seriesProps(s),
            timeRange: this.dataUntimed ? TimeRange.ZERO : s.timeRange,
          }),
        ),
      ),
    );
    if (this.calculated != null) {
      const { key } = this.calculated;
      this.raw(key, from, to).forEach((s) => index.push(key, s));
    }

    if (this.virtual != null) {
      const { key } = this.virtual;
      // The Core streams each frame of a free channel at alignment 0.
      this.raw(key, from, to).forEach((s) =>
        index.push(key, new Series({ ...seriesProps(s), alignment: 0n })),
      );
    }
    const frames = data === index ? [index] : [index, data];
    // The Core sends the time of each clock beside the series that name it, but only
    // in a frame that holds the clock's own series.
    const times = index.series.filter((s, i) => s.clock === index.columns[i]);
    this.streamers.forEach((s) => {
      if (streamed) frames.forEach((f) => s.push(f, f === index ? times : []));
      else s.miss(frames);
    });
  }

  /**
   * Advances the clock by the span, as {@link advance} does, while the channels write
   * no samples. Streams and reads leave their samples in the span out, and their later
   * samples keep the numbers of their index.
   */
  pause(keys: channel.Key[], span: TimeSpan): void {
    const pause: Pause = { keys: new Set(keys), from: this.written(), to: Infinity };
    this.pauses.push(pause);
    this.advance(span);
    pause.to = this.written();
  }

  /** Reads the channels over the time range, as the Core's read with a reduction. */
  read(tr: TimeRange, keys: channel.Key[], reduction?: Reduction): framer.Frame {
    this.reads++;
    this.checkConnected();
    if (this.virtual != null && keys.includes(this.virtual.key))
      throw new ValidationError("cannot read from a virtual channel");
    const first = this.samplesBefore(tr.start);
    const last = this.samplesBefore(tr.end);
    if (last <= first) return new framer.Frame();
    if (reduction?.variant === "stride")
      throw new Error("synthetic core does not serve stride reductions");
    const size =
      reduction == null
        ? 1
        : groupSize(last - first, reduction.pointLimit, reduction.aggregation);
    const frame = new framer.Frame();
    for (const key of keys) {
      if (size < 2) {
        for (let c = first; c < last; c += CHUNK) {
          const hi = Math.min(c + CHUNK, last);
          // A chunk ends at the first sample it leaves behind.
          const view = new TimeRange(
            c === first ? tr.start : this.time(c),
            hi === last ? tr.end : this.time(hi),
          );
          this.raw(key, c, hi, view).forEach((s) => frame.push(key, s));
        }
        continue;
      }
      const spans = this.unpaused(key, first, last);
      if (spans.length !== 1 || spans[0][0] !== first || spans[0][1] !== last)
        throw new Error("synthetic core does not reduce a paused channel");
      frame.push(
        key,
        this.reduced(key, tr, first, last, size, reduction?.aggregation ?? "min_max"),
      );
    }
    return frame;
  }

  /**
   * Returns the frame that a client read of keys gets when the Core sends frame: the
   * series of keys, with the time of each clock that they name. A clock's time is the
   * series of the clock's own column.
   */
  async adapt(keys: channel.Key[], frame: framer.Frame): Promise<framer.Frame> {
    const adapter = await ReadAdapter.open(this.retrieveChannels, keys);
    return await adapter.adapt(frame);
  }

  /**
   * Reads the channels as a client does: the frame holds the time of each clock that
   * its series name, reduced with them.
   */
  async readTimed(
    tr: TimeRange,
    keys: channel.Key[],
    reduction?: Reduction,
  ): Promise<framer.Frame> {
    return await this.timed(keys, (all) => this.read(tr, all, reduction));
  }

  /** Reads the newest count samples of each channel, timed as {@link readTimed}. */
  async readLatestTimed(
    keys: channel.Key[],
    count: number,
    tr: TimeRange = TimeRange.MAX,
  ): Promise<framer.Frame> {
    return await this.timed(keys, (all) => this.readLatest(all, count, tr));
  }

  /** Reads the oldest count samples of each channel, timed as {@link readTimed}. */
  async readEarliestTimed(
    keys: channel.Key[],
    count: number,
    tr: TimeRange = TimeRange.MAX,
  ): Promise<framer.Frame> {
    return await this.timed(keys, (all) => this.readEarliest(all, count, tr));
  }

  /** Reads the oldest count samples of each channel in the time range. */
  readEarliest(
    keys: channel.Key[],
    count: number,
    tr: TimeRange = TimeRange.MAX,
  ): framer.Frame {
    this.reads++;
    this.checkConnected();
    const start = this.samplesBefore(tr.start);
    const last = this.samplesBefore(tr.end);
    const frame = new framer.Frame();
    keys.forEach((key) =>
      this.raw(key, start, this.oldestTo(key, start, last, count)).forEach((s) =>
        frame.push(key, s),
      ),
    );
    return frame;
  }

  /** Reads the newest count samples of each channel in the time range. */
  readLatest(
    keys: channel.Key[],
    count: number,
    tr: TimeRange = TimeRange.MAX,
  ): framer.Frame {
    this.reads++;
    this.checkConnected();
    const start = this.samplesBefore(tr.start);
    const last = this.samplesBefore(tr.end);
    const frame = new framer.Frame();
    keys.forEach((key) =>
      this.raw(key, this.newestFrom(key, start, last, count), last).forEach((s) =>
        frame.push(key, s),
      ),
    );
    return frame;
  }

  /** @returns true when an open stream carries the channel. */
  streams(key: channel.Key): boolean {
    return [...this.streamers].some((s) => s.keys.includes(key));
  }

  /** Opens a stream of the channels in the config, as the Core's streamer. */
  openStreamer(config: framer.StreamerConfig): framer.Streamer {
    this.checkConnected();
    const streamer = new SyntheticStreamer(
      config,
      this.ackDelay,
      (keys) => this.checkAccess(keys),
      (key) => this.clockOf(key),
      (s) => this.streamers.delete(s),
    );
    this.streamers.add(streamer);
    return streamer;
  }

  // Ends every open stream, as a dropped connection does.
  private drop(): void {
    [...this.streamers].forEach((s) => s.close());
  }

  private time(i: number): bigint {
    return this.start + BigInt(i) * this.period;
  }

  // samplesBefore returns the number of written samples stamped before the time.
  private samplesBefore(t: TimeStamp): number {
    const elapsed = t.valueOf() - this.start;
    if (elapsed <= 0n) return 0;
    const n = Number((elapsed + this.period - 1n) / this.period);
    return Math.min(n, this.written());
  }

  private written(): number {
    let until = this.clock.valueOf() - this.lag.valueOf();
    if (this.end != null && this.end.valueOf() < until) until = this.end.valueOf();
    const elapsed = until - this.start;
    if (elapsed <= 0n) return 0;
    return Number((elapsed + this.period - 1n) / this.period);
  }

  private checkDomain(): void {
    if (this.written() >= Number(DOMAIN))
      throw new Error("synthetic core holds at most 2^32 samples");
  }

  private checkAccess(keys: channel.Key[]): void {
    const denied = keys.find((k) => this.denied.has(k));
    if (denied != null)
      throw new AccessDeniedError(`access to channel ${denied} denied`);
  }

  private checkConnected(): void {
    if (this.disconnected)
      throw new Unreachable({ message: "synthetic core is down", delivered: false });
  }

  private all(): channel.Channel[] {
    return [
      this.index,
      ...this.data,
      this.calculated,
      this.virtual,
      this.historyChange,
    ].filter((c) => c != null);
  }

  // Returns the channels a client can retrieve.
  private visible(): channel.Channel[] {
    return this.all().filter((c) => !this.clockOnly || c !== this.index);
  }

  private dataTypeOf(key: channel.Key): DataType {
    if (key === this.index.key) return DataType.TIMESTAMP;
    return this.dataTypes.get(key) ?? DataType.FLOAT32;
  }

  private value(key: channel.Key, i: number): number {
    const t = new TimeStamp(this.time(i));
    return this.rewrites.reduce(
      (v, r) => (r.key === key && r.tr.contains(t) ? v + r.delta : v),
      Math.sin(i / 1000 + key),
    );
  }

  private range(from: number, to: number): TimeRange {
    return new TimeRange(this.time(from), this.time(to - 1) + 1n);
  }

  // Returns the samples [from, to) split at the first sample of each domain. A series
  // read through a view spans its domain inside the view, as a Cesium read does.
  private raw(key: channel.Key, from: number, to: number, view?: TimeRange): Series[] {
    return this.unpaused(key, from, to).flatMap(([lo, hi]) =>
      this.domains(
        key,
        lo,
        hi,
        // A piece cut by a pause ends at the first sample it leaves out.
        view == null
          ? undefined
          : new TimeRange(
              lo === from ? view.start : this.time(lo),
              hi === to ? view.end : this.time(hi),
            ),
      ),
    );
  }

  // Reads the channels and the clocks they name with read, and returns the frame a
  // client gets: the series of the channels, with the time of each clock they name.
  private async timed(
    keys: channel.Key[],
    read: (keys: channel.Key[]) => framer.Frame,
  ): Promise<framer.Frame> {
    const clocks = keys.map((k) => this.clockOf(k)).filter((c) => c !== 0);
    return await this.adapt(keys, read(unique.unique([...keys, ...clocks])));
  }

  // Returns the sample after the last one with which [from, to) holds the channel's
  // oldest count samples.
  private oldestTo(key: channel.Key, from: number, to: number, count: number): number {
    let left = count;
    for (const [lo, hi] of this.unpaused(key, from, to)) {
      if (hi - lo >= left) return lo + left;
      left -= hi - lo;
    }
    return to;
  }

  // Returns the first sample from which [from, to) holds the channel's newest count
  // samples.
  private newestFrom(
    key: channel.Key,
    from: number,
    to: number,
    count: number,
  ): number {
    let left = count;
    for (const [lo, hi] of this.unpaused(key, from, to).reverse()) {
      if (hi - lo >= left) return hi - left;
      left -= hi - lo;
    }
    return from;
  }

  // Returns the spans of [from, to) in which the channel wrote samples.
  private unpaused(
    key: channel.Key,
    from: number,
    to: number,
  ): Array<[number, number]> {
    let spans: Array<[number, number]> = [[from, to]];
    for (const p of this.pauses) {
      if (!p.keys.has(key)) continue;
      spans = spans.flatMap(([lo, hi]): Array<[number, number]> => {
        if (p.to <= lo || p.from >= hi) return [[lo, hi]];
        const out: Array<[number, number]> = [];
        if (lo < p.from) out.push([lo, p.from]);
        if (p.to < hi) out.push([p.to, hi]);
        return out;
      });
    }
    return spans;
  }

  private domains(
    key: channel.Key,
    from: number,
    to: number,
    view?: TimeRange,
  ): Series[] {
    const out: Series[] = [];
    for (let lo = from; lo < to;) {
      const domain = this.restarts.filter((r) => r <= lo).length;
      const next = this.restarts.find((r) => r > lo);
      const hi = next == null ? to : Math.min(next, to);
      const first = domain === 0 ? 0 : this.restarts[domain - 1];
      // A calculation takes the alignments of the primary input, data_0.
      const alignment = DOMAIN * BigInt(domain + 1) + BigInt(lo - first);
      const timeRange =
        view == null
          ? this.range(lo, hi)
          : bound(this.range(first, next ?? this.written()), view);
      out.push(this.series(key, lo, hi, alignment, timeRange));
      lo = hi;
    }
    return out;
  }

  private series(
    key: channel.Key,
    from: number,
    to: number,
    alignment: bigint,
    timeRange: TimeRange,
  ): Series {
    const n = to - from;
    const retyped = this.dataTypes.get(key);
    if (retyped?.matches(DataType.STRING, DataType.BYTES) === true) {
      const text = Array.from({ length: n }, (_, i) => this.text(from + i));
      return new Series({
        data: retyped.equals(DataType.BYTES)
          ? text.map((t) => new TextEncoder().encode(t))
          : text,
        dataType: retyped,
        timeRange,
        alignment,
        clock: this.clockOf(key),
      });
    }
    let data:
      | BigInt64Array<ArrayBuffer>
      | Float32Array<ArrayBuffer>
      | Float64Array<ArrayBuffer>;
    const dataType = this.dataTypeOf(key);
    if (dataType.equals(DataType.TIMESTAMP)) {
      const times = new BigInt64Array(n);
      for (let i = 0; i < n; i++) times[i] = this.time(from + i);
      data = times;
    } else {
      const values = dataType.equals(DataType.FLOAT64)
        ? new Float64Array(n)
        : new Float32Array(n);
      for (let i = 0; i < n; i++) values[i] = this.value(key, from + i);
      data = values;
    }
    return new Series({
      data,
      dataType,
      timeRange,
      alignment,
      clock: this.clockOf(key),
      ...this.units.get(key),
    });
  }

  // Returns the clock that the Core stamps the series of key with, or 0 for a channel
  // whose samples have no stored time.
  private clockOf(key: channel.Key): number {
    const timed = [this.index, ...this.data, this.calculated];
    return timed.some((c) => c?.key === key) ? this.index.key : 0;
  }

  // reduced returns the samples in [first, last) in groups of size samples anchored at
  // sample zero. A group cut by the read reduces the samples inside it. The index
  // reduces exactly: min_max keeps each group's first and last times, decimate its
  // first, and average its midpoint.
  private reduced(
    key: channel.Key,
    tr: TimeRange,
    first: number,
    last: number,
    size: number,
    aggregation: Aggregation,
  ): Series {
    const minMax = aggregation === "min_max";
    const perGroup = minMax ? 2 : 1;
    const head = Math.floor(first / size);
    const groups = Math.floor((last - 1) / size) - head + 1;
    const isTime = this.dataTypeOf(key).equals(DataType.TIMESTAMP);
    const times = isTime ? new BigInt64Array(groups * perGroup) : null;
    const values = isTime ? null : new Float32Array(groups * perGroup);
    for (let g = 0; g < groups; g++) {
      const lo = Math.max((head + g) * size, first);
      const hi = Math.min((head + g + 1) * size, last) - 1;
      const at = g * perGroup;
      if (times != null) {
        const [start, end] = [this.time(lo), this.time(hi)];
        if (minMax) [times[at], times[at + 1]] = [start, end];
        else times[at] = aggregation === "decimate" ? start : (start + end) / 2n;
      } else if (values != null) {
        const v = this.value(key, lo);
        if (minMax) [values[at], values[at + 1]] = [v - 1, v + 1];
        else values[at] = v;
      }
    }
    return new Series({
      data: times ?? values!,
      dataType: isTime ? DataType.TIMESTAMP : DataType.FLOAT32,
      timeRange: bound(this.range(0, this.written()), tr),
      alignment: DOMAIN + BigInt(head * size),
      alignmentMultiple: BigInt(minMax ? size / 2 : size),
      clock: this.clockOf(key),
      ...this.units.get(key),
    });
  }
}

// Returns the part of tr inside view.
const bound = (tr: TimeRange, view: TimeRange): TimeRange =>
  new TimeRange(TimeStamp.max(tr.start, view.start), TimeStamp.min(tr.end, view.end));

/**
 * @returns the number of samples per group that brings count samples under the point
 * limit, or 1 when they already fit. Mirrors the Core's group size rule.
 */
const groupSize = (count: number, limit: number, aggregation: Aggregation): number => {
  if (limit === 0 || count <= limit) return 1;
  const decimated = Math.floor((count - 1) / limit) + 1;
  if (decimated <= 1) return 1;
  return aggregation === "min_max" ? decimated * 2 : decimated;
};

class SyntheticStreamer implements framer.Streamer {
  declare [Symbol.dispose]: () => void;
  declare [Symbol.asyncDispose]: () => Promise<void>;
  static {
    disposable.implement(this);
  }

  keys: channel.Key[];
  private readonly onMissed?: framer.MissedHandler;
  // queue holds the frames and missed markers not yet read, in stream order.
  private readonly queue: Array<framer.Frame | Map<channel.Key, TimeRange>> = [];
  // waiting settles the pending pull: with the next frame, with null on close, or with
  // the refusal that ended the stream.
  private waiting: ((frame: framer.Frame | null | Promise<never>) => void) | null =
    null;
  private closed = false;
  // refusal is the error that ended the stream when the Core refused an update.
  private refusal?: Error;

  constructor(
    config: framer.StreamerConfig,
    private readonly ackDelay: TimeSpan,
    private readonly checkAccess: (keys: channel.Key[]) => void,
    private readonly clockOf: (key: channel.Key) => number,
    private readonly onClose: (s: SyntheticStreamer) => void,
  ) {
    this.keys = toKeys(framer.streamerConfigZ.parse(config).channels);
    if (typeof config === "object" && "onMissed" in config)
      this.onMissed = config.onMissed;
    checkAccess(this.keys);
  }

  // A frame that holds only the time of a streamed channel's clock goes out too, as the
  // Core sends it for a writer whose samples came before their stamps.
  push(frame: framer.Frame, times: Series[]): void {
    if (this.closed) return;
    const filtered = frame.get(this.keys);
    const clocks = new Set([
      ...this.keys.map((k) => this.clockOf(k)),
      ...filtered.series.map((s) => s.clock),
    ]);
    const named = times.filter((t) => clocks.has(t.clock));
    if (filtered.series.length === 0 && named.length === 0) return;
    named.forEach((t) => addTime(filtered, t));
    if (this.waiting == null) return void this.queue.push(filtered);
    this.waiting(filtered);
    this.waiting = null;
  }

  /**
   * Drops the frames, and sends one missed marker with the time range of each channel's
   * dropped samples when the streamer asked for markers, as the Core's relay does.
   */
  miss(frames: framer.Frame[]): void {
    if (this.closed || this.onMissed == null) return;
    const ranges = new Map<channel.Key, TimeRange>();
    frames.forEach((f) =>
      f.get(this.keys).forEach((k, s) => {
        if (s.length === 0) return;
        const key = k as channel.Key;
        const held = ranges.get(key);
        const tr = s.timeRange;
        ranges.set(
          key,
          held == null
            ? tr
            : held.isZero || tr.isZero
              ? TimeRange.ZERO
              : TimeRange.merge(held, tr),
        );
      }),
    );
    if (ranges.size === 0) return;
    if (this.waiting == null) return void this.queue.push(ranges);
    this.onMissed(ranges);
  }

  // The keys apply at once, so frames of new keys can arrive before the ack. A refused
  // update ends the stream, as in the Core.
  async update(
    channels: channel.Params,
    _?: framer.StreamerUpdateOptions,
  ): Promise<void> {
    if (this.refusal != null) throw this.refusal;
    const keys = toKeys(channels);
    try {
      this.checkAccess(keys);
    } catch (e) {
      this.refusal = errors.fromUnknown(e);
      this.waiting?.(Promise.reject(this.refusal));
      this.waiting = null;
      this.close();
      throw this.refusal;
    }
    this.keys = keys;
    if (!this.ackDelay.isZero) await sleep.sleep(this.ackDelay);
  }

  async read(): Promise<framer.Frame> {
    const frame = await this.pull();
    if (frame == null) throw new EOF();
    return frame;
  }

  async next(): Promise<IteratorResult<framer.Frame>> {
    const frame = await this.pull();
    if (frame == null) return { done: true, value: undefined };
    return { done: false, value: frame };
  }

  close(): void {
    this.closed = true;
    this.waiting?.(null);
    this.waiting = null;
    this.onClose(this);
  }

  [Symbol.asyncIterator](): AsyncIterator<framer.Frame> {
    return this;
  }

  private async pull(): Promise<framer.Frame | null> {
    if (this.refusal != null) throw this.refusal;
    if (this.closed) return null;
    for (let next = this.queue.shift(); next != null; next = this.queue.shift()) {
      if (next instanceof framer.Frame) return next;
      this.onMissed?.(next);
    }
    return await new Promise((resolve) => (this.waiting = resolve));
  }
}

const seriesProps = (s: Series) => ({
  data: s.data,
  dataType: s.dataType,
  timeRange: s.timeRange,
  alignment: s.alignment,
  clock: s.clock,
  unit: s.unit,
  unitKey: s.unitKey,
});

const toKeys = (channels: channel.Params): channel.Key[] =>
  array.toArray(channels).map((c) => {
    if (typeof c === "number") return c;
    throw new Error("synthetic core streams channels by key only");
  });

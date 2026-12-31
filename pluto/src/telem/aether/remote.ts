// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type channel,
  framer,
  NotFoundError,
  query,
  status as cstatus,
} from "@synnaxlabs/client";
import {
  type Aggregation,
  aggregationZ,
  bounds,
  type breaker,
  type CrudeTimeRange,
  DataType,
  deep,
  type destructor,
  math,
  MultiSeries,
  narrow,
  primitive,
  resolveWindow,
  Series,
  staticWindow,
  sync,
  TimeRange,
  TimeStamp,
  unit,
  windowZ,
} from "@synnaxlabs/x";
import * as z from "zod";

import type { status } from "@/status/aether";
import type { CreateOptions } from "@/telem/aether/factory";
import {
  AbstractSource,
  DELETED_STATUS,
  type Edge,
  LOADING_STATUS,
  type LookBack,
  type NumberSourceSpec,
  type Result,
  type SeriesSource,
  type SeriesSourceSpec,
  type Source,
  type Spec,
  type StringSourceSpec,
  success,
  SUCCESS_STATUS,
  type Telem,
  type UnitLabels,
  unitOf,
  type ValueProps,
} from "@/telem/aether/telem";

/** The slice of a Synnax client that remote telemetry sources consume. */
export interface Client {
  feed: Pick<framer.Feed, "subscribe" | "firstTime" | "onHistoryChange">;
  channels: {
    retrieve: (ch: channel.Key | channel.Name) => Promise<channel.Channel>;
    watch: (
      key: channel.Key,
    ) => Pick<query.Live<channel.Channel>, "getCached" | "onChange">;
  };
  /** Reads the time ranges in tr that the channel holds stored samples for. */
  timesWithData: (tr: CrudeTimeRange, channel: channel.Key) => Promise<TimeRange[]>;
  /** @returns the current time on the Core's clock, which stamps every sample. */
  now: () => TimeStamp;
}

/** Reported by remote sources created while the cluster is disconnected. */
export const DISCONNECTED_STATUS: cstatus.Crude = {
  variant: "warning",
  message: "Core disconnected",
};

/**
 * Posts a source's failures. Retries repeat at the breaker's pace, so an incident
 * posts one status when it starts and again only when the failure changes.
 */
export class FailureReporter {
  /** The last failure since the last reset. */
  status?: cstatus.Status;
  constructor(private readonly onStatusChange?: status.Adder) {}

  /**
   * Posts e. A channel the Core does not hold is deleted, which posts nothing and which
   * the source does not retry.
   * @returns true when the channel is deleted.
   */
  report(e: unknown, message: string): boolean {
    if (NotFoundError.matches(e)) {
      this.delete();
      return true;
    }
    this.post(cstatus.fromException(e, message));
    return false;
  }

  /** Reports the source's channel as deleted, which posts nothing. */
  delete(): void {
    this.status = DELETED_STATUS;
  }

  /**
   * Posts a subscription's status when it is an error, and resets on any other. A read
   * of a channel the Core does not hold reports it as deleted, as report does.
   * @returns true when the channel is deleted.
   */
  observe(s: cstatus.Status): boolean {
    if (s.variant !== "error") {
      this.reset();
      return false;
    }
    if (
      "details" in s &&
      narrow.isObject(s.details) &&
      NotFoundError.matches(s.details.error)
    ) {
      this.delete();
      return true;
    }
    this.post(s);
    return false;
  }

  reset(): void {
    this.status = undefined;
  }

  private post(s: cstatus.Status): void {
    const prev = this.status;
    this.status = s;
    if (prev?.message === s.message && prev.description === s.description) return;
    this.onStatusChange?.(s);
  }
}

// Loading until a source's channel resolves, then its last failure, if any.
const sourceStatus = (loading: boolean, failures: FailureReporter): cstatus.Status =>
  loading ? LOADING_STATUS : (failures.status ?? SUCCESS_STATUS);

export const streamChannelValuePropsZ = z.object({
  channel: z.number().or(z.string()),
});

export type StreamChannelValueProps = z.infer<typeof streamChannelValuePropsZ>;

interface Converted<V> {
  series: Series;
  length: number;
  value: V;
}

// Returns the units of the channel, or prev when no text of them changed.
const labelsOf = (
  ch: channel.Payload | undefined,
  prev: UnitLabels | undefined,
): UnitLabels | undefined =>
  ch == null || deep.equal(ch.units, prev) ? prev : ch.units;

// The points a line draws before a read gives its own.
const DEFAULT_POINTS = 1000;

/** A source that serves one channel from one subscription. */
abstract class ChannelSubscriber<
  P extends z.ZodType<StreamChannelValueProps>,
> extends AbstractSource<P> {
  protected subscription: framer.Subscription | null = null;
  protected key: channel.Key | null = null;
  /** The units of the channel. */
  protected labels?: UnitLabels;
  private readonly client: Client | null;
  private readonly onStatusChange?: status.Adder;
  private readonly failures: FailureReporter;
  private readonly retryNotifier = new sync.Notifier();
  private readonly breaker: breaker.Breaker;
  private unwatch: destructor.Destructor | null = null;
  private generation = 0;
  private valid = false;
  private loading = true;

  constructor(
    client: Client | null,
    props: unknown,
    options?: CreateOptions,
    breakerConfig?: breaker.Config,
  ) {
    super(props);
    this.client = client;
    this.onStatusChange = options?.onStatusChange;
    this.failures = new FailureReporter(this.onStatusChange);
    this.breaker = framer.retry.createBreaker(this.retryNotifier, breakerConfig);
  }

  /** What the source could not do, as the message of a failure. */
  protected abstract readonly failure: string;

  protected abstract request(key: channel.Key): framer.SubscribeRequest;

  /** Takes a snapshot that changed, and notifies when the source's value did. */
  protected abstract receive(snapshot: framer.Snapshot): void;

  /** Drops the samples that the source keeps. */
  protected clear(): void {}

  /** @returns the snapshot of the channel, or null before the source subscribes. */
  protected read(): framer.Snapshot | null {
    if (!this.valid) void this.resolve();
    if (this.subscription == null || this.key == null) return null;
    return this.subscription.value(this.key);
  }

  /** The status of the source before it subscribes. */
  protected get pending(): cstatus.Status {
    return sourceStatus(this.loading, this.failures);
  }

  override cleanup(): void {
    this.generation++;
    this.retryNotifier.notify();
    this.close();
    this.unwatch?.();
    this.unwatch = null;
    this.valid = false;
    this.loading = true;
    this.failures.reset();
  }

  private close(): void {
    this.subscription?.close();
    this.subscription = null;
    this.key = null;
    this.clear();
  }

  // Stops streaming a channel the Core deleted. The source stays valid, so it never
  // retrieves the channel again.
  private delete(): void {
    this.close();
    this.loading = false;
    this.failures.delete();
    this.observer.notify();
  }

  /**
   * Never rejects. A connectivity failure retries under the breaker, and a definitive
   * rejection parks the source. Every distinct failure reaches onStatusChange, except
   * a deleted channel, which posts nothing.
   */
  private async resolve(): Promise<void> {
    const generation = this.generation;
    this.valid = true;
    const { client } = this;
    if (client == null) {
      this.loading = false;
      this.onStatusChange?.(DISCONNECTED_STATUS);
      return;
    }
    let ch: channel.Channel | undefined;
    while (ch == null)
      try {
        ch = await client.channels.retrieve(this.props.channel);
      } catch (e) {
        if (generation !== this.generation) return;
        const deleted = this.failures.report(e, this.failure);
        // Retries never hold loading, so a failure wakes observers of the status.
        if (this.loading || deleted) {
          this.loading = false;
          this.observer.notify();
        }
        if (deleted || framer.retry.isDefinitive(e) || !(await this.breaker.wait()))
          return;
        if (generation !== this.generation) return;
      }
    if (generation !== this.generation) return;
    this.breaker.reset();
    const failed = this.failures.status != null;
    this.failures.reset();
    const { key } = ch;
    const subscription = client.feed.subscribe(this.request(key));
    [this.subscription, this.key, this.labels] = [subscription, key, ch.units];
    // Listeners heard of the failure, and a channel with no samples never notifies.
    if (failed) this.observer.notify();
    const live = client.channels.watch(key);
    this.unwatch = live.onChange((r) => {
      if (query.Deleted.matches(r)) return this.delete();
      const labels = labelsOf(r, this.labels);
      if (labels === this.labels) return;
      this.labels = labels;
      this.observer.notify();
    });
    // The Core can change or delete the channel between its retrieval and the watch.
    const latest = live.getCached();
    if (query.Deleted.matches(latest)) return this.delete();
    this.labels = labelsOf(latest, this.labels);
    subscription.onChange(() => {
      const snapshot = subscription.value(key);
      if (this.failures.observe(snapshot.status)) return this.delete();
      this.receive(snapshot);
    });
  }
}

/** A source of the newest sample of a channel, converted to V. */
abstract class ChannelValue<V, P extends z.ZodType<StreamChannelValueProps>>
  extends ChannelSubscriber<P>
  implements Source<V>
{
  protected readonly failure = "Failed to stream channel value";

  private converted: Converted<V> | null = null;
  // notified is the value listeners last heard of. A read can convert a new sample
  // before the subscription's notice runs.
  private notified: Converted<V> | null = null;

  /** The value of a channel with no samples. */
  protected abstract readonly empty: V;

  /** Converts the newest sample of a series that has one. */
  protected abstract convert(series: Series): V;

  /** Takes each value that listeners are about to hear of. */
  protected arrive(_value: V, _appended?: number): void {}

  /** The series that holds the newest sample. Undefined while there is none. */
  protected get newestSeries(): Series | undefined {
    return this.converted?.series;
  }

  value(): Result<V> {
    if (primitive.isZero(this.props.channel)) return success(this.empty);
    const snapshot = this.read();
    if (snapshot == null) return { data: this.empty, status: this.pending };
    this.track(snapshot);
    const { status, end, appended } = snapshot;
    return { data: this.newest, status, end, appended };
  }

  private get newest(): V {
    return this.converted == null ? this.empty : this.converted.value;
  }

  protected request(key: channel.Key): framer.SubscribeRequest {
    return { keys: [key], limit: { variant: "latest", count: 1 } };
  }

  // A history change that rewrites the newest sample notifies too, so the value
  // redraws. Consumers that count arrivals compare its appended count.
  protected receive(snapshot: framer.Snapshot): void {
    this.track(snapshot);
    if (this.converted === this.notified) return;
    this.notified = this.converted;
    this.arrive(this.newest, snapshot.appended);
    this.observer.notify();
  }

  protected override clear(): void {
    this.converted = null;
    this.notified = null;
  }

  // Converts the newest sample when its series or length changes, since a string
  // conversion scans the series. A successful read with no samples, as after a delete,
  // clears it.
  private track({ series, status }: framer.Snapshot): void {
    const last = series.series.at(-1);
    if (last == null || last.length === 0) {
      if (status.variant === "success") this.converted = null;
      return;
    }
    const prev = this.converted;
    if (prev?.series === last && prev.length === last.length) return;
    this.converted = { series: last, length: last.length, value: this.convert(last) };
  }
}

const newestNumber = (series: Series, shortest: boolean = false): number => {
  const { dataType } = series;
  const isText =
    dataType.equals(DataType.BYTES) || (shortest && dataType.equals(DataType.FLOAT32));
  return Number(isText ? series.asString(-1, true) : series.at(-1, true));
};

const channelNumberPropsZ = streamChannelValuePropsZ.extend({
  /** How many of the last samples to average. Below 2, the newest sample shows. */
  rollingAverage: z.number().default(1),
  /**
   * The unit to show the number in. Empty, or text that names no unit, keeps the unit
   * of the sample.
   */
  units: z.string().default(""),
  /**
   * True to read the number that a person sent, 4.2 and not 4.199999809265137. It drops
   * the digits that a float32 and a conversion add.
   */
  shortest: z.boolean().default(false),
});

/**
 * A source of the newest sample of a channel as a number, or of the average of its last
 * samples. A boolean reads as 0 or 1, an int64 as its nearest number, and bytes as the
 * number that their text spells. It converts by the unit of the samples, never by the
 * unit on the channel, which can change before the samples do.
 */
class ChannelNumber extends ChannelValue<number, typeof channelNumberPropsZ> {
  static readonly TYPE = "stream-channel-value";
  schema = channelNumberPropsZ;
  protected readonly empty = NaN;

  // The last samples that arrived, in the unit of windowUnit. A NaN enters like any
  // other, so the average reports it until it leaves.
  private readonly window: number[] = [];
  private windowUnit?: channel.UnitKey;
  // The appended count of the newest sample in window.
  private counted?: number;
  // The last answer of show, and what it was for.
  private shown?: { recorded: string; asked: string; result: unit.Shown };

  /** Takes a new average or unit in place. */
  update(props: unknown): boolean {
    const next = this.parseProps(props);
    const { channel, shortest } = this.props;
    if (next.channel !== channel || next.shortest !== shortest) return false;
    this.setProps(next);
    this.trim();
    return true;
  }

  override value(): Result<number> {
    const result = super.value();
    const { newestSeries: newest, window } = this;
    if (newest == null) return result;
    if (
      this.props.rollingAverage > 1 &&
      window.length > 0 &&
      this.windowUnit === newest.unitKey &&
      !isNaN(result.data)
    )
      result.data = math.mean(window);
    const { unit, conversion, mismatched } = this.show(unitOf(newest, this.labels));
    if (conversion != null) result.data = this.toShown(conversion, result.data, newest);
    result.unit = unit;
    result.converted = conversion != null;
    result.mismatched = mismatched;
    return result;
  }

  private toShown(
    conversion: unit.Conversion,
    value: number,
    { dataType }: Series,
  ): number {
    if (!this.props.shortest) return conversion.value(value);
    return dataType.equals(DataType.FLOAT32)
      ? conversion.float32Setting(value)
      : conversion.setting(value);
  }

  private show(recorded: string): unit.Shown {
    const { units: asked } = this.props;
    if (this.shown?.recorded !== recorded || this.shown.asked !== asked)
      this.shown = { recorded, asked, result: unit.show(recorded, asked) };
    return this.shown.result;
  }

  protected convert(series: Series): number {
    return newestNumber(series, this.props.shortest);
  }

  // A rewrite of the newest sample keeps the appended count, and adds no sample.
  protected override arrive(value: number, appended?: number): void {
    // Numbers in two units have no average.
    const unitKey = this.newestSeries?.unitKey;
    if (unitKey !== this.windowUnit) this.clearWindow();
    this.windowUnit = unitKey;
    if (appended != null) {
      if (this.counted != null && appended <= this.counted) return;
      this.counted = appended;
    }
    this.window.push(value);
    this.trim();
  }

  protected override clear(): void {
    super.clear();
    this.clearWindow();
  }

  private clearWindow(): void {
    this.window.length = 0;
    this.counted = undefined;
  }

  private trim(): void {
    const size = Math.max(this.props.rollingAverage, 1);
    while (this.window.length > size) this.window.shift();
  }
}

/**
 * A source of the newest sample of a channel as text. It keeps the text of a data type
 * of variable density, which a number would lose.
 */
class ChannelText extends ChannelValue<string, typeof streamChannelValuePropsZ> {
  static readonly TYPE = "stream-channel-string-value";
  schema = streamChannelValuePropsZ;
  protected readonly empty = "";

  protected convert(series: Series): string {
    return series.asString(-1, true);
  }
}

const channelSamplePropsZ = streamChannelValuePropsZ.extend({
  /** The unit to give a number in. Empty keeps the unit of the sample. */
  units: z.string().default(""),
});

/**
 * A source of the newest sample of a channel of any data type: text for one of variable
 * density, and a number for any other.
 */
class ChannelSample extends ChannelValue<number | string, typeof channelSamplePropsZ> {
  static readonly TYPE = "stream-channel-sample";
  schema = channelSamplePropsZ;
  protected readonly empty = "";

  override value(): Result<number | string> {
    const result = super.value();
    const { newestSeries: newest } = this;
    if (newest == null || typeof result.data === "string") return result;
    const { conversion } = unit.show(unitOf(newest, this.labels), this.props.units);
    if (conversion != null) result.data = conversion.value(result.data);
    return result;
  }

  protected convert(series: Series): number | string {
    return series.dataType.isVariable
      ? series.asString(-1, true)
      : newestNumber(series);
  }
}

// How many of the newest samples tell how often a channel sends.
const SPACING_SAMPLES = 100;

// Returns the second longest gap between the stamps, or the only one. One long gap is
// an outage, and one that comes back is how the channel sends.
const usualGap = (time: MultiSeries): number => {
  const stamps = [...time.as("bigint")].slice(-SPACING_SAMPLES);
  const gaps = stamps.slice(1).map((stamp, i) => Number(stamp - stamps[i]));
  const [longest = 0, second = longest] = gaps.sort((a, b) => b - a);
  return second;
};

/**
 * A source of the usual time between the newest samples of a channel, in nanoseconds,
 * and of the end of the newest one. The time is 0 for a channel with fewer than two
 * samples. It loads until the stamps of the samples are there.
 */
class ChannelSpacing
  extends ChannelSubscriber<typeof streamChannelValuePropsZ>
  implements Source<number>
{
  static readonly TYPE = "channel-spacing";
  schema = streamChannelValuePropsZ;
  protected readonly failure = "Failed to read channel data";

  value(): Result<number> {
    if (primitive.isZero(this.props.channel)) return success(0);
    const snapshot = this.read();
    if (snapshot == null) return { data: 0, status: this.pending };
    const { series, time, end, reading, status } = snapshot;
    const isUnstamped = series.length > 0 && time == null;
    const isLoading = status.variant !== "error" && (reading === true || isUnstamped);
    return {
      data: time == null ? 0 : usualGap(time),
      status: isLoading ? LOADING_STATUS : status,
      end,
    };
  }

  protected request(key: channel.Key): framer.SubscribeRequest {
    return { keys: [key], limit: { variant: "latest", count: SPACING_SAMPLES } };
  }

  protected receive(): void {
    this.observer.notify();
  }
}

const channelPointsPropsZ = z.object({
  channel: z.number().or(z.string()),
  /** A fixed range, or a span that ends at the newest sample. */
  window: windowZ,
  aggregation: aggregationZ,
  /** The unit to serve the points in. Empty serves them as they were recorded. */
  units: z.string().default(""),
});

export type ChannelPointsProps = z.input<typeof channelPointsPropsZ>;

// Returns the points of a snapshot in one unit. Points in a unit that does not convert
// to it are left out, and points with no unit stay as they are.
const inUnit = (
  { series, time }: Pick<framer.Snapshot, "series" | "time">,
  units: string,
  labels?: UnitLabels,
): Pick<framer.Snapshot, "series" | "time"> => {
  const shown = series.series.map((s) => unit.show(unitOf(s, labels), units));
  if (shown.every(({ conversion, mismatched }) => conversion == null && !mismatched))
    return { series, time };
  const [converted, stamps]: [Series[], Series[]] = [[], []];
  series.series.forEach((s, i) => {
    const { conversion, mismatched, unit: to } = shown[i];
    if (mismatched) return;
    if (time != null) stamps.push(time.series[i]);
    converted.push(
      conversion == null
        ? s
        : new Series({
            data: (s.data as Float64Array).map((v) => conversion.value(v)),
            dataType: DataType.FLOAT64,
            timeRange: s.timeRange,
            unit: to,
          }),
    );
  });
  return {
    series: new MultiSeries(converted),
    time: time == null ? undefined : new MultiSeries(stamps),
  };
};

/**
 * A series source that serves a channel across its window as about the points that
 * value() asks for, for any window. It takes no bounds, and keeps no raw sample.
 */
class ChannelPoints
  extends ChannelSubscriber<typeof channelPointsPropsZ>
  implements SeriesSource
{
  static readonly TYPE = "channel-points";
  schema = channelPointsPropsZ;
  protected readonly failure = "Failed to read channel data";

  private count = DEFAULT_POINTS;

  /** Takes a new window, aggregation, or unit in place. */
  update(props: unknown): boolean {
    const next = this.parseProps(props);
    if (next.channel !== this.props.channel) return false;
    this.setProps(next);
    if (this.key != null) this.subscription?.update(this.request(this.key));
    return true;
  }

  value({ points = this.count }: ValueProps = {}): Result<
    [bounds.Bounds, MultiSeries]
  > {
    if (points !== this.count) {
      this.count = points;
      if (this.key != null) this.subscription?.update(this.request(this.key));
    }
    const empty: [bounds.Bounds, MultiSeries] = [bounds.INVALID, new MultiSeries()];
    if (primitive.isZero(this.props.channel)) return success(empty);
    const snapshot = this.read();
    if (snapshot == null) return { data: empty, status: this.pending };
    const { status, end } = snapshot;
    const { aggregation, units } = this.props;
    const { series, time } = inUnit(snapshot, units, this.labels);
    return { data: [series.bounds, series], time, status, end, aggregation };
  }

  protected request(key: channel.Key): framer.PointsRequest {
    const { window, aggregation } = this.props;
    return {
      keys: [key],
      window,
      limit: { variant: "points", count: this.count, aggregation },
    };
  }

  protected receive(): void {
    this.observer.notify();
  }
}

type SelectedChannelProperties = Pick<channel.Payload, "key" | "dataType" | "units">;

const channelDataPropsZ = z.object({
  channel: z.number().or(z.string()),
  /** True when the source serves the time of the channel's samples, not the samples. */
  time: z.boolean().default(false),
  /** The line's x channel, or zero when x is the time of the line's y channel. */
  xChannel: z.number().or(z.string()).default(0),
  /** The home view: a fixed range, or a span that ends at the newest sample. */
  window: windowZ,
  aggregation: aggregationZ.default("min_max"),
});

export type ChannelDataProps = z.input<typeof channelDataPropsZ>;

// Returns the time range of a view, or undefined for a view with no finite span.
const viewRange = (view: bounds.Bounds): TimeRange | undefined => {
  if (!bounds.isFinite(view) || bounds.span(view) <= 0) return undefined;
  const { lower, upper } = view;
  return new TimeRange(
    BigInt(Math.max(Math.floor(lower), 0)),
    BigInt(Math.ceil(upper)),
  );
};

// Returns the time range of a span, or undefined for a span with no finite edge.
const spanRange = (span: bounds.Bounds): TimeRange | undefined => {
  const { lower, upper } = span;
  if (!Number.isFinite(lower) && !Number.isFinite(upper)) return undefined;
  return new TimeRange(
    Number.isFinite(lower) ? BigInt(Math.max(Math.floor(lower), 0)) : TimeStamp.MIN,
    Number.isFinite(upper) ? BigInt(Math.ceil(upper)) : TimeStamp.MAX,
  );
};

// Acquires each series of next, then releases each series of prev, so a series in both
// keeps its GPU buffer.
const swap = (
  next: (MultiSeries | undefined)[],
  prev: (MultiSeries | undefined)[],
): void => {
  next.forEach((m) => m?.series.forEach((s) => s.acquire()));
  prev.forEach((m) => m?.series.forEach((s) => s.release()));
};

/**
 * A series source that draws a channel across the view passed to value(), or across
 * the home view when none is passed. A live line draws its newest samples at full
 * resolution. An xy line draws its home view reduced with decimate.
 */
export class ChannelData
  extends AbstractSource<typeof channelDataPropsZ>
  implements SeriesSource
{
  static readonly TYPE = "channel-data";
  schema = channelDataPropsZ;

  private readonly client: Client | null;
  private readonly onStatusChange?: status.Adder;
  private generation = 0;
  private valid = false;
  private channel: SelectedChannelProperties | null = null;
  // xy is true when the line has an x channel.
  private xy = false;
  private points = DEFAULT_POINTS;
  // draw serves the samples the line draws, and bounds the min_max samples that bound a
  // line that is not xy. Each status is the last one its subscription served.
  private draw: framer.Subscription | null = null;
  private drawStatus?: cstatus.Status;
  private bounds: framer.Subscription | null = null;
  private boundsStatus?: cstatus.Status;
  // The view, points, and settling of the draw's last request, and the view and points
  // of the bounds' last request. An equal read sends no request.
  private drawView?: bounds.Bounds;
  private drawPoints = 0;
  private drawSettling = false;
  private drawSpan?: bounds.Bounds;
  private boundsView?: bounds.Bounds;
  private boundsPoints = 0;
  // boundsRead is true when a bounds read ran since the last draw.
  private boundsRead = false;
  // back serves the samples before the draw's first sample, read up to its stamp, and
  // backAsked is true when a value call asked for them since the last draw. lookBack is
  // the last look-back that back served, and the source holds its series.
  private back: framer.Subscription | null = null;
  private backFirst: bigint | null = null;
  private backCount = 0;
  private backAsked = false;
  private lookBack: LookBack | undefined = undefined;
  // streaming is true when the last snapshot said the window takes streamed samples.
  private streaming = false;
  // drawn holds the series that the last draw snapshot serves, and drawnTime holds
  // their time. The line buffers them to the GPU, and releasing a series' last
  // reference frees its buffer.
  private drawn = new MultiSeries();
  private drawnTime: MultiSeries | undefined = undefined;
  // loading is true until the channel resolves or its retrieval fails.
  private loading = true;
  private readonly failures: FailureReporter;
  private readonly retryNotifier = new sync.Notifier();
  private readonly breaker: breaker.Breaker;
  private unwatch: destructor.Destructor | null = null;

  constructor(
    client: Client | null,
    props: unknown,
    options?: CreateOptions,
    breakerConfig?: breaker.Config,
  ) {
    super(props);
    this.client = client;
    this.onStatusChange = options?.onStatusChange;
    this.failures = new FailureReporter(options?.onStatusChange);
    this.breaker = framer.retry.createBreaker(this.retryNotifier, breakerConfig);
  }

  /**
   * Takes props that draw the same channels in place, so the line keeps its samples
   * while those of a new window or aggregation load.
   */
  update(props: unknown): boolean {
    const next = this.parseProps(props);
    const { channel, time, xChannel } = this.props;
    if (next.channel !== channel || next.time !== time || next.xChannel !== xChannel)
      return false;
    this.setProps(next);
    const key = this.channel?.key;
    if (key == null) return true;
    this.draw?.update(
      this.drawRequest(key, this.drawView, this.drawSettling, this.drawSpan),
    );
    this.bounds?.update(this.boundsRequest(key, this.boundsView));
    return true;
  }

  private get live(): boolean {
    return this.props.window.variant === "dynamic";
  }

  value({
    bounds: view,
    points,
    extremesKept = false,
    span,
    lookBack,
  }: ValueProps = {}): Result<[bounds.Bounds, MultiSeries]> {
    if (points != null) this.points = points;
    if (primitive.isZero(this.props.channel))
      return success([bounds.INVALID, new MultiSeries()]);
    if (!this.valid) void this.resolve();
    const { client, channel: ch } = this;
    if (client == null || ch == null)
      return this.unread(sourceStatus(this.loading, this.failures));
    if (lookBack != null) this.backAsked = true;
    const snapshot =
      extremesKept && !this.xy
        ? this.readBounds(client, ch.key, view)
        : this.readDraw(client, ch.key, view, points != null, span);
    const { end, streaming, stretches } = snapshot;
    this.streaming = streaming === true;
    const status = this.status();
    if (this.failures.observe(status)) {
      this.drop();
      return this.unread(DELETED_STATUS);
    }
    const { time } = this.props;
    const series = this.served(snapshot);
    const timestamps = (time || ch.dataType.equals(DataType.TIMESTAMP)) && !this.xy;
    // The Core finds time in a clock by binary search, so its samples ascend.
    return {
      data: [timestamps ? this.windowBounds(end) : series.bounds, series],
      status,
      aggregation: this.aggregation(),
      stamps:
        time || (series.length > 0 && series.series.every((s) => s.clock === ch.key)),
      edge: timestamps ? this.edge() : undefined,
      stretches,
      labels: ch.units,
      time: snapshot.time,
      end,
      streaming: this.takesSamples,
      lookBack:
        lookBack == null
          ? undefined
          : this.readLookBack(client, ch.key, snapshot, lookBack),
    };
  }

  // The result of a source that reads no channel.
  private unread(status: cstatus.Status): Result<[bounds.Bounds, MultiSeries]> {
    return {
      data: [bounds.INVALID, new MultiSeries()],
      status,
      aggregation: this.aggregation(),
      streaming: this.takesSamples,
    };
  }

  // Whether the window can still take samples. A snapshot does not say it for a channel
  // that is deleted or never loaded.
  private get takesSamples(): boolean {
    if (this.live) return true;
    const now = this.client?.now() ?? TimeStamp.now();
    return resolveWindow(this.props.window, now).end.after(now);
  }

  // A read with points draws its view. Bounds with no points come while a zoom settles,
  // so they draw the view from the samples held. Any other read serves what the line
  // drew last.
  private readDraw(
    client: Client,
    key: channel.Key,
    view: bounds.Bounds | undefined,
    draws: boolean,
    span: bounds.Bounds | undefined,
  ): framer.Snapshot {
    const settling = !draws && view != null;
    const target = draws || settling ? view : undefined;
    const targetSpan = draws || settling ? span : undefined;
    if (
      this.draw == null ||
      ((draws || settling) && this.drawChanged(target, settling, targetSpan))
    ) {
      const request = this.drawRequest(key, target, settling, targetSpan);
      if (this.draw == null) this.draw = this.subscribe(client, request);
      else this.draw.update(request);
      this.drawView = target && { ...target };
      this.drawPoints = this.points;
      this.drawSettling = settling;
      this.drawSpan = targetSpan && { ...targetSpan };
    }
    // A line that stops reading its bounds or look-back closes them at its next draw.
    if (draws) {
      if (!this.boundsRead) this.closeBounds();
      if (!this.backAsked) this.closeLookBack();
      this.boundsRead = false;
      this.backAsked = false;
    }
    const snapshot = this.draw.value(key);
    this.drawStatus = snapshot.status;
    this.hold(this.served(snapshot), snapshot.time);
    return snapshot;
  }

  // Returns the series of the snapshot that the source serves: its samples, or their
  // time, which is empty while unknown.
  private served({ series, time }: framer.Snapshot): MultiSeries {
    if (!this.props.time) return series;
    return time ?? new MultiSeries();
  }

  private drawChanged(
    view: bounds.Bounds | undefined,
    settling: boolean,
    span: bounds.Bounds | undefined,
  ): boolean {
    const last = this.drawView;
    return (
      settling !== this.drawSettling ||
      this.points !== this.drawPoints ||
      view?.lower !== last?.lower ||
      view?.upper !== last?.upper ||
      span?.lower !== this.drawSpan?.lower ||
      span?.upper !== this.drawSpan?.upper
    );
  }

  private drawRequest(
    key: channel.Key,
    view: bounds.Bounds | undefined,
    settling: boolean,
    span: bounds.Bounds | undefined,
  ): framer.PlotRequest {
    const { window, aggregation } = this.props;
    if (this.xy)
      return {
        keys: [key],
        window,
        limit: { variant: "plot", count: this.points, aggregation: "decimate" },
      };
    const limit: framer.PlotLimit = {
      variant: "plot",
      count: this.points,
      aggregation,
    };
    const range = view == null ? undefined : viewRange(view);
    if (range != null) limit.view = range;
    const boundary = span == null ? undefined : spanRange(span);
    if (boundary != null) limit.bound = boundary;
    if (settling) limit.settling = true;
    return { keys: [key], window, limit };
  }

  // Reads the samples that bound the view the caller passes, or the home view when it
  // passes none, reduced with min_max so they keep the extremes that other aggregations
  // drop. A line can draw past its window, so the view can too. The draw serves until
  // the first ones load.
  private readBounds(
    client: Client,
    key: channel.Key,
    view: bounds.Bounds | undefined,
  ): framer.Snapshot {
    this.boundsRead = true;
    const range = view == null ? undefined : viewRange(view);
    const target = range == null ? undefined : view;
    if (
      this.bounds == null ||
      this.points !== this.boundsPoints ||
      !bounds.equals(target, this.boundsView)
    ) {
      const request = this.boundsRequest(key, target);
      if (this.bounds == null) this.bounds = this.subscribe(client, request);
      else this.bounds.update(request);
      this.boundsView = target && { ...target };
      this.boundsPoints = this.points;
    }
    let snapshot = this.bounds.value(key);
    if (snapshot.status.variant === "loading" && snapshot.series.length === 0)
      snapshot = this.draw?.value(key) ?? snapshot;
    this.boundsStatus = snapshot.status;
    return snapshot;
  }

  private boundsRequest(
    key: channel.Key,
    view: bounds.Bounds | undefined,
  ): framer.PlotRequest {
    const limit: framer.PlotLimit = {
      variant: "plot",
      count: this.points,
      aggregation: this.props.aggregation,
      extremesKept: true,
    };
    const range = view == null ? undefined : viewRange(view);
    if (range != null) limit.view = range;
    return { keys: [key], window: this.props.window, limit };
  }

  // Reads the count samples before the draw's first sample, up to its stamp, so they
  // never hold a sample the draw holds. It reads again when that sample changes, and
  // serves the last look-back until that read lands.
  private readLookBack(
    client: Client,
    key: channel.Key,
    { time }: framer.Snapshot,
    count: number,
  ): LookBack | undefined {
    const first = time?.series.find((s) => s.length > 0);
    if (first == null) return undefined;
    const stamp = (first.data as BigInt64Array)[0];
    if (this.back == null || stamp !== this.backFirst || count !== this.backCount) {
      const request: framer.LatestRequest = {
        keys: [key],
        window: staticWindow(new TimeRange(TimeStamp.MIN, new TimeStamp(stamp))),
        limit: { variant: "latest", count },
      };
      if (this.back == null) this.back = this.subscribe(client, request);
      else this.back.update(request);
      [this.backFirst, this.backCount] = [stamp, count];
    }
    const { series, time: backTime, status } = this.back.value(key);
    if (
      status.variant === "success" &&
      backTime != null &&
      (this.lookBack?.data !== series || this.lookBack.time !== backTime)
    )
      this.holdLookBack({ data: series, time: backTime, end: new TimeStamp(stamp) });
    return this.lookBack;
  }

  private closeLookBack(): void {
    this.back?.close();
    this.back = null;
    this.backFirst = null;
    this.holdLookBack(undefined);
  }

  private closeBounds(): void {
    this.bounds?.close();
    this.bounds = null;
    this.boundsStatus = undefined;
  }

  private subscribe(
    client: Client,
    request: framer.SubscribeRequest,
  ): framer.Subscription {
    const subscription = client.feed.subscribe(request);
    subscription.onChange(() => this.observer.notify());
    return subscription;
  }

  private hold(series: MultiSeries, time: MultiSeries | undefined): void {
    if (series === this.drawn && time === this.drawnTime) return;
    swap([series, time], [this.drawn, this.drawnTime]);
    [this.drawn, this.drawnTime] = [series, time];
  }

  private holdLookBack(lookBack: LookBack | undefined): void {
    swap([lookBack?.data, lookBack?.time], [this.lookBack?.data, this.lookBack?.time]);
    this.lookBack = lookBack;
  }

  private status(): cstatus.Status {
    return cstatus.worst(this.drawStatus, this.boundsStatus) ?? LOADING_STATUS;
  }

  private aggregation(): Aggregation {
    return this.xy ? "decimate" : this.props.aggregation;
  }

  // A window that streams ends at the channel's newest sample, so one with none has no
  // bounds. A static window that stopped streaming resolves the same at any time.
  private windowBounds(end: TimeStamp | undefined): bounds.Bounds {
    const { window } = this.props;
    if (!this.live && !this.streaming)
      return resolveWindow(window, TimeStamp.ZERO).numericBounds;
    if (end == null) return bounds.INVALID;
    const home = resolveWindow(window, end);
    if (this.live) return home.numericBounds;
    return new TimeRange(home.start, TimeStamp.min(home.end, end)).numericBounds;
  }

  // A dynamic window keeps its span as samples arrive. A static window that streams
  // keeps its start.
  private edge(): Edge | undefined {
    if (this.live) return "rolling";
    return this.streaming ? "growing" : undefined;
  }

  /**
   * Never rejects. A connectivity failure retries under the breaker, and a definitive
   * rejection parks the source. Every distinct failure reaches onStatusChange, except
   * a deleted channel, which posts nothing.
   */
  private async resolve(): Promise<void> {
    const generation = this.generation;
    this.valid = true;
    const { client } = this;
    if (client == null) {
      this.loading = false;
      this.onStatusChange?.(DISCONNECTED_STATUS);
      return this.observer.notify();
    }
    const { channel, xChannel } = this.props;
    while (generation === this.generation)
      try {
        const { key, dataType, units } = await client.channels.retrieve(channel);
        if (generation !== this.generation) return;
        this.channel = { key, dataType, units };
        this.xy = !primitive.isZero(xChannel);
        this.breaker.reset();
        this.failures.reset();
        const live = client.channels.watch(key);
        this.unwatch = live.onChange((r) => {
          if (query.Deleted.matches(r)) return this.delete();
          const units = labelsOf(r, this.channel?.units);
          if (this.channel == null || units === this.channel.units) return;
          this.channel.units = units;
          this.observer.notify();
        });
        // The Core can change or delete the channel between its retrieval and the
        // watch.
        const latest = live.getCached();
        if (query.Deleted.matches(latest)) return this.delete();
        this.channel.units = labelsOf(latest, units);
        return this.observer.notify();
      } catch (e) {
        if (generation !== this.generation) return;
        const deleted = this.failures.report(e, "Failed to read channel data");
        // Retries never hold loading, so a failure wakes observers of the status.
        if (this.loading || deleted) {
          this.loading = false;
          this.observer.notify();
        }
        if (deleted || framer.retry.isDefinitive(e) || !(await this.breaker.wait()))
          return;
      }
  }

  // Stops reading a channel the Core deleted, and drops its samples. The source stays
  // valid, so it never retrieves the channel again.
  private delete(): void {
    this.drop();
    this.observer.notify();
  }

  private drop(): void {
    this.release();
    this.loading = false;
    this.failures.delete();
  }

  private release(): void {
    this.unwatch?.();
    this.unwatch = null;
    this.draw?.close();
    this.draw = null;
    this.drawStatus = undefined;
    this.closeBounds();
    this.boundsRead = false;
    this.closeLookBack();
    this.backAsked = false;
    this.streaming = false;
    this.hold(new MultiSeries(), undefined);
    this.channel = null;
  }

  override cleanup(): void {
    this.generation++;
    this.retryNotifier.notify();
    this.release();
    this.valid = false;
    this.loading = true;
    this.failures.reset();
  }
}

type Create = (
  client: Client | null,
  props: unknown,
  options?: CreateOptions,
  breakerConfig?: breaker.Config,
) => Telem;

const REGISTRY: Record<string, Create> = {
  [ChannelPoints.TYPE]: (client, props, options, breakerConfig) =>
    new ChannelPoints(client, props, options, breakerConfig),
  [ChannelData.TYPE]: (client, props, options, breakerConfig) =>
    new ChannelData(client, props, options, breakerConfig),
  [ChannelNumber.TYPE]: (client, props, options, breakerConfig) =>
    new ChannelNumber(client, props, options, breakerConfig),
  [ChannelText.TYPE]: (client, props, options, breakerConfig) =>
    new ChannelText(client, props, options, breakerConfig),
  [ChannelSample.TYPE]: (client, props, options, breakerConfig) =>
    new ChannelSample(client, props, options, breakerConfig),
  [ChannelSpacing.TYPE]: (client, props, options, breakerConfig) =>
    new ChannelSpacing(client, props, options, breakerConfig),
};

export class RemoteFactory {
  type = "remote";
  private readonly client: Client | null;
  private readonly breakerConfig?: breaker.Config;
  constructor(client: Client | null, breakerConfig?: breaker.Config) {
    this.client = client;
    this.breakerConfig = breakerConfig;
  }

  create(spec: Spec, options?: CreateOptions): Telem | null {
    return (
      REGISTRY[spec.type]?.(this.client, spec.props, options, this.breakerConfig) ??
      null
    );
  }
}

export const channelData = (props: ChannelDataProps): SeriesSourceSpec => ({
  type: ChannelData.TYPE,
  props,
  variant: "source",
  valueType: "series",
});

/** @returns the spec of a source that serves the time of the samples of y. */
export const timeOf = (y: ChannelDataProps): SeriesSourceSpec =>
  channelData({ ...y, time: true });

/** @returns the spec of a source that serves the channel as a few points. */
export const channelPoints = (props: ChannelPointsProps): SeriesSourceSpec => ({
  type: ChannelPoints.TYPE,
  props,
  variant: "source",
  valueType: "series",
});

export const streamChannelValue = (
  props: z.input<typeof channelNumberPropsZ>,
): NumberSourceSpec => ({
  type: ChannelNumber.TYPE,
  props,
  variant: "source",
  valueType: "number",
});

export const streamChannelStringValue = (
  props: StreamChannelValueProps,
): StringSourceSpec => ({
  type: ChannelText.TYPE,
  props,
  variant: "source",
  valueType: "string",
});

/**
 * @returns the spec of a source of the newest sample of a channel, for a reader that
 * does not know the data type of the channel.
 */
export const streamChannelSample = (
  props: z.input<typeof channelSamplePropsZ>,
): Spec => ({
  type: ChannelSample.TYPE,
  props,
  variant: "source",
  valueType: "sample",
});

/**
 * @returns the spec of a source of the usual time between the newest samples of the
 * channel, in nanoseconds.
 */
export const channelSpacing = (props: StreamChannelValueProps): NumberSourceSpec => ({
  type: ChannelSpacing.TYPE,
  props,
  variant: "source",
  valueType: "number",
});

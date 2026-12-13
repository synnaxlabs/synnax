// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { status, ValidationError } from "@synnaxlabs/client";
import {
  type Aggregation,
  type bounds,
  type color,
  destructor,
  type MultiSeries,
  observe,
  TimeStamp,
  zod,
} from "@synnaxlabs/x";
import * as z from "zod";

const transferrable = z.instanceof(ArrayBuffer);

/**
 * Describes a telemetry source or sink on the worker thread. The main thread holds it
 * as a proxy for that telemetry.
 */
export const specZ = z.object({
  type: z.string(),
  variant: z.enum(["source", "sink", "source-transformer", "sink-transformer"]),
  valueType: z.string(),
  props: z.any(),
  transfer: z.array(transferrable).optional(),
});

export const sourceSpecZ = specZ.extend({ variant: z.literal("source") });
export const sinkSpecZ = specZ.extend({ variant: z.literal("sink") });
export const sourceTransformerSpecZ = specZ.extend({
  variant: z.literal("source-transformer"),
});
export const sinkTransformerSpecZ = specZ.extend({
  variant: z.literal("sink-transformer"),
});

/** See {@link specZ}. */
export type Spec = z.infer<typeof specZ>;

export type SourceSpec<V extends string> = z.infer<typeof sourceSpecZ> & {
  valueType: V;
};

export type SinkSpec<V extends string> = z.infer<typeof sinkSpecZ> & {
  valueType: V;
};

/**
 * How bounds that end at the newest sample move as samples arrive: rolling bounds keep
 * their span, and growing bounds keep their start.
 */
export type Edge = "rolling" | "growing";

export interface ValueProps {
  /**
   * The span of x the caller shows. A source that reads by span returns data for it,
   * and returns its home data when bounds are absent.
   */
  bounds?: bounds.Bounds;
  /**
   * About how many points the caller draws across bounds. A source reads nothing new
   * for bounds given without points.
   */
  points?: number;
  /** True when every sample must fall inside the bounds of the returned series. */
  extremesKept?: boolean;
  /**
   * The span of x the caller draws. A source that reads by span fetches no tiles wholly
   * outside it, but may return data that crosses its edges.
   */
  span?: bounds.Bounds;
  /**
   * How many samples before its first sample a channel source also returns, as lookBack
   * in its result. Each value call that wants them asks again.
   */
  lookBack?: number;
}

/** Samples of a channel before the first sample in a result's data, and their time. */
export interface LookBack {
  data: MultiSeries;
  time: MultiSeries;
  /**
   * The stamp the samples were read up to: that of the result's first sample at the
   * read. The channel can have samples from end up to the result's first sample now, so
   * the look-back gives no value at or after end.
   */
  end: TimeStamp;
}

export interface Telem {
  cleanup?: () => void;
  /**
   * Takes the props of a new spec of the same type in place.
   * @returns false when the telem cannot take them, so the caller creates it again.
   */
  update?: (props: unknown) => boolean;
}

/** The data of a source and the facts about it. */
export interface Result<V> {
  data: V;
  /**
   * loading while data the props need is in flight, error after a failure, and success
   * otherwise.
   */
  status: status.Status;
  /** The aggregation that reduced data, when the source reduces it. */
  aggregation?: Aggregation;
  /**
   * True when data holds stamps: each series ascends, and its value at a stamp is that
   * stamp.
   */
  stamps?: boolean;
  /** Set when the bounds in data end at the newest sample. */
  edge?: Edge;
  /** The end of the newest sample's span. */
  end?: TimeStamp;
  /**
   * The stretch of each series in data, in its order: the alignment number of its
   * samples on its clock. Undefined when one is unknown.
   */
  stretches?: bigint[];
  /**
   * The time of each series in data, in its order: one series of the same length per
   * series. Undefined when the time of one sample is unknown, or the channel has no
   * clock.
   */
  time?: MultiSeries;
  /**
   * The samples before the first sample in data that the props asked for, or the last
   * of them while a read for a new first sample loads. Undefined until the first read
   * lands, or when their time is unknown.
   */
  lookBack?: LookBack;
  /**
   * The count of samples that arrived at the source. A history change leaves it
   * unchanged, so a count that grows marks an arrival.
   */
  appended?: number;
}

const statusOf = (variant: status.Variant): status.Status => ({
  key: variant,
  name: "",
  variant,
  message: "",
  description: "",
  time: TimeStamp.ZERO,
  labels: [],
});

export const SUCCESS_STATUS: status.Status = statusOf("success");
export const LOADING_STATUS: status.Status = statusOf("loading");

/**
 * The status of a source whose channel the Core does not hold, as after a delete. A
 * transform passes it on, so a consumer compares a result's status to it.
 */
export const DELETED_STATUS: status.Status = {
  ...statusOf("warning"),
  key: "deleted",
  message: "Deleted channel",
};

/** @returns a result that holds data with a success status. */
export const success = <V>(data: V, end?: TimeStamp): Result<V> => ({
  data,
  status: SUCCESS_STATUS,
  end,
});

export interface Source<V> extends Telem, observe.Observable<void> {
  value: (props?: ValueProps) => Result<V>;
}

export interface Sink<V> extends Telem {
  set: (...values: V[]) => void;
}

export interface SourceTransformer<I, O> extends Telem, Source<O> {
  setSources: (sources: Record<string, Source<I>>) => void;
}

export interface SinkTransformer<I, O> extends Telem, Sink<I> {
  setSinks: (sinks: Record<string, Sink<O>>) => void;
}

export type SeriesSource = Source<[bounds.Bounds, MultiSeries]>;
export const seriesSourceSpecZ = sourceSpecZ.extend({ valueType: z.literal("series") });
export type SeriesSourceSpec = z.infer<typeof seriesSourceSpecZ>;

export type BooleanSource = Source<boolean>;
export const booleanSourceSpecZ = sourceSpecZ.extend({
  valueType: z.literal("boolean"),
});
export type BooleanSourceSpec = z.infer<typeof booleanSourceSpecZ>;

export type BooleanSink = Sink<boolean>;
export const booleanSinkSpecZ = sinkSpecZ.extend({ valueType: z.literal("boolean") });
export type BooleanSinkSpec = z.infer<typeof booleanSinkSpecZ>;

export type BooleanSinkTransformer = SinkTransformer<boolean, number>;
export const booleanSinkTransformerSpecZ = sinkTransformerSpecZ.extend({
  valueType: z.literal("boolean"),
});
export type BooleanSinkTransformerSpec = z.infer<typeof booleanSinkTransformerSpecZ>;

export type BooleanSourceTransformer = SourceTransformer<number, boolean>;
export const booleanSourceTransformerSpecZ = sourceTransformerSpecZ.extend({
  valueType: z.literal("boolean"),
});
export type BooleanSourceTransformerSpec = z.infer<
  typeof booleanSourceTransformerSpecZ
>;

export type NumberSource = Source<number>;
export const numberSourceSpecZ = sourceSpecZ.extend({ valueType: z.literal("number") });
export type NumberSourceSpec = z.infer<typeof numberSourceSpecZ>;

export type NumberSink = Sink<number>;
export const numberSinkSpecZ = sinkSpecZ.extend({ valueType: z.literal("number") });
export type NumberSinkSpec = z.infer<typeof numberSinkSpecZ>;

export type ColorSource = Source<color.Color>;
export const colorSourceSpecZ = sourceSpecZ.extend({ valueType: z.literal("color") });
export type ColorSourceSpec = z.infer<typeof colorSourceSpecZ>;

export type StatusSource<Details extends z.ZodType = z.ZodNever> = Source<
  status.Status<Details>
>;
export const statusSourceSpecZ = sourceSpecZ.extend({ valueType: z.literal("status") });
export type StatusSourceSpec = z.infer<typeof statusSourceSpecZ>;

export type StringSource = Source<string>;
export const stringSourceSpecZ = sourceSpecZ.extend({ valueType: z.literal("string") });
export type StringSourceSpec = z.infer<typeof stringSourceSpecZ>;

export type StringSink = Sink<string>;
export const stringSinkSpecZ = sinkSpecZ.extend({ valueType: z.literal("string") });
export type StringSinkSpec = z.infer<typeof stringSinkSpecZ>;

export abstract class Base<P extends z.ZodType> implements observe.Observable<void> {
  protected readonly observer = new observe.Observer<void>();
  private props_: z.infer<P> | undefined = undefined;
  private readonly uProps_: unknown | undefined = undefined;
  abstract schema: P;

  constructor(props: unknown) {
    this.uProps_ = props;
  }

  onChange(handler: observe.Handler<void>): destructor.Destructor {
    return this.observer.onChange(handler);
  }

  get props(): z.infer<P> {
    this.props_ ??= this.parseProps(this.uProps_);
    return this.props_;
  }

  protected parseProps(props: unknown): z.infer<P> {
    return zod.parse(this.schema, props, { label: "telemetry props" });
  }

  protected setProps(props: z.infer<P>): void {
    this.props_ = props;
  }

  cleanup(): void {}
}

export abstract class AbstractSource<P extends z.ZodType> extends Base<P> {}

export abstract class AbstractSink<P extends z.ZodType> extends Base<P> {}

export abstract class UnarySourceTransformer<I, O, P extends z.ZodType>
  extends AbstractSource<P>
  implements SourceTransformer<I, O>
{
  source_: Source<I> | undefined = undefined;

  private get source(): Source<I> {
    if (this.source_ == null)
      throw new ValidationError(
        `[UnarySourceTransformer] - expected source to exist, but none was found.`,
      );
    return this.source_;
  }

  value(): Result<O> {
    const result = this.source.value();
    return { ...result, data: this.transform(result.data) };
  }

  override onChange(handler: () => void): destructor.Destructor {
    return this.source.onChange(() => {
      if (this.shouldNotify(this.source.value())) handler();
    });
  }

  setSources(sources: Record<string, Source<I>>): void {
    this.source_ = Object.values(sources)[0];
  }

  protected shouldNotify(_: Result<I>): boolean {
    return true;
  }

  protected abstract transform(_: I): O;
}

export abstract class MultiSourceTransformer<I, O, P extends z.ZodType>
  extends AbstractSource<P>
  implements SourceTransformer<I, O>
{
  sources: Record<string, Source<I>> = {};

  /**
   * Reports the worst status and the newest end of the sources, and the sum of their
   * appended counts, or no count when any source has none.
   */
  value(): Result<O> {
    const data: Record<string, I> = {};
    let worst = SUCCESS_STATUS;
    let end: TimeStamp | undefined;
    let appended: number | undefined = 0;
    for (const [id, source] of Object.entries(this.sources)) {
      const result = source.value();
      data[id] = result.data;
      worst = status.worst(worst, result.status)!;
      if (result.end != null && (end == null || result.end.after(end)))
        end = result.end;
      appended =
        appended == null || result.appended == null
          ? undefined
          : appended + result.appended;
    }
    return { data: this.transform(data), status: worst, end, appended };
  }

  override onChange(handler: () => void): destructor.Destructor {
    const destructors = Object.values(this.sources).map((source) =>
      source.onChange(() => {
        if (this.shouldNotify()) handler();
      }),
    );
    return () => destructor.unwind(...destructors);
  }

  setSources(sources: Record<string, Source<I>>): void {
    this.sources = { ...this.sources, ...sources };
  }

  protected shouldNotify(): boolean {
    return true;
  }

  protected abstract transform(_: Record<string, I>): O;
}

export abstract class UnarySinkTransformer<I, O, P extends z.ZodType>
  extends Base<P>
  implements SinkTransformer<I, O>
{
  sinks: Record<string, Sink<O>> = {};

  private get sink(): Sink<O> {
    const [sink] = Object.values(this.sinks);
    if (sink == null)
      throw new ValidationError(
        `[UnarySinkTransformer] - expected sink to exist, but none was found.`,
      );
    return sink;
  }

  set(...values: I[]): void {
    return this.sink.set(...this.transform(...values));
  }

  setSinks(sinks: Record<string, Sink<O>>): void {
    this.sinks = { ...this.sinks, ...sinks };
  }

  protected abstract transform(..._: I[]): O[];
}

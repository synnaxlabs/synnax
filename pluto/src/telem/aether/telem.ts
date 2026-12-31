// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, status } from "@synnaxlabs/client";
import {
  type Aggregation,
  type bounds,
  type destructor,
  type MultiSeries,
  observe,
  type Series,
  TimeStamp,
  unit,
  zod,
} from "@synnaxlabs/x";
import * as z from "zod";

/**
 * Describes a telemetry source or sink on the worker thread. The main thread holds it
 * as a proxy for that telemetry.
 */
export const specZ = z.object({
  type: z.string(),
  variant: z.enum(["source", "sink"]),
  valueType: z.string(),
  props: z.any(),
});

export const sourceSpecZ = specZ.extend({ variant: z.literal("source") });
export const sinkSpecZ = specZ.extend({ variant: z.literal("sink") });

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

/** The text that each unit of a channel has now, by the key of the unit. */
export type UnitLabels = NonNullable<channel.Payload["units"]>;

/**
 * @returns the unit of the samples of series, empty when they have none. A corrected
 * label changes the text of a unit and never its key, so samples from before it take
 * the new text.
 */
export const unitOf = (series: Series, labels?: UnitLabels): string => {
  const label = labels?.[series.unitKey] ?? series.unit;
  return label === series.unit || unit.measures(series.dataType) ? label : "";
};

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
   * The unit that data is in, empty when it has none. Undefined when the source serves
   * no unit, or before its first sample.
   */
  unit?: string;
  /** True when data was converted from the unit of its samples. */
  converted?: boolean;
  /** The units of the channel, for a source that serves samples as recorded. */
  labels?: UnitLabels;
  /** True when data is not in the unit that the props ask for, as it cannot convert. */
  mismatched?: boolean;
  /** True while the window that the source serves can still take new samples. */
  streaming?: boolean;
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
  /**
   * Sets the value that ends a hold, such as the release of a momentary button. A sink
   * that drops old values never drops this one, or what the hold turned on stays on.
   */
  endHold: (value: V) => void;
}

export type SeriesSource = Source<[bounds.Bounds, MultiSeries]>;
export const seriesSourceSpecZ = sourceSpecZ.extend({ valueType: z.literal("series") });
export type SeriesSourceSpec = z.infer<typeof seriesSourceSpecZ>;

export type NumberSource = Source<number>;
export const numberSourceSpecZ = sourceSpecZ.extend({ valueType: z.literal("number") });
export type NumberSourceSpec = z.infer<typeof numberSourceSpecZ>;

export type NumberSink = Sink<number>;
export const numberSinkSpecZ = sinkSpecZ.extend({ valueType: z.literal("number") });
export type NumberSinkSpec = z.infer<typeof numberSinkSpecZ>;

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

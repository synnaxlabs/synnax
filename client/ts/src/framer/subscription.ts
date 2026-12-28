// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type {
  Aggregation,
  destructor,
  MultiSeries,
  StaticWindow,
  TimeRange,
  TimeStamp,
  Window,
} from "@synnaxlabs/x";

import type { channel } from "@/channel";
import type { status } from "@/status";

/**
 * Draws a channel across a window with about count points, live or stored. It reads the
 * window reduced, and folds the samples that stream after it into the same points. Each
 * point is a float64 at a fixed place in its span, not at the time of a sample.
 */
export interface PointsLimit {
  variant: "points";
  /**
   * About how many points to draw across the window. The window splits into equal spans
   * of time: one for each point, or for each two points of a min_max. A span with no
   * samples has no point. Finite and at least 1.
   */
  count: number;
  /** How a span reduces. A min_max gives its smallest sample, then its largest. */
  aggregation: Aggregation;
}

/**
 * Draws a channel across a view with about count points, and every raw sample near the
 * live end. Under a view, it also draws the stored sample in the bound nearest each
 * side of its tiles, so a line crosses a view that holds no sample.
 */
export interface PlotLimit {
  variant: "plot";
  /** About how many points to draw across the view. Finite and not negative. */
  count: number;
  aggregation: Aggregation;
  /** Reduces with min_max, so the bounds of the samples keep their extremes. */
  extremesKept?: boolean;
  /**
   * The range to draw, as when zoomed or panned. It may reach past a static window.
   * Defaults to the window.
   */
  view?: TimeRange;
  /**
   * The time the subscription may draw. It reads and draws only the tiles that overlap
   * it, but the stream and the raw samples at the edge of the window ignore it. A tile
   * that crosses an edge of the bound stays whole, so the caller clips its draw to the
   * bound. Defaults to no bound.
   */
  bound?: TimeRange;
  /** Draws the view from the samples held and reads none, as while a zoom moves. */
  settling?: boolean;
}

/** Keeps the newest count samples of each channel. */
export interface LatestLimit {
  variant: "latest";
  count: number;
}

/**
 * Gives the samples of each video channel in order, from a keyframe on. With no window,
 * it gives the live samples for one reader. A live sample is in one snapshot only, and
 * value returns the same snapshot until the channel changes. So a reader takes the
 * samples of a snapshot only when the snapshot is not the one it took last. Each live
 * channel has a stream of its own.
 */
export interface VideoLimit {
  variant: "video";
}

/** A request that draws its channels under a points limit. */
export interface PointsRequest {
  keys: channel.Key[];
  window: Window;
  limit: PointsLimit;
}

/** A request that draws its channels under a plot limit. */
export interface PlotRequest {
  keys: channel.Key[];
  window: Window;
  limit: PlotLimit;
}

/** A request that keeps the newest samples of its channels. */
export interface LatestRequest {
  keys: channel.Key[];
  /** With no window, the request keeps samples of any age. */
  window?: Window;
  limit: LatestLimit;
}

/** A request that gives the samples of its video channels, live or stored. */
export interface VideoRequest {
  keys: channel.Key[];
  /**
   * Gives the stored samples of the window, from the keyframe of the last picture at or
   * before its start. That picture can be much older than the start. Each snapshot
   * holds the whole window, and none of it until its read lands. With no window, the
   * request gives the live samples.
   */
  window?: StaticWindow;
  limit: VideoLimit;
}

/** The channels, window, and limit of a subscription. */
export type SubscribeRequest =
  PointsRequest | PlotRequest | LatestRequest | VideoRequest;

/** The samples a subscription serves for one channel. */
export interface Snapshot {
  /**
   * The channel's samples in time order. For a live video request, only the samples
   * since the snapshot before. When a new keyframe comes before the reader takes them,
   * they start at that keyframe, and missed does not change.
   */
  series: MultiSeries;
  /**
   * The time of each sample: one series for each series of series, with the same
   * length. Undefined while the time of one sample is unknown. A plot request gives
   * no time for a channel with no clock. For a latest request, the first read of time
   * starts to load it, and the subscription notifies when it arrives. A latest or
   * video request times a channel with no stored clock by the stamps of its writes.
   */
  time?: MultiSeries;
  /**
   * For a plot request, the stretch of each series of series: the alignment number
   * of each series' samples on its clock. A draw joins series of one stretch. Undefined
   * while the stretch of one series is unknown.
   */
  stretches?: bigint[];
  /** The worst of the channel's stream and read statuses. */
  status: status.Status;
  /**
   * The end of the newest sample's span: of any stored or streamed sample for a dynamic
   * window, of any in the window for a static one that streams, and of the streamed
   * samples otherwise. A points request gives that of the newest sample in its window,
   * which can be early by up to half a point's time until a sample streams in. A video
   * request gives none.
   */
  end?: TimeStamp;
  /**
   * For a plot request, true while its window takes streamed samples: a dynamic
   * window, or a static one whose end has not passed the commit point.
   */
  streaming?: boolean;
  /**
   * For a latest request, the count of samples appended to the channel. Samples that a
   * history change reads again do not count.
   */
  appended?: number;
  /**
   * For a latest request, true while the read of the channel's stored samples runs or
   * waits to retry. A read that lands or fails for good ends it.
   */
  reading?: boolean;
  /**
   * For a live video request, the number of times that samples were lost: on a slow
   * link, when the stream dropped, or when more than 16 MB waited for the reader. The
   * samples go on from the next keyframe.
   */
  missed?: number;
}

/**
 * A pull handle on channel telemetry. Call value for a channel's samples whenever they
 * are needed. The series of a snapshot stay valid until the next call to value or
 * close.
 */
export interface Subscription {
  /**
   * @returns the samples of the channel. For a live video request, each new snapshot
   * takes the unread samples, so a channel has one reader. The channel must be in the
   * request.
   */
  value: (key: channel.Key) => Snapshot;
  /**
   * @returns the Core's stamp of the channel's sample at alignment, else null. Points,
   * plot, and video requests return null, and so does a sample whose read or stream
   * brought no time. The channel must be in the request.
   */
  timeAt: (key: channel.Key, alignment: bigint) => TimeStamp | null;
  /**
   * Replaces the request. An equal request does nothing.
   * @throws {ValidationError} if the count of a points limit is below 1, that of a plot
   * limit is negative, or either is not finite.
   */
  update: (request: SubscribeRequest) => void;
  /** Registers a handler called when new samples or a new status are available. */
  onChange: (handler: () => void) => destructor.Destructor;
  /** Releases every sample and stream the subscription holds. */
  close: () => void;
}

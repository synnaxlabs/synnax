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
  TimeRange,
  TimeStamp,
  Window,
} from "@synnaxlabs/x";

import type { channel } from "@/channel";
import type { status } from "@/status";

/**
 * Draws a channel across a window with about count points. Under a view, it also draws
 * the stored sample in the bound nearest each side of its tiles, so a line crosses a
 * view that holds no sample.
 */
export interface PointsLimit {
  variant: "points";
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

/** A request that draws its channels under a points limit. */
export interface PointsRequest {
  keys: channel.Key[];
  window: Window;
  limit: PointsLimit;
}

/** A request that keeps the newest samples of its channels. */
export interface LatestRequest {
  keys: channel.Key[];
  /** With no window, the request keeps samples of any age. */
  window?: Window;
  limit: LatestLimit;
}

/** The channels, window, and limit of a subscription. */
export type SubscribeRequest = PointsRequest | LatestRequest;

/** The samples a subscription serves for one channel. */
export interface Snapshot {
  /** The channel's samples in time order. */
  series: MultiSeries;
  /**
   * The time of each sample: one series for each series of series, with the same
   * length. Undefined while the time of one sample is unknown. A points request gives
   * no time for a channel with no clock. For a latest request, the first read of time
   * starts to load it, and the subscription notifies when it arrives. A latest request
   * times a channel with no index by the stamps of its writes.
   */
  time?: MultiSeries;
  /**
   * For a points request, the stretch of each series of series: the alignment number
   * of each series' samples on its clock. A draw joins series of one stretch. Undefined
   * while the stretch of one series is unknown.
   */
  stretches?: bigint[];
  /** The worst of the channel's stream and read statuses. */
  status: status.Status;
  /**
   * The end of the newest sample's span: of any stored or streamed sample for a dynamic
   * window, of any in the window for a static one that streams, and of the streamed
   * samples otherwise.
   */
  end?: TimeStamp;
  /**
   * For a points request, true while its window takes streamed samples: a dynamic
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
}

/**
 * A pull handle on channel telemetry. Call value for a channel's samples whenever they
 * are needed. The series of a snapshot stay valid until the next call to value or
 * close.
 */
export interface Subscription {
  /** @returns the samples of the channel. The channel must be in the request. */
  value: (key: channel.Key) => Snapshot;
  /**
   * @returns the Core's stamp of the channel's sample at alignment, else null. Points
   * requests return null, and so does a sample whose read or stream brought no time.
   * The channel must be in the request.
   */
  timeAt: (key: channel.Key, alignment: bigint) => TimeStamp | null;
  /**
   * Replaces the request. An equal request does nothing.
   * @throws {ValidationError} if the count of a points limit is not finite or is
   * negative.
   */
  update: (request: SubscribeRequest) => void;
  /** Registers a handler called when new samples or a new status are available. */
  onChange: (handler: () => void) => destructor.Destructor;
  /** Releases every sample and stream the subscription holds. */
  close: () => void;
}

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { alamos } from "@synnaxlabs/alamos";
import { deep, type destructor, type TimeStamp } from "@synnaxlabs/x";

import type { channel } from "@/channel";
import { UnexpectedError, ValidationError } from "@/errors";
import { latest } from "@/framer/cache/latest";
import { plot } from "@/framer/cache/plot";
import { points } from "@/framer/cache/points";
import { video } from "@/framer/cache/video";
import type {
  PlotRequest,
  PointsRequest,
  Snapshot,
  SubscribeRequest,
  Subscription,
  VideoRequest,
} from "@/framer/subscription";

export interface HandleProps
  extends
    Omit<plot.Props, "readLatest">,
    Omit<points.Props, "readLatest">,
    latest.Props,
    video.Props,
    Pick<video.RecordingProps, "recordings"> {
  /** Called once when the subscription closes. */
  onClose: () => void;
  /** Logs the errors that change handlers throw. */
  instrumentation?: alamos.Instrumentation;
}

type Consumer =
  plot.Plot | points.Points | latest.Latest | video.Video | video.Recording;

const isPlot = (request: SubscribeRequest): request is PlotRequest =>
  request.limit.variant === "plot";

const isPoints = (request: SubscribeRequest): request is PointsRequest =>
  request.limit.variant === "points";

const isVideo = (request: SubscribeRequest): request is VideoRequest =>
  request.limit.variant === "video";

/**
 * A subscription that serves each channel through a points, plot, latest, or video
 * consumer. Its change handlers run once per microtask, however many changes it holds.
 */
export class Handle implements Subscription {
  private request: SubscribeRequest | null = null;
  private readonly consumers = new Map<channel.Key, Consumer>();
  private readonly handlers = new Set<() => void>();
  private notifying = false;
  private closed = false;

  constructor(
    private readonly props: HandleProps,
    request: SubscribeRequest,
  ) {
    this.update(request);
  }

  value(key: channel.Key): Snapshot {
    return this.consumer(key).value();
  }

  timeAt(key: channel.Key, alignment: bigint): TimeStamp | null {
    const consumer = this.consumer(key);
    return consumer instanceof latest.Latest ? consumer.timeAt(alignment) : null;
  }

  update(request: SubscribeRequest): void {
    if (this.closed) throw new UnexpectedError("subscription is closed");
    if (isPlot(request) || isPoints(request)) {
      const { variant, count } = request.limit;
      const least = variant === "points" ? 1 : 0;
      if (!Number.isFinite(count) || count < least)
        throw new ValidationError(
          `${variant} limit count ${count} must be finite and at least ${least}`,
        );
    }
    const prev = this.request;
    if (prev != null && deep.equal(prev, request)) return;
    this.request = request;
    const keys = new Set(request.keys);
    this.consumers.forEach((c, key) => {
      if (keys.has(key) && prev?.limit.variant === request.limit.variant) return;
      c.close();
      this.consumers.delete(key);
    });
    keys.forEach((key) => {
      const c = this.consumers.get(key);
      if (isVideo(request)) {
        const { window } = request;
        if (c instanceof video.Recording && window != null) c.update(window);
        else if (!(c instanceof video.Video) || window != null) {
          c?.close();
          this.consumers.set(
            key,
            window == null
              ? new video.Video(this.props, key, this.notify)
              : new video.Recording(this.props, key, window, this.notify),
          );
        }
      } else if (isPlot(request)) {
        const { window, limit } = request;
        if (c instanceof plot.Plot) c.update(window, limit);
        else
          this.consumers.set(
            key,
            new plot.Plot(this.props, key, window, limit, this.notify),
          );
      } else if (isPoints(request)) {
        const { window, limit } = request;
        if (c instanceof points.Points) c.update(window, limit);
        else
          this.consumers.set(
            key,
            new points.Points(this.props, key, window, limit, this.notify),
          );
      } else if (c instanceof latest.Latest)
        c.update(request.window, request.limit.count);
      else
        this.consumers.set(
          key,
          new latest.Latest(
            this.props,
            key,
            request.window,
            request.limit.count,
            this.notify,
          ),
        );
    });
  }

  onChange(handler: () => void): destructor.Destructor {
    this.handlers.add(handler);
    return () => this.handlers.delete(handler);
  }

  close(): void {
    if (this.closed) return;
    this.closed = true;
    this.props.onClose();
    this.consumers.forEach((c) => c.close());
    this.consumers.clear();
    this.handlers.clear();
  }

  private consumer(key: channel.Key): Consumer {
    const consumer = this.consumers.get(key);
    if (consumer == null)
      throw new UnexpectedError(`channel ${key} is not in the subscription`);
    return consumer;
  }

  private readonly notify = (): void => {
    if (this.notifying || this.closed) return;
    this.notifying = true;
    queueMicrotask(() => {
      this.notifying = false;
      if (this.closed) return;
      const { instrumentation } = this.props;
      this.handlers.forEach((h) => {
        try {
          h();
        } catch (e) {
          instrumentation?.L.error("subscription change handler failed", { error: e });
        }
      });
    });
  };
}

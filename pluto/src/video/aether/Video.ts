// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  box,
  type destructor,
  type dimensions,
  TimeSpan,
  videoCodecZ,
  xy,
} from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { status } from "@/status/aether";
import { telem } from "@/telem/aether";
import { noopVideoSourceSpec } from "@/video/aether/telem/noop";
import { type VideoSource, videoSourceSpecZ } from "@/video/aether/telem/types";
import { render } from "@/vis/render";
import { staleness } from "@/vis/staleness/aether";

export const videoStateZ = staleness.stateZ.extend({
  region: box.box,
  visible: z.boolean().default(true),
  telem: videoSourceSpecZ.default(noopVideoSourceSpec),
  /** Whether the view stays at its picture while the stream goes on. */
  paused: z.boolean().default(false),
  /** Whether the view has no picture to show. The worker sets it. */
  empty: z.boolean().default(true),
  /** The codec of the stream when this machine does not play it. The worker sets it. */
  unsupported: videoCodecZ.optional(),
  /**
   * The second of the picture's time while the view is paused or stale: a decimal
   * count of nanoseconds, since a number cannot hold it exactly. The worker sets it,
   * and leaves it empty otherwise.
   */
  pictureTime: z.string().default(""),
});

const CANVAS: render.Canvas2DVariant = "lower2d";
const CANVASES: render.CanvasVariant[] = [CANVAS];
const STALE_ALPHA = 0.4;

interface InternalState {
  render: render.Context;
  handleError: status.ErrorHandler;
  telem: telem.MemoizedSource<VideoFrame | null, VideoSource>;
  staleness: staleness.Registration;
  stopListeningTelem?: destructor.Destructor;
  stopListeningRestore?: destructor.Destructor;
}

/** @returns the largest box with the aspect ratio of size, centered in region. */
const fit = ({ width, height }: dimensions.Dimensions, region: box.Box): box.Box => {
  const k = Math.min(box.width(region) / width, box.height(region) / height);
  return box.positionInCenter(box.construct(0, 0, width * k, height * k), region);
};

/** Draws the newest picture of a video source, scaled to fit its region. */
export class Video extends aether.Leaf<typeof videoStateZ, InternalState> {
  static readonly TYPE = "video";
  static readonly z = videoStateZ;
  override schema = Video.z;
  private renderKey = "";

  override afterUpdate(ctx: aether.Context): void {
    const { internal: i, state: s } = this;
    if (this.renderKey === "") this.renderKey = `${this.type}-${this.key}`;
    i.render = render.Context.use(ctx);
    i.handleError = status.useErrorHandler(ctx);
    i.stopListeningRestore?.();
    i.stopListeningRestore = i.render.on2DRestore(() => this.requestRender("layout"));
    i.telem = telem.useSource(ctx, s.telem, i.telem, {
      onStatusChange: status.useAdder(ctx),
    });
    i.staleness = staleness.useStateRegistration(ctx, i.staleness, this, i.telem, () =>
      this.handleChange(),
    );
    i.stopListeningTelem?.();
    i.stopListeningTelem = i.telem.onChange(() => {
      i.staleness.received();
      this.handleChange();
    });
    i.telem.wrapped.setHeld?.(s.paused || !s.visible);
    this.sync();
    if (!s.visible) return i.render.loop.remove(this.renderKey);
    this.requestRender("layout");
  }

  override afterDelete(): void {
    const { internal: i } = this;
    i.stopListeningRestore?.();
    i.stopListeningTelem?.();
    i.staleness.cleanup();
    i.telem.cleanup();
    i.render.loop.remove(this.renderKey);
  }

  private handleChange(): void {
    this.sync();
    this.requestRender("data");
  }

  // Sends main what it shows around the picture.
  private sync(): void {
    const { state: s, internal: i } = this;
    const { data, end } = i.telem.value();
    const empty = data == null;
    const { unsupported } = i.telem.wrapped;
    // On a slow link each picture arrives stale, so an exact time would cross to main
    // once a picture.
    const pictureTime =
      (s.paused || s.stale) && end != null
        ? String(end.truncate(TimeSpan.SECOND).valueOf())
        : "";
    if (
      empty === s.empty &&
      unsupported === s.unsupported &&
      pictureTime === s.pictureTime
    )
      return;
    this.setState((p) => ({ ...p, empty, unsupported, pictureTime }));
  }

  private requestRender(reason: render.RenderReason): void {
    const { region, visible } = this.state;
    if (!visible) return;
    this.internal.render.loop.set({
      key: this.renderKey,
      render: () => this.render(),
      priority: render.priorityOf(reason),
      canvases: CANVASES,
      region,
      reason,
    });
  }

  render(): void {
    const { region, visible, stale, paused } = this.state;
    if (this.deleted || !visible || box.areaIsZero(region)) return;
    const { render: ctx, telem, handleError } = this.internal;
    const { data: picture } = telem.value();
    if (picture == null) return;
    const clearScissor = ctx.scissor(region, xy.ZERO, CANVASES);
    const canvas = ctx[CANVAS];
    canvas.save();
    try {
      if (stale && !paused) canvas.globalAlpha = STALE_ALPHA;
      const { displayWidth: width, displayHeight: height } = picture;
      canvas.image(picture, fit({ width, height }, region));
    } catch (e) {
      handleError(e, "Failed to draw video");
    } finally {
      canvas.restore();
      clearScissor();
    }
  }
}

export const REGISTRY: aether.ComponentRegistry = { [Video.TYPE]: Video };

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Synnax } from "@synnaxlabs/client";
import type { theme } from "@synnaxlabs/lyra/theme";
import {
  box,
  deep,
  type destructor,
  type dimensions,
  TimeRange,
  TimeSpan,
  TimeStamp,
  videoCodecZ,
  xy,
} from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { status } from "@/status/aether";
import { synnax } from "@/synnax/aether";
import { telem } from "@/telem/aether";
import { theming } from "@/theming/aether";
import { strip } from "@/video/aether/strip";
import { noopVideoPlayerSpec, noopVideoSourceSpec } from "@/video/aether/telem/noop";
import {
  type VideoPlayer,
  videoPlayerSpecZ,
  type VideoSource,
  videoSourceSpecZ,
} from "@/video/aether/telem/types";
import { render } from "@/vis/render";
import { staleness } from "@/vis/staleness/aether";

/** What the worker tells main about the playback of a view. */
export const playbackStateZ = z.object({
  /** Whether the channel holds stored video, so the view has a strip. */
  recorded: z.boolean().default(false),
  live: z.boolean().default(true),
  /** Whether the pictures move, live ones included. */
  playing: z.boolean().default(true),
  /** Recorded seconds that play in one second. */
  speed: z.number().default(1),
  /** The time of the picture as text, or of the position in a gap. Empty while live. */
  time: z.string().default(""),
  /** Whether no video is stored at the position. */
  gap: z.boolean().default(false),
  /** How long before the position its picture is, as text. Empty outside a gap. */
  age: z.string().default(""),
});
export type PlaybackState = z.infer<typeof playbackStateZ>;

export const videoStateZ = staleness.stateZ.extend({
  region: box.box,
  /** The region of the time strip. */
  strip: box.box.default(box.ZERO),
  visible: z.boolean().default(true),
  /** The live pictures. */
  telem: videoSourceSpecZ.default(noopVideoSourceSpec),
  /** The recorded pictures. */
  recording: videoPlayerSpecZ.default(noopVideoPlayerSpec),
  /** The time range that the strip spans at first. Absent follows now. */
  range: TimeRange.z.optional(),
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
  /** The worker sets it. */
  playback: playbackStateZ.default(playbackStateZ.parse({})),
  /** The height that the strip needs in pixels. The worker sets it. */
  stripHeight: z.number().default(0),
});

const voidZ = z.void();

export const videoMethodsZ = {
  /** Stays at the picture that shows. */
  pause: z.function({ input: z.tuple([]), output: voidZ }),
  /** Plays on from the position. */
  play: z.function({ input: z.tuple([]), output: voidZ }),
  /** Returns to live. */
  live: z.function({ input: z.tuple([]), output: voidZ }),
  /** Pauses, and moves by the count of pictures. */
  step: z.function({ input: z.tuple([z.number()]), output: voidZ }),
  setSpeed: z.function({ input: z.tuple([z.number()]), output: voidZ }),
  // The methods of the strip take pixels from its left.
  dragStrip: z.function({ input: z.tuple([z.number()]), output: voidZ }),
  releaseStrip: z.function({ input: z.tuple([z.number()]), output: voidZ }),
  hoverStrip: z.function({ input: z.tuple([z.number().nullable()]), output: voidZ }),
  /** Takes the place of the pointer and the two distances of the wheel. */
  wheelStrip: z.function({
    input: z.tuple([z.number(), z.number(), z.number()]),
    output: voidZ,
  }),
};

const CANVAS: render.Canvas2DVariant = "lower2d";
const CANVASES: render.CanvasVariant[] = [CANVAS];
const STRIP_CANVASES: render.CanvasVariant[] = ["upper2d"];
// The time of a live picture has no nanoseconds, so a seek to it adds one microsecond.
const LIVE_PRECISION = TimeSpan.microseconds(1);
const ZOOM_SPEED = 0.002;

interface InternalState {
  render: render.Context;
  theme: theme.Theme;
  client: Synnax | null;
  handleError: status.ErrorHandler;
  telem: telem.MemoizedSource<VideoFrame | null, VideoSource>;
  player: telem.MemoizedSource<VideoFrame | null, VideoPlayer>;
  // What the last draw of the picture showed.
  drawn?: { picture: VideoFrame | null; dim: boolean };
  strip: strip.Strip;
  // The time range that the strip last moved to.
  range?: TimeRange;
  // Draws the strip again when it next changes on its own.
  stripTimer?: ReturnType<typeof setTimeout>;
  staleness: staleness.Registration;
  stopListeningTelem?: destructor.Destructor;
  stopListeningPlayer?: destructor.Destructor;
  stopListeningRestore?: destructor.Destructor;
}

/** @returns the largest box with the aspect ratio of size, centered in region. */
const fit = ({ width, height }: dimensions.Dimensions, region: box.Box): box.Box => {
  const k = Math.min(box.width(region) / width, box.height(region) / height);
  return box.positionInCenter(box.construct(0, 0, width * k, height * k), region);
};

/**
 * Draws the pictures of a video channel, scaled to fit its region: the newest one while
 * the view is live, or the recorded one at the position of its player. Under them, it
 * draws the time strip of the recording.
 */
export class Video
  extends aether.Leaf<typeof videoStateZ, InternalState, typeof videoMethodsZ>
  implements aether.HandlersFromSchema<typeof videoMethodsZ>
{
  static readonly TYPE = "video";
  static readonly z = videoStateZ;
  static readonly METHODS = videoMethodsZ;
  override schema = Video.z;
  override methods = videoMethodsZ;
  private renderKey = "";

  override afterUpdate(ctx: aether.Context): void {
    const { internal: i, state: s } = this;
    if (this.renderKey === "") this.renderKey = `${this.type}-${this.key}`;
    i.render = render.Context.use(ctx);
    i.theme = theming.use(ctx);
    i.client = synnax.use(ctx);
    i.handleError = status.useErrorHandler(ctx);
    i.stopListeningRestore?.();
    i.stopListeningRestore = i.render.on2DRestore(() => this.requestRender("layout"));
    const onStatusChange = status.useAdder(ctx);
    i.telem = telem.useSource(ctx, s.telem, i.telem, { onStatusChange });
    i.player = telem.useSource(ctx, s.recording, i.player, { onStatusChange });
    i.strip ??= new strip.Strip({
      onChange: () => this.requestStrip("tool", "low"),
      handleError: (...args) => i.handleError(...args),
    });
    if (!deep.equal(s.range, i.range)) {
      i.range = s.range;
      if (s.range == null) i.strip.showNow();
      else i.strip.show(s.range, this.now);
    }
    i.staleness = staleness.useStateRegistration(ctx, i.staleness, this, i.telem, () =>
      this.handleChange(),
    );
    i.stopListeningTelem?.();
    i.stopListeningTelem = i.telem.onChange(() => {
      i.staleness.received();
      this.handleChange();
    });
    i.stopListeningPlayer?.();
    i.stopListeningPlayer = i.player.onChange(() => {
      this.hold();
      this.sync();
      // The clock of a play moves on each animation frame, and few of them have a new
      // picture.
      const { drawn } = i;
      if (drawn?.picture !== this.picture().data || drawn.dim !== this.dim)
        this.requestRender("data");
      this.requestStrip("data");
    });
    this.hold();
    this.sync();
    if (!s.visible) {
      this.removeStrip();
      return i.render.loop.remove(this.renderKey);
    }
    this.requestRender("layout");
  }

  override afterDelete(): void {
    const { internal: i } = this;
    i.stopListeningRestore?.();
    i.stopListeningTelem?.();
    i.stopListeningPlayer?.();
    i.staleness.cleanup();
    i.telem.cleanup();
    i.player.cleanup();
    i.strip.close();
    i.render.loop.remove(this.renderKey);
    this.removeStrip();
  }

  pause(): void {
    if (this.player.position != null) return this.player.pause();
    const { end } = this.internal.telem.value();
    this.player.hold(end?.add(LIVE_PRECISION) ?? this.now);
  }

  play(): void {
    this.player.play();
  }

  live(): void {
    this.internal.strip.showNow();
    this.player.live();
  }

  step(count: number): void {
    if (!this.state.playback.recorded) return;
    this.pause();
    this.player.step(count);
  }

  setSpeed(speed: number): void {
    this.player.setSpeed(speed);
  }

  dragStrip(x: number): void {
    this.seekStrip(x, true);
  }

  releaseStrip(x: number): void {
    if (this.internal.strip.isLive(x, this.stripWidth)) this.live();
    else this.seekStrip(x, false);
  }

  hoverStrip(x: number | null): void {
    this.internal.strip.hovered = x;
    this.requestStrip("tool");
  }

  wheelStrip(x: number, dx: number, dy: number): void {
    const { strip } = this.internal;
    if (Math.abs(dx) > Math.abs(dy)) strip.pan(dx, this.stripWidth, this.now);
    else strip.zoom(x, this.stripWidth, Math.exp(dy * ZOOM_SPEED), this.now);
    this.requestStrip("tool");
  }

  private seekStrip(x: number, dragging: boolean): void {
    const { player, internal } = this;
    const { strip } = internal;
    strip.hovered = x;
    // A press on the live end stays live.
    if (player.position == null && strip.isLive(x, this.stripWidth)) return;
    player.seek(strip.timeAt(x, this.stripWidth, this.now), dragging);
  }

  private get player(): VideoPlayer {
    return this.internal.player.wrapped;
  }

  private get now(): TimeStamp {
    const { client } = this.internal;
    if (client == null) return TimeStamp.now();
    return TimeStamp.now().sub(client.connection.status.details.clockSkew);
  }

  private get stripKey(): string {
    return `${this.renderKey}-strip`;
  }

  private get stripWidth(): number {
    return Math.max(1, box.width(this.state.strip));
  }

  // Stops the source that the view does not show.
  private hold(): void {
    const { visible } = this.state;
    const { player } = this;
    this.internal.telem.wrapped.setHeld?.(!visible || player.position != null);
    player.setHeld?.(!visible);
  }

  // Returns the picture of the view. The live picture stays until a seek away from it
  // lands.
  private picture(): telem.Result<VideoFrame | null> {
    const { telem, player } = this.internal;
    const recorded = player.value();
    if (this.player.position == null) return telem.value();
    const landed = recorded.data != null || recorded.status.variant === "success";
    return landed ? recorded : telem.value();
  }

  // Whether the picture is not the one of its time.
  private get dim(): boolean {
    const { stale, playback } = this.state;
    return this.player.position == null ? stale : playback.gap;
  }

  private handleChange(): void {
    this.sync();
    this.requestRender("data");
  }

  // Sends main what it shows around the picture.
  private sync(): void {
    const { state: s, internal: i } = this;
    const { data, end } = this.picture();
    const { player } = this;
    const live = player.position == null;
    const playback = this.playback(end);
    const next = {
      empty: data == null,
      unsupported: live ? i.telem.wrapped.unsupported : player.unsupported,
      // On a slow link each picture arrives stale, so an exact time would cross to main
      // once a picture.
      pictureTime:
        (live ? s.stale : !player.playing) && end != null
          ? String(end.truncate(TimeSpan.SECOND).valueOf())
          : "",
    };
    if (
      next.empty === s.empty &&
      next.unsupported === s.unsupported &&
      next.pictureTime === s.pictureTime &&
      deep.equal(playback, s.playback)
    )
      return;
    this.setState((p) => ({ ...p, ...next, playback }));
  }

  // Returns what main shows of the playback, for a picture of the time end.
  private playback(end?: TimeStamp): PlaybackState {
    const { position, playing, seeking, speed, recorded } = this.player;
    const shared = { recorded: recorded.length > 0, speed };
    if (position == null)
      return { ...shared, live: true, playing: true, time: "", gap: false, age: "" };
    const { status } = this.internal.player.value();
    const landed = !seeking && status.variant === "success";
    const age = end?.span(position);
    // A seek to a recorded time shows the picture before it until it lands.
    const gap =
      shared.recorded &&
      (landed || !recorded.some((tr) => tr.contains(position))) &&
      (age == null || age.nanoseconds > this.state.stalenessTimeout);
    // A picture shows until the next one, so a paused view gives the time of its
    // picture.
    const time = playing || gap ? position : (end ?? position);
    return {
      ...shared,
      live: false,
      playing,
      time: strip.clockOf(time, this.now, !playing),
      gap,
      age: gap && age != null ? age.toString("semantic") : "",
    };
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
    if (reason === "layout") this.requestStrip(reason);
  }

  private requestStrip(
    reason: render.RenderReason,
    priority: render.Priority = render.priorityOf(reason),
  ): void {
    const { strip: region, visible, playback } = this.state;
    if (!visible) return;
    if (!playback.recorded) return this.removeStrip();
    this.internal.render.loop.set({
      key: this.stripKey,
      render: () => this.renderStrip(),
      priority,
      canvases: STRIP_CANVASES,
      region: strip.Strip.bounds(region),
      reason,
    });
  }

  private removeStrip(): void {
    clearTimeout(this.internal.stripTimer);
    this.internal.render.loop.remove(this.stripKey);
  }

  render(): void {
    const { region, visible } = this.state;
    if (this.deleted || !visible || box.areaIsZero(region)) return;
    const { render: ctx, handleError } = this.internal;
    const { dim } = this;
    const { data: picture } = this.picture();
    this.internal.drawn = { picture, dim };
    if (picture == null) return;
    const clearScissor = ctx.scissor(region, xy.ZERO, CANVASES);
    const canvas = ctx[CANVAS];
    canvas.save();
    try {
      if (dim) canvas.globalAlpha = staleness.OPACITY;
      const { displayWidth: width, displayHeight: height } = picture;
      canvas.image(picture, fit({ width, height }, region));
    } catch (e) {
      handleError(e, "Failed to draw video");
    } finally {
      canvas.restore();
      clearScissor();
    }
  }

  private renderStrip(): void {
    const { strip: region, visible, playback, stripHeight } = this.state;
    if (this.deleted || !visible || !playback.recorded) return;
    const { internal: i, now, player } = this;
    const { upper2d: canvas, text: texts } = i.render;
    // The first draw has no region yet. It loads the ranges that set the height.
    if (i.client != null) i.strip.update(i.client, now);
    if (player.playing && player.position != null) i.strip.follow(player.position, now);
    canvas.save();
    try {
      const { height, delay } = i.strip.draw({
        canvas,
        texts,
        theme: i.theme,
        region,
        playback: player,
        now,
      });
      clearTimeout(i.stripTimer);
      if (delay != null)
        i.stripTimer = setTimeout(() => this.requestStrip("tool", "low"), delay);
      if (height !== stripHeight) this.setState((p) => ({ ...p, stripHeight: height }));
    } catch (e) {
      i.handleError(e, "Failed to draw the time strip");
    } finally {
      canvas.restore();
    }
  }
}

export const REGISTRY: aether.ComponentRegistry = { [Video.TYPE]: Video };

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Synnax } from "@synnaxlabs/client";
import { theme } from "@synnaxlabs/lyra/theme";
import { box, color, scale, TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";

import { strip } from "@/ranger/aether/strip";
import type { text } from "@/text/aether";
import type { VideoPlayer } from "@/video/aether/telem/types";
import { axis } from "@/vis/axis";
import { card } from "@/vis/card/aether";
import type { draw2d } from "@/vis/draw2d";

const MIN_SPAN = TimeSpan.seconds(5);
const MAX_SPAN = TimeSpan.hours(12);
const START_SPAN = TimeSpan.minutes(6);
// A window that ends this close to now, as a part of its span, follows now.
const FOLLOW = 0.01;
// The room at each end of a time range, as a part of its span.
const MARGIN = 0.03;
// A press this close to the end of a window that follows now returns to live.
const LIVE_SNAP = 8;
// The pictures of the last second are not in the time ranges yet.
const FRESH = TimeSpan.milliseconds(2500);
const MAX_DELAY = 1000;

const RAIL_HEIGHT = 6;
const RAIL_RADIUS = 2;
const TICKS_HEIGHT = 18;
const TICK_LENGTH = 4;
// The space over the rail with no range bars.
const EMPTY_TOP = 6;
const HEAD_WIDTH = 2;
const LABEL_HEIGHT = 22;
const LABEL_PADDING = 8;
const LABEL_GAP = 4;

/** The part of the player that the strip shows. */
export type Playback = Pick<VideoPlayer, "recorded" | "position" | "playing">;

export interface StripProps extends strip.AnnotationsProps {}

export interface DrawProps {
  canvas: draw2d.Canvas;
  texts: text.Service;
  theme: theme.Theme;
  region: box.Box;
  playback: Playback;
  now: TimeStamp;
}

export interface Drawn {
  /** The height that the strip needs for its range bars. */
  height: number;
  /** The milliseconds until the strip changes on its own, or undefined. */
  delay?: number;
}

/** @returns the time on a clock, with its date when that is not the date of now. */
export const clockOf = (time: TimeStamp, now: TimeStamp, precise: boolean): string => {
  const today = time.toString("date", "local") === now.toString("date", "local");
  if (today) return time.toString(precise ? "preciseTime" : "time", "local");
  return time.toString(precise ? "preciseDate" : "dateTime", "local");
};

const heightOf = (lanes: number): number =>
  Math.max(EMPTY_TOP, strip.height(lanes)) + RAIL_HEIGHT + TICKS_HEIGHT;

/**
 * The time strip under a video: the time that the channel holds video for, the ranges
 * over it, and the position of the picture. It holds the window of time that it shows,
 * which follows now until a zoom or a pan moves it away. Every x is in pixels from the
 * left of the strip.
 */
export class Strip {
  /** The place of the pointer, or null when it is not over the strip. */
  hovered: number | null = null;
  private span = START_SPAN;
  // The end of the window, or null when it follows now.
  private pinned: TimeStamp | null = null;
  // Whether the window came from a time range.
  private ranged = false;
  private readonly annotations: strip.Annotations;
  private readonly ticks = axis.newTickFactory({ type: "time" });

  constructor(props: StripProps) {
    this.annotations = new strip.Annotations(props);
  }

  /** Loads the ranges in the window. */
  update(client: Synnax, now: TimeStamp): void {
    this.annotations.update(client, [this.window(now)]);
  }

  close(): void {
    this.annotations.close();
  }

  /** @returns the time at x. */
  timeAt(x: number, width: number, now: TimeStamp): TimeStamp {
    const { start, span } = this.window(now);
    const decimal = Math.min(1, Math.max(0, x / width));
    return start.add(Math.round(Number(span.valueOf()) * decimal));
  }

  /** @returns whether a press at x returns to live. */
  isLive(x: number, width: number): boolean {
    return this.pinned == null && width - x < LIVE_SNAP;
  }

  /** Spans the time range, up to now. A long one shows from its start. */
  show({ start, end }: TimeRange, now: TimeStamp): void {
    const span = Number(start.span(TimeStamp.min(end, now)).valueOf());
    const room = 1 + 2 * MARGIN;
    this.setSpan(span * room);
    const margin = Math.round((Number(this.span.valueOf()) / room) * MARGIN);
    this.moveTo(start.sub(margin).add(this.span), now);
    this.ranged = true;
  }

  /** Follows now again, at the first span if the window came from a time range. */
  followNow(): void {
    this.pinned = null;
    if (this.ranged) this.span = START_SPAN;
    this.ranged = false;
  }

  /** Scales the window by the factor around x. */
  zoom(x: number, width: number, factor: number, now: TimeStamp): void {
    const at = this.timeAt(x, width, now);
    this.setSpan(Number(this.span.valueOf()) * factor);
    const after = Math.round(Number(this.span.valueOf()) * (1 - x / width));
    this.moveTo(at.add(after), now);
  }

  /** Moves the window by the distance in pixels. */
  pan(distance: number, width: number, now: TimeStamp): void {
    const by = Math.round((Number(this.span.valueOf()) * distance) / width);
    this.moveTo(this.window(now).end.add(by), now);
  }

  /** Shows the time while a play leaves the window. */
  follow(time: TimeStamp, now: TimeStamp): void {
    if (this.pinned == null || !time.after(this.pinned)) return;
    this.moveTo(time.add(Math.round(Number(this.span.valueOf()) * 0.9)), now);
  }

  draw({ canvas, texts, theme: t, region, playback, now }: DrawProps): Drawn {
    const { recorded, position } = playback;
    const window = this.window(now);
    const width = box.width(region);
    const left = box.left(region);
    const start = Number(window.start.valueOf());
    const span = Number(window.span.valueOf());
    const xOf = (time: number): number => left + ((time - start) / span) * width;

    const railBottom = box.bottom(region) - TICKS_HEIGHT;
    const rail = box.construct(
      { x: left, y: railBottom - RAIL_HEIGHT },
      { x: box.right(region), y: railBottom },
    );
    const { bars, lanes } = strip.layout(
      this.annotations.within([window]),
      rail,
      xOf,
      t,
      this.annotations.named,
      now,
    );
    const inView = bars.filter((b) => b.end >= left && b.start <= box.right(region));

    const clear = canvas.scissor(region);
    strip.drawBars(canvas, t, inView, rail, lanes, null, now);
    canvas.box({ region: rail, fill: t.colors.gray.l3, radius: RAIL_RADIUS });
    canvas.fillStyle = color.hex(t.colors.gray.l8);
    // From the newest, so a long history before the window costs nothing.
    for (let i = recorded.length - 1; i >= 0; i--) {
      let { end } = recorded[i];
      if (i === recorded.length - 1 && end.add(FRESH).after(now)) end = now;
      const x1 = Math.min(box.right(region), xOf(Number(end.valueOf())));
      if (x1 < left) break;
      const x0 = Math.max(left, xOf(Number(recorded[i].start.valueOf())));
      if (x0 > box.right(region)) continue;
      canvas.fillRect(x0, box.top(rail), Math.max(1, x1 - x0), RAIL_HEIGHT);
    }
    this.drawTicks(canvas, texts, t, region, railBottom, window);
    const head = xOf(Number((position ?? now).valueOf()));
    canvas.fillStyle = color.hex(t.colors.primary.z);
    canvas.fillRect(
      Math.min(head - HEAD_WIDTH / 2, box.right(region) - HEAD_WIDTH),
      box.top(region),
      HEAD_WIDTH,
      railBottom - box.top(region),
    );
    clear();
    if (this.hovered != null) this.drawLabel(canvas, texts, t, region, now);

    const delays = [strip.runningDelay(inView, rail)];
    // A window that follows now slides one pixel in this time.
    if (this.pinned == null)
      delays.push(
        Math.min(
          MAX_DELAY,
          Math.max(strip.HEAD_PERIOD, window.span.milliseconds / width),
        ),
      );
    const set = delays.filter((d) => d != null);
    return {
      height: heightOf(lanes),
      delay: set.length === 0 ? undefined : Math.min(...set),
    };
  }

  /** @returns the part of the canvas that a draw in the region changes. */
  static bounds(region: box.Box): box.Box {
    return box.construct(
      { x: box.left(region), y: box.top(region) - LABEL_HEIGHT - LABEL_GAP - 1 },
      { x: box.right(region), y: box.bottom(region) },
    );
  }

  private window(now: TimeStamp): TimeRange {
    const end = this.pinned ?? now;
    return new TimeRange(end.sub(this.span), end);
  }

  private setSpan(span: number): void {
    const min = Number(MIN_SPAN.valueOf());
    const max = Number(MAX_SPAN.valueOf());
    this.span = new TimeSpan(Math.round(Math.min(max, Math.max(min, span))));
  }

  private moveTo(end: TimeStamp, now: TimeStamp): void {
    const snap = Math.round(Number(this.span.valueOf()) * FOLLOW);
    this.pinned = end.add(snap).before(now) ? end : null;
  }

  private drawTicks(
    canvas: draw2d.Canvas,
    texts: text.Service,
    t: theme.Theme,
    region: box.Box,
    top: number,
    { start, end }: TimeRange,
  ): void {
    const width = box.width(region);
    const font = theme.fontString(t, { level: "small", variant: "numeric" });
    const ticks = this.ticks.create({
      decimalToDataScale: scale.Transform.scale<number>(0, 1).scale(
        Number(start.valueOf()),
        Number(end.valueOf()),
      ),
      size: width,
    });
    ticks.forEach(({ position, label }) => {
      const half = texts.width(label, font) / 2;
      // A label that the end of the strip cuts does not read.
      if (position < half || position > width - half) return;
      const x = box.left(region) + position;
      const crisp = Math.round(x) + 0.5;
      canvas.line({
        stroke: t.colors.gray.l6,
        lineWidth: 1,
        lineDash: 0,
        start: { x: crisp, y: top },
        end: { x: crisp, y: top + TICK_LENGTH },
      });
      canvas.text({
        text: label,
        position: { x, y: top + TICK_LENGTH + (TICKS_HEIGHT - TICK_LENGTH) / 2 },
        font,
        color: t.colors.gray.l9,
        justify: "center",
        align: "center",
      });
    });
  }

  // Draws the time under the pointer over the strip.
  private drawLabel(
    canvas: draw2d.Canvas,
    texts: text.Service,
    t: theme.Theme,
    region: box.Box,
    now: TimeStamp,
  ): void {
    const x = this.hovered!;
    const label = this.isLive(x, box.width(region))
      ? "Live"
      : clockOf(this.timeAt(x, box.width(region), now), now, true);
    const font = theme.fontString(t, { level: "small", variant: "numeric" });
    const width = Math.ceil(texts.width(label, font)) + 2 * LABEL_PADDING;
    const left = Math.max(
      box.left(region),
      Math.min(box.left(region) + x - width / 2, box.right(region) - width),
    );
    const b = box.construct(
      { x: left, y: box.top(region) - LABEL_GAP - LABEL_HEIGHT },
      width,
      LABEL_HEIGHT,
    );
    card.draw(canvas, t, b);
    canvas.text({
      text: label,
      position: box.center(b),
      font,
      color: t.colors.gray.l11,
      justify: "center",
      align: "center",
    });
  }
}

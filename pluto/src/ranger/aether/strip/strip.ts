// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { color as clientColor, ranger } from "@synnaxlabs/client";
import { theme } from "@synnaxlabs/lyra/theme";
import {
  bounds,
  box,
  color,
  location,
  TimeSpan,
  TimeStamp,
  type TimestampFormat,
  xy,
} from "@synnaxlabs/x";

import { color as aetherColor } from "@/color/aether";
import type { text } from "@/text/aether";
import { card } from "@/vis/card/aether";
import type { draw2d } from "@/vis/draw2d";

/** @returns the color with its OKLCH lightness set, keeping its chroma and hue. */
const withLightness = (c: color.Color, l: number, alpha = 255): color.Color => {
  const [, ch, h] = color.oklch(c);
  return color.fromOKLCH([l, ch, h, alpha / 255]);
};

/** A range's bar in the annotation strip, in canvas pixels. */
export interface Bar {
  range: ranger.Range;
  color: color.Color;
  /** color with its lightness clamped to read on the theme. */
  display: color.Color;
  /** The range's start and end, past the plot edges. */
  start: number;
  end: number;
  /** The drawn bounds, clamped to the plot. */
  x0: number;
  x1: number;
  lane: number;
  /** True when the range holds another range, so a fill would tint its children. */
  enclosing: boolean;
  /** True when the range started and has not ended. */
  running: boolean;
  /** True when a seam cuts the bar at its start, as the plot edge does. */
  startCut: boolean;
  /** True when a seam cuts the bar at its end. */
  endCut: boolean;
}

const MIN_WIDTH = 4;
const LANE_HEIGHT = 20;
const THIN_LANE_HEIGHT = 4;
const LANE_GAP = 2;
const PADDING = 4;
const NAMED_LANES = 3;
const THIN_LANES = 4;
const LABEL_PADDING = 6;
const MIN_LABEL_WIDTH = 16;
const LABEL_FADE = 13;
const DIMMED_ALPHA = 0.5;
const EDGE_ALPHA = 0.45;
const HOVERED_EDGE_ALPHA = 0.9;
const HOVERED_FILL_SCALE = 1.6;
const TOOLTIP_NAME_WIDTH = 240;
const SWATCH_SIZE = 8;
const SWATCH_INDENT = 14;
const FADE_WIDTH = 40;
const PULSE_PERIOD = 1600;
const TIME_GAP = 6;
const TIME_ALPHA = 0.7;
const MIN_NAME_WIDTH = 40;
const HEAD_WIDTH = 2;
const HEAD_GLOW = 24;
const HEAD_GLOW_ALPHA = 0.35;
const HEAD_SPACE = 6;

interface Shades {
  fill: number;
  bar: number;
  hoveredBar: number;
  stroke: number;
  label: number;
}

const DARK: Shades = {
  fill: 0.08,
  bar: 0.17,
  hoveredBar: 0.28,
  stroke: 0.6,
  label: 0.9,
};
const LIGHT: Shades = {
  fill: 0.06,
  bar: 0.12,
  hoveredBar: 0.21,
  stroke: 0.7,
  label: 0.34,
};

const shades = (t: theme.Theme): Shades =>
  color.isDark(t.colors.gray.l0) ? DARK : LIGHT;

/** A thin lane has no name, so it reads only on hover. */
const isThin = (lane: number): boolean => lane >= NAMED_LANES;

const laneOffset = (lane: number): number =>
  Math.min(lane, NAMED_LANES) * (LANE_HEIGHT + LANE_GAP) +
  Math.max(0, lane - NAMED_LANES) * (THIN_LANE_HEIGHT + LANE_GAP);

/** @returns the height of a strip with the given number of lanes. */
export const height = (lanes: number): number =>
  lanes === 0 ? 0 : 2 * PADDING + laneOffset(lanes) - LANE_GAP;

const widen = (lo: number, hi: number): [number, number] => {
  if (hi - lo >= MIN_WIDTH) return [lo, hi];
  const mid = (lo + hi) / 2;
  return [mid - MIN_WIDTH / 2, mid + MIN_WIDTH / 2];
};

const span = (b: Bar): number => b.end - b.start;

export interface Layout {
  bars: Bar[];
  lanes: number;
}

/**
 * Places each range in the first lane that is free at its start and below every range
 * that holds it, so a parent sits above its children. Lanes pack in time, so a zoom
 * never moves a range to another lane. Ranges past the last thin lane share it. Ranges
 * with no color, or a named color not in named, get no bar.
 * @param position - Maps a timestamp in nanoseconds to a canvas x position.
 * @param named - The named colors by key.
 * @param now - A range runs when now is inside it.
 * @param newest - The newest sample of a live plot. A running range's bar ends there,
 * or at now when it is undefined.
 * @param extents - The times in nanoseconds of each segment of an axis with breaks. A
 * range gets a bar in each segment it overlaps, cut at each seam, and no bar when it
 * overlaps none.
 */
export const layout = (
  ranges: ranger.Range[],
  region: box.Box,
  position: (value: number) => number,
  t: theme.Theme,
  named: Map<clientColor.Key, clientColor.Named>,
  now: TimeStamp,
  newest?: TimeStamp,
  extents: bounds.Bounds[] = [bounds.INFINITE],
): Layout => {
  const bars = ranges.flatMap((range): Bar[] => {
    if (range.color == null) return [];
    const c = aetherColor.resolve(range.color, named, t);
    if (c == null) return [];
    const start = position(Number(range.timeRange.start.valueOf()));
    const running =
      !now.before(range.timeRange.start) && now.before(range.timeRange.end);
    let end = position(Number(range.timeRange.end.valueOf()));
    if (running)
      end = Math.max(start, Math.min(end, position(Number((newest ?? now).valueOf()))));
    const [x0, x1] = widen(
      Math.max(start, box.left(region)),
      Math.min(end, box.right(region)),
    );
    return [
      {
        range,
        color: c,
        display: theme.legible(c, t),
        start,
        end,
        x0,
        x1,
        lane: 0,
        enclosing: false,
        running,
        startCut: false,
        endCut: false,
      },
    ];
  });
  bars.sort((a, b) => a.start - b.start || span(b) - span(a));
  // The time bounds of the last range in each lane.
  const last: bounds.Bounds[] = [];
  for (const [i, bar] of bars.entries()) {
    const lower = Number(bar.range.timeRange.start.valueOf());
    const upper = Number(bar.range.timeRange.end.valueOf());
    const below = last.findLastIndex((l) => l.lower <= lower && l.upper >= upper) + 1;
    let lane = last.findIndex((l, j) => j >= below && l.upper <= lower);
    if (lane === -1) lane = last.length;
    last[lane] = { lower, upper };
    bar.lane = Math.min(lane, NAMED_LANES + THIN_LANES - 1);
    for (let j = i + 1; j < bars.length && bars[j].start <= bar.end; j++)
      if (bars[j].end <= bar.end && span(bars[j]) < span(bar)) {
        bar.enclosing = true;
        break;
      }
  }
  const lanes = Math.min(last.length, NAMED_LANES + THIN_LANES);
  if (extents.length < 2) return { bars, lanes };
  return { bars: bars.flatMap((bar) => cut(bar, extents, region, position)), lanes };
};

// cut returns a bar for each extent that the bar overlaps, cut at the edges of the
// extent.
const cut = (
  bar: Bar,
  extents: bounds.Bounds[],
  region: box.Box,
  position: (value: number) => number,
): Bar[] => {
  const lower = Number(bar.range.timeRange.start.valueOf());
  const upper = Number(bar.range.timeRange.end.valueOf());
  return extents.flatMap((e) => {
    if (upper < e.lower || lower > e.upper) return [];
    const startCut = lower < e.lower;
    const endCut = upper > e.upper;
    const start = startCut ? position(e.lower) : bar.start;
    const end = endCut ? Math.min(position(e.upper), bar.end) : bar.end;
    if (end < start) return [];
    const [x0, x1] = widen(
      Math.max(start, box.left(region)),
      Math.min(end, box.right(region)),
    );
    return [{ ...bar, start, end, x0, x1, startCut, endCut }];
  });
};

const barBox = (bar: Bar, region: box.Box, lanes: number): box.Box => {
  const y = box.top(region) - height(lanes) + PADDING + laneOffset(bar.lane);
  const bottom = y + (isThin(bar.lane) ? THIN_LANE_HEIGHT : LANE_HEIGHT);
  return box.construct({ x: bar.x0, y }, { x: bar.x1, y: bottom });
};

/** @returns the narrowest bar under the cursor, or null. */
export const hitTest = (
  bars: Bar[],
  region: box.Box,
  lanes: number,
  cursor: xy.XY,
): Bar | null => {
  let hit: Bar | null = null;
  for (const bar of bars) {
    const b = barBox(bar, region, lanes);
    const target = box.construct(
      { x: box.left(b) - 2, y: box.top(b) - LANE_GAP / 2 },
      { x: box.right(b) + 2, y: box.bottom(b) + LANE_GAP / 2 },
    );
    if (
      box.contains(target, cursor) &&
      (hit == null || bar.x1 - bar.x0 < hit.x1 - hit.x0)
    )
      hit = bar;
  }
  return hit;
};

// sameRange returns true when bar is a piece of the hovered range. A seam cuts one
// range into several bars.
const sameRange = (bar: Bar, hovered: Bar | null): boolean =>
  hovered != null && bar.range.key === hovered.range.key;

/**
 * Draws each range's edges and fill in the plot. A range that holds another range has
 * no fill. A hovered range is the only one drawn, and it always fills.
 */
export const drawFills = (
  canvas: draw2d.Canvas,
  t: theme.Theme,
  bars: Bar[],
  region: box.Box,
  hovered: Bar | null,
): void => {
  const { fill } = shades(t);
  const top = box.top(region);
  const bottom = box.bottom(region);
  const shown = hovered == null ? bars : bars.filter((b) => sameRange(b, hovered));
  for (const bar of shown) {
    if (hovered == null && bar.enclosing) continue;
    canvas.box({
      region: box.construct({ x: bar.x0, y: top }, { x: bar.x1, y: bottom }),
      fill: color.setOpacity(
        bar.display,
        hovered != null ? fill * HOVERED_FILL_SCALE : fill,
      ),
    });
  }
  for (const bar of shown) {
    const stroke = color.setOpacity(
      bar.display,
      hovered != null ? HOVERED_EDGE_ALPHA : EDGE_ALPHA,
    );
    const edges = [bar.startCut ? null : bar.start, bar.endCut ? null : bar.end];
    for (const x of edges) {
      if (x == null || x < box.left(region) || x > box.right(region)) continue;
      const crisp = Math.round(x) + 0.5;
      canvas.line({
        stroke,
        lineWidth: 1,
        lineDash: 0,
        start: { x: crisp, y: top },
        end: { x: crisp, y: bottom },
      });
    }
  }
};

/**
 * Draws the strip's bars above the plot. A hovered bar dims the others. A side cut by
 * the plot edge fades out. A running bar whose end is in view ends in a pulsing head.
 */
export const drawBars = (
  canvas: draw2d.Canvas,
  t: theme.Theme,
  bars: Bar[],
  region: box.Box,
  lanes: number,
  hovered: Bar | null,
  now: TimeStamp,
): void => {
  const s = shades(t);
  const radius = Math.round(t.sizes.border.radius.tiny * t.sizes.base);
  // Widest first, so a narrow bar that shares a thin lane with a wide one stays on top.
  const order = [...bars].sort((a, b) => b.x1 - b.x0 - (a.x1 - a.x0));
  for (const bar of order) {
    const b = barBox(bar, region, lanes);
    const lit = sameRange(bar, hovered);
    canvas.globalAlpha = hovered != null && !lit ? DIMMED_ALPHA : 1;
    if (isThin(bar.lane)) {
      canvas.fillStyle = color.hex(bar.display);
      canvas.fillRect(box.left(b), box.top(b), box.width(b), box.height(b));
      continue;
    }
    const cutLeft = bar.startCut || bar.start < box.left(region);
    const cutRight = bar.endCut || bar.end > box.right(region);
    const left = cutLeft ? 0 : radius;
    const right = cutRight ? 0 : radius;
    const radii = [left, right, right, left];
    const tint = lit ? s.hoveredBar : s.bar;
    const fill = color.over(bar.color, t.colors.gray.l0, tint);
    const stroke = color.setOpacity(bar.display, s.stroke);
    const paint = (c: color.Color): string | CanvasGradient =>
      cutLeft || cutRight ? fadeEdges(canvas, b, c, cutLeft, cutRight) : color.hex(c);
    canvas.beginPath();
    canvas.roundRect(box.left(b), box.top(b), box.width(b), box.height(b), radii);
    canvas.fillStyle = paint(fill);
    canvas.fill();
    canvas.beginPath();
    canvas.roundRect(
      box.left(b) + 0.5,
      box.top(b) + 0.5,
      box.width(b) - 1,
      box.height(b) - 1,
      radii,
    );
    canvas.strokeStyle = paint(stroke);
    canvas.lineWidth = 1;
    canvas.setLineDash([]);
    canvas.stroke();
    let x1 = box.right(b) - LABEL_PADDING;
    if (bar.running && !cutRight) {
      drawHead(canvas, b, radii, bar.display, now);
      x1 -= HEAD_SPACE;
    }
    drawLabel(
      canvas,
      t,
      bar.range.name,
      timeOf(bar, now),
      box.left(b) + LABEL_PADDING,
      x1,
      box.center(b).y,
      withLightness(bar.display, s.label),
    );
  }
  canvas.globalAlpha = 1;
};

// Draws the name from x0, and the time against x1 when both fit.
const drawLabel = (
  canvas: draw2d.Canvas,
  t: theme.Theme,
  name: string,
  time: string,
  x0: number,
  x1: number,
  y: number,
  c: color.Color,
): void => {
  const width = x1 - x0;
  if (width < MIN_LABEL_WIDTH) return;
  const timeFont = theme.fontString(t, { level: "small", variant: "numeric" });
  canvas.font = timeFont;
  const timeWidth = canvas.textDimensions(time).width;
  const nameFont = theme.fontString(t, { level: "small" });
  canvas.font = nameFont;
  const nameWidth = canvas.textDimensions(name).width;
  const room = width - TIME_GAP - timeWidth;
  const timed = room >= Math.min(nameWidth, MIN_NAME_WIDTH);
  if (timed)
    canvas.text({
      text: time,
      position: { x: x1, y },
      font: timeFont,
      color: color.setOpacity(c, TIME_ALPHA),
      justify: "right",
      align: "center",
    });
  canvas.text({
    text: name,
    position: { x: x0, y },
    font: nameFont,
    color: c,
    align: "center",
    fade: { width: timed ? Math.min(nameWidth, room) : width, length: LABEL_FADE },
  });
};

// Returns the time a running range has run as T+h:mm:ss, or the length of any other.
const timeOf = (bar: Bar, now: TimeStamp): string => {
  const { start, span } = bar.range.timeRange;
  if (!bar.running) return span.toString("semantic");
  return `T+${clockOf(new TimeSpan(now.valueOf() - start.valueOf()))}`;
};

// Returns the span as h:mm:ss, with a day count first from one day on.
const clockOf = (span: TimeSpan): string => {
  const total = Math.floor(span.seconds);
  const pad = (n: number): string => String(n).padStart(2, "0");
  const h = Math.floor(total / 3600);
  const clock = `${pad(Math.floor((total % 3600) / 60))}:${pad(total % 60)}`;
  return h < 24 ? `${h}:${clock}` : `${Math.floor(h / 24)}d ${pad(h % 24)}:${clock}`;
};

// Returns a fill that fades out over each cut end of the box.
const fadeEdges = (
  canvas: draw2d.Canvas,
  b: box.Box,
  c: color.Color,
  cutLeft: boolean,
  cutRight: boolean,
): CanvasGradient => {
  const gradient = canvas.createLinearGradient(box.left(b), 0, box.right(b), 0);
  const f = Math.min(0.5, FADE_WIDTH / box.width(b));
  const solid = color.hex(c);
  const clear = color.hex(color.setOpacity(c, 0));
  gradient.addColorStop(0, cutLeft ? clear : solid);
  gradient.addColorStop(f, solid);
  gradient.addColorStop(1 - f, solid);
  gradient.addColorStop(1, cutRight ? clear : solid);
  return gradient;
};

// Draws a bright cap that bends around the right corners of the box, with a glow inside
// the bar that pulses.
const drawHead = (
  canvas: draw2d.Canvas,
  b: box.Box,
  radii: number[],
  c: color.Color,
  now: TimeStamp,
): void => {
  const x = box.right(b);
  const phase = (now.milliseconds % PULSE_PERIOD) / PULSE_PERIOD;
  const alpha = HEAD_GLOW_ALPHA * (0.5 + 0.5 * Math.cos(2 * Math.PI * phase));
  const glow = canvas.createLinearGradient(x - HEAD_GLOW, 0, x, 0);
  glow.addColorStop(0, color.hex(color.setOpacity(c, 0)));
  glow.addColorStop(1, color.hex(color.setOpacity(c, alpha)));
  canvas.beginPath();
  canvas.roundRect(box.left(b), box.top(b), box.width(b), box.height(b), radii);
  canvas.fillStyle = glow;
  canvas.fill();
  const radius = radii[1];
  const corner = Math.max(0, radius - HEAD_WIDTH / 2);
  const r = x - HEAD_WIDTH / 2;
  const top = box.top(b) + HEAD_WIDTH / 2;
  const bottom = box.bottom(b) - HEAD_WIDTH / 2;
  canvas.beginPath();
  canvas.moveTo(r - radius, top);
  canvas.arcTo(r, top, r, bottom, corner);
  canvas.arcTo(r, bottom, r - radius, bottom, corner);
  canvas.lineTo(r - radius, bottom);
  canvas.strokeStyle = color.hex(c);
  canvas.lineWidth = HEAD_WIDTH;
  canvas.stroke();
};

// Redraw delays in milliseconds: each second for T+, and 15 Hz while a head pulses. A
// faster pulse repaints the whole canvas more often for no visible gain.
const CLOCK_PERIOD = 1000;
/** The shortest delay between two draws of a strip that changes on its own. */
export const HEAD_PERIOD = 66;

/** @returns the milliseconds until a running bar changes, or undefined with none. */
export const runningDelay = (bars: Bar[], region: box.Box): number | undefined => {
  const running = bars.filter((b) => b.running);
  if (running.length === 0) return undefined;
  // A seam that cuts a running bar hides its head, so that piece does not pulse.
  const pulses = running.some((b) => !b.endCut && b.end <= box.right(region));
  return pulses ? HEAD_PERIOD : CLOCK_PERIOD;
};

const DAY = 86_400_000_000_000n;

// Within a day, the start shows its date only when it is in another year.
const formatStart = (start: TimeStamp, span: TimeSpan, now: TimeStamp): string => {
  let format: TimestampFormat = "preciseTime";
  if (span.valueOf() > DAY) format = "dateTime";
  else if (start.localYear !== now.localYear) format = "preciseDate";
  return start.toString(format, "local", now);
};

/** Draws the hovered range's name, start, end, and duration next to the cursor. */
export const drawTooltip = (
  canvas: draw2d.Canvas,
  texts: text.Service,
  t: theme.Theme,
  bar: Bar,
  cursor: xy.XY,
  region: box.Box,
  now: TimeStamp,
): void => {
  const { name, timeRange } = bar.range;
  let details: string[];
  if (bar.running) {
    const ran = new TimeSpan(now.valueOf() - timeRange.start.valueOf());
    details = [
      `Started ${formatStart(timeRange.start, ran, now)}`,
      `Running for ${ran.toString("semantic")}`,
    ];
    if (timeRange.end.before(TimeStamp.MAX))
      details.push(`Ends ${timeRange.end.toString("dateTime", "local", now)}`);
  } else {
    const format = timeRange.span.valueOf() > DAY ? "dateTime" : "preciseTime";
    const start = formatStart(timeRange.start, timeRange.span, now);
    const end = timeRange.end.toString(format, "local", now);
    details = [`${start} to ${end}`, timeRange.span.toString()];
  }
  const detailFont = theme.fontString(t, {
    level: "small",
    weight: 400,
    variant: "numeric",
  });
  const nameFont = theme.fontString(t, {
    level: "small",
    weight: 500,
    variant: "prose",
  });
  const detailWidth = Math.max(...details.map((d) => texts.width(d, detailFont)));
  const nameWidth = texts.width(name, nameFont) + SWATCH_INDENT;
  const width = Math.ceil(
    Math.max(detailWidth, Math.min(nameWidth, TOOLTIP_NAME_WIDTH)),
  );
  const names = texts.wrap(name, nameFont, width - SWATCH_INDENT);
  const lines = [...names, ...details];
  const root = { ...location.BOTTOM_LEFT };
  if (cursor.x > box.left(region) + box.width(region) * 0.6) root.x = "right";
  card.list(canvas, t, {
    root,
    offset: xy.construct(12),
    length: lines.length,
    padding: xy.construct(6),
    itemHeight: 14,
    spacing: 3,
    width,
    position: cursor,
    draw: (i, b) => {
      const isName = i < names.length;
      const middle = box.center(b).y;
      if (i === 0)
        canvas.box({
          region: box.construct(
            { x: box.left(b), y: middle - SWATCH_SIZE / 2 },
            SWATCH_SIZE,
            SWATCH_SIZE,
          ),
          fill: bar.color,
          radius: 2,
        });
      canvas.text({
        text: lines[i],
        position: { x: box.left(b) + (isName ? SWATCH_INDENT : 0), y: middle },
        font: isName ? nameFont : detailFont,
        color: isName ? t.colors.gray.l11 : t.colors.gray.l9,
        align: "center",
      });
    },
  });
};

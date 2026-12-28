// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ranger } from "@synnaxlabs/client";
import type { TimeRange } from "@synnaxlabs/x";

import { type View, viewOf } from "@/platform/framer/deletion/time";

/** A range as the dialog draws it. */
export interface DrawnRange {
  key: ranger.Key;
  name: string;
  timeRange: TimeRange;
  /** A CSS color. */
  color?: string;
}

/** A range in its lane of the strip above the bars. */
export interface PlacedRange extends DrawnRange, View {
  lane: number;
  /** Whether the range holds another one, so it gets no fill. */
  enclosing: boolean;
}

const NAMED_LANES = 3;
const LANES = 7;
const NAMED_HEIGHT = 20;
const THIN_HEIGHT = 4;
const GAP = 2;
const PADDING = 4;

/** Whether the lane is too low in the strip to have names. */
export const isThin = (lane: number): boolean => lane >= NAMED_LANES;

export const laneHeight = (lane: number): number =>
  isThin(lane) ? THIN_HEIGHT : NAMED_HEIGHT;

export const laneTop = (lane: number): number =>
  PADDING +
  Math.min(lane, NAMED_LANES) * (NAMED_HEIGHT + GAP) +
  Math.max(0, lane - NAMED_LANES) * (THIN_HEIGHT + GAP);

const stripHeight = (lanes: number): number =>
  lanes === 0 ? 0 : laneTop(lanes) - GAP + PADDING;

/** The ranges in their lanes, by start, and the height of the strip that holds them. */
export interface Strip {
  ranges: PlacedRange[];
  height: number;
}

/**
 * Places the ranges as a plot does: each in the first lane that is free at its start
 * and below every range that holds it. Lanes pack in time, so a zoom moves none.
 */
export const place = (ranges: DrawnRange[]): Strip => {
  const placed: PlacedRange[] = ranges
    .map((r) => ({ ...r, ...viewOf(r.timeRange), lane: 0, enclosing: false }))
    .sort((a, b) => a.start - b.start || b.end - a.end);
  const lanes: View[] = [];
  placed.forEach((r, i) => {
    const holder = lanes.findLastIndex((l) => l.start <= r.start && l.end >= r.end);
    let lane = lanes.findIndex((l, j) => j > holder && l.end <= r.start);
    if (lane === -1) lane = lanes.length;
    lanes[lane] = { start: r.start, end: r.end };
    r.lane = Math.min(lane, LANES - 1);
    for (let j = i + 1; j < placed.length && placed[j].start <= r.end; j++)
      if (placed[j].end <= r.end) {
        r.enclosing = true;
        break;
      }
  });
  return { ranges: placed, height: stripHeight(Math.min(lanes.length, LANES)) };
};

const AXIS_WIDTH = 62;
const AXIS_HEIGHT = 26;
const RIGHT = 10;

/** Where the parts of the timeline are, in pixels. */
export interface Layout {
  view: View;
  left: number;
  right: number;
  /** Where the strip of ranges ends and the bars start. */
  top: number;
  bottom: number;
  /** The width of the timeline, with the room for text past the bars. */
  width: number;
}

export const createLayout = (
  view: View,
  strip: number,
  width: number,
  height: number,
): Layout => ({
  view,
  left: AXIS_WIDTH,
  right: Math.max(AXIS_WIDTH, width - RIGHT),
  top: strip,
  bottom: Math.max(strip, height - AXIS_HEIGHT),
  width,
});

export const perPixel = ({ view, left, right }: Layout): number =>
  (view.end - view.start) / Math.max(1, right - left);

export const xOf = (layout: Layout, time: number): number =>
  layout.left + (time - layout.view.start) / perPixel(layout);

export const timeAt = (layout: Layout, x: number): number =>
  layout.view.start +
  (Math.min(Math.max(x, layout.left), layout.right) - layout.left) * perPixel(layout);

/** Where a stretch of time is on screen, from left to right. */
export interface Extent {
  left: number;
  right: number;
}

export const extentOf = (layout: Layout, { start, end }: View): Extent => ({
  left: Math.max(layout.left, xOf(layout, start)),
  right: Math.min(layout.right, xOf(layout, end)),
});

/** A range on screen. A short one still gets a bar that the pointer can hit. */
export interface DrawnBar {
  range: PlacedRange;
  extent: Extent;
  /** Whether the name fits in the bar, fits beside it, or shows only on hover. */
  name: "inside" | "beside" | "hidden";
}

const MIN_RANGE = 4;
const INSIDE = 44;
/** The space between a narrow bar and the name beside it. */
export const BESIDE_GAP = 5;

/** Estimates the width of a name in the small text of the strip. */
export const widthOf = (name: string): number => name.length * 5.8;

const widen = ({ left, right }: Layout, extent: Extent): Extent => {
  if (extent.right - extent.left >= MIN_RANGE) return extent;
  const half = MIN_RANGE / 2;
  const middle = (extent.left + extent.right) / 2;
  const at = Math.min(Math.max(middle, left + half), right - half);
  return { left: at - half, right: at + half };
};

/** Lays out the ranges in view. Half of a name helps nobody, so a name shows whole. */
export const drawRanges = (layout: Layout, ranges: PlacedRange[]): DrawnBar[] => {
  const { start, end } = layout.view;
  const bars: DrawnBar[] = [];
  // Where the next bar of each lane starts, so a name beside a bar stops there.
  const next = new Map<number, number>();
  for (const range of ranges.toReversed()) {
    if (range.end <= start || range.start >= end) continue;
    const extent = widen(layout, extentOf(layout, range));
    const room = (next.get(range.lane) ?? layout.width) - extent.right - 2 * BESIDE_GAP;
    next.set(range.lane, extent.left);
    let name: DrawnBar["name"] = "hidden";
    if (!isThin(range.lane))
      if (extent.right - extent.left >= INSIDE) name = "inside";
      else if (room >= widthOf(range.name)) name = "beside";

    bars.push({ range, extent, name });
  }
  return bars.reverse();
};

export interface Point {
  x: number;
  y: number;
}

/** @returns the shortest range at the point, which is the innermost one. */
export const rangeAt = (bars: DrawnBar[], { x, y }: Point): PlacedRange | undefined => {
  let hit: PlacedRange | undefined;
  for (const { range, extent, name } of bars) {
    const top = laneTop(range.lane);
    if (y < top - 1 || y > top + laneHeight(range.lane) + 1) continue;
    let { right } = extent;
    if (name === "beside") right += BESIDE_GAP + widthOf(range.name);
    if (x < extent.left - 2 || x > right + 2) continue;
    if (hit == null || range.end - range.start < hit.end - hit.start) hit = range;
  }
  return hit;
};

export type Edge = "start" | "end";

export const EDGES: Edge[] = ["start", "end"];

/** The label of a handle, under the axis. */
export interface Chip {
  edge: Edge;
  left: number;
}

export const CHIP_WIDTH = 126;
const CHIP_GAP = 4;
const CHIP_CLEAR = 24;

/** Centers each chip on its handle, and moves two apart that would overlap. */
export const placeChips = (
  { left, width }: Layout,
  handles: Partial<Record<Edge, number>>,
): Chip[] => {
  const { start: a, end: b } = handles;
  const [first, last] = [left - 8, width - CHIP_WIDTH];
  const within = (at: number): number => Math.min(Math.max(at, first), last);
  const chips: Chip[] = [];
  if (a != null) chips.push({ edge: "start", left: within(a - CHIP_WIDTH / 2) });
  if (b != null) chips.push({ edge: "end", left: within(b - CHIP_WIDTH / 2) });
  if (a == null || b == null) return chips;
  const apart = CHIP_WIDTH + CHIP_GAP;
  const [start, stop] = chips;
  if (stop.left >= start.left + apart) return chips;
  const middle = (a + b) / 2;
  start.left = Math.max(first, Math.min(middle + CHIP_GAP / 2, last) - apart);
  stop.left = start.left + apart;
  return chips;
};

/** Whether a chip covers the label of the axis at x. */
export const isCovered = (chips: Chip[], x: number): boolean =>
  chips.some(({ left }) => x > left - CHIP_CLEAR && x < left + CHIP_WIDTH + CHIP_CLEAR);

/** The sizes to label on the axis: about five round numbers. */
export const sizeTicks = (most: number): number[] => {
  if (most <= 0) return [];
  const raw = most / 4.5;
  const power = 10 ** Math.floor(Math.log10(raw));
  const step = [1, 2, 2.5, 5, 10].map((n) => n * power).find((s) => s >= raw)!;
  const ticks: number[] = [];
  for (let size = 0; size <= most; size += step) ticks.push(size);
  return ticks;
};

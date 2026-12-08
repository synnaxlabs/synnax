// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type box, type dimensions, direction, type location } from "@synnaxlabs/x";
import { z } from "zod";

import { grid } from "@/vis/grid";

/** A track beside the plot, with the parts of its size that an axis takes. */
export const trackZ = grid.regionZ.extend({
  /** The size of the tick labels across the track. */
  ticks: z.number(),
  /** The size of the axis label across the track. */
  label: z.number(),
});
export type Track = z.infer<typeof trackZ>;

/** The tracks beside the plot, keyed as the grid keys its regions. */
export const tracksZ = z.record(z.string(), trackZ);
export type Tracks = z.infer<typeof tracksZ>;

/** The key of the range strip's track. */
export const STRIP_KEY = "range-strip";

// An axis sits next to the plot, and the strip sits outside the top axes.
const AXIS_ORDER = 1;
const STRIP_ORDER = 3;

// A size that shrinks by this many pixels or fewer keeps its track, so the plot does
// not move each time a tick label narrows.
const SHRINK_THRESHOLD = 7;

/**
 * @returns the size a track takes for next, given the size it took last. A track grows
 * at once and shrinks only past SHRINK_THRESHOLD.
 */
export const settle = (prev: number | undefined, next: number): number =>
  prev == null || next > prev || next < prev - SHRINK_THRESHOLD ? next : prev;

/**
 * @returns the size of an axis label across its track.
 * @param dir - The direction of the axis.
 * @param dims - The dimensions of the label text.
 * @param labelDirection - The direction the label text runs in.
 */
export const labelSize = (
  dir: direction.Direction,
  dims: dimensions.Dimensions,
  labelDirection: direction.Crude,
): number => {
  if (dir === "y") {
    const size = dims[direction.dimension(direction.construct(labelDirection))];
    return size > 0 ? size + 9 : size;
  }
  const size = dims.height * 1.3;
  return size > 0 ? size + 12 : size;
};

/** The sizes that one axis takes beside the plot, in pixels. */
export interface Axis {
  /** The key of the axis's track. */
  key: string;
  loc: location.Outer;
  /** The size of the tick labels across the axis. */
  ticks: number;
  /** The size of the axis label across the axis, from labelSize. */
  label: number;
}

export interface LayoutProps {
  /** The axes, in the order the grid places axes that share a side. */
  axes: Axis[];
  /** The height of the range strip, or undefined when the plot has none. */
  strip?: number;
  /** The box that holds the plot and its tracks. */
  container: box.Box;
  /** The tracks of the last layout. */
  prev: Tracks;
}

export interface Layout {
  tracks: Tracks;
  plot: box.Box;
}

const isX = (loc: location.Outer): boolean => loc === "top" || loc === "bottom";

/**
 * @returns the tracks beside the plot and the box of the plot. Tick sizes and x axis
 * label sizes settle against the last layout. A y axis label and the strip take their
 * size at once, as their text and lanes change only on an edit or a new range.
 */
export const layout = ({ axes, strip, container, prev }: LayoutProps): Layout => {
  const tracks: Tracks = {};
  axes.forEach(({ key, loc, ticks: nextTicks, label: nextLabel }) => {
    const p = prev[key];
    const ticks = settle(p?.ticks, nextTicks);
    const label = isX(loc) ? settle(p?.label, nextLabel) : nextLabel;
    tracks[key] = { key, loc, order: AXIS_ORDER, size: ticks + label, ticks, label };
  });
  if (strip != null)
    tracks[STRIP_KEY] = {
      key: STRIP_KEY,
      loc: "top",
      order: STRIP_ORDER,
      size: strip,
      ticks: 0,
      label: 0,
    };
  return { tracks, plot: grid.visualizationBox(tracks, container) };
};

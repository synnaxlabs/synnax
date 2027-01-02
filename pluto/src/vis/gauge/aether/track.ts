// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type bounds, type box, color, type dimensions, type xy } from "@synnaxlabs/x";

import type { draw2d } from "@/vis/draw2d";

/**
 * A part of a track from one edge to the other, in px out of its outer edge. The target
 * is outside that edge, so a part of the track has distances below 0.
 */
export interface Lane {
  from: number;
  to: number;
}

/** The parts that a track has side by side. */
export interface Lanes {
  /** How wide the track is from edge to edge, in px. */
  width: number;
  /** Where the threshold bands are, or null with no bands. */
  limits: Lane | null;
  /** Where the color is, or null when the value has no color of its own. */
  color: Lane | null;
}

/** What sets the lanes that {@link lanesOf} returns. */
export interface LanesOptions {
  look: { track: number; limits: number; color: number; gap: number };
  /** Whether the value has threshold bands. */
  banded: boolean;
  /** The color that the user picked. */
  color?: color.Color;
  /** The widths that the user set, in px. */
  barWidth?: number;
  redlineWidth?: number;
}

/**
 * @returns the lanes of a track. The limits and the color each have their own while the
 * value has both, and one of them alone takes the whole track. A transparent color has
 * no lane.
 */
export const lanesOf = ({
  look,
  banded,
  color: c,
  barWidth,
  redlineWidth,
}: LanesOptions): Lanes => {
  const colored = c != null && color.opacity(c) > 0;
  if (banded && colored) {
    const limits = redlineWidth ?? look.limits;
    const width = limits + look.gap + (barWidth ?? look.color);
    return {
      width,
      limits: { from: -limits, to: 0 },
      color: { from: -width, to: -limits - look.gap },
    };
  }
  const width = (banded ? redlineWidth : barWidth) ?? look.track;
  const whole = { from: -width, to: 0 };
  return {
    width,
    limits: banded ? whole : null,
    color: !banded && (colored || c == null) ? whole : null,
  };
};

/** Where a text goes, by its vertical middle. */
export interface Place {
  position: xy.XY;
  justify: CanvasTextAlign;
}

/** Where the value and its unit go. */
export interface ReadingPlace {
  value: Place;
  unit: Place;
}

/** What the texts of a track measure, in px. */
export interface TextSizes {
  /** The widest value that the range holds, for each px of its text size. */
  widest: number;
  /** The widest number along the track, or 0 with no numbers. */
  number: number;
}

/** A tick with the text of its number, if it has one. */
export interface Tick {
  /** Where the tick is along the track, from 0 to 1. */
  at: number;
  /** The length of the tick in px. */
  length: number;
  text?: string;
}

/**
 * A path is the line that a value moves along, bent into a ring or straight. It places
 * each point by its part of the path, from 0 to 1, and its distance in px out of the
 * outer edge of the track.
 */
export interface Path {
  point: (at: number, out: number) => xy.XY;
  /** @returns the part of the path that a length in px takes at a distance out. */
  partOf: (px: number, out: number) => number;
  /**
   * Adds the outline of a part of a lane to the path of a canvas.
   * @param radius - The corner radius at the lower and at the upper end, in px.
   */
  outline: (
    canvas: draw2d.Canvas,
    part: bounds.Bounds,
    lane: Lane,
    radius: bounds.Bounds,
  ) => void;
  /** Adds a line along the path to the path of a canvas. */
  line: (canvas: draw2d.Canvas, part: bounds.Bounds, out: number) => void;
  /** @returns a fill that goes from one color to another along a part of the path. */
  gradient: (
    canvas: draw2d.Canvas,
    part: bounds.Bounds,
    from: color.Color,
    to: color.Color,
  ) => CanvasGradient;
}

/** Where the triangle at the target goes, in px out of the outer edge. */
export interface Target {
  /** Where its point is, which aims at the track. */
  tip: number;
  /** Where its flat end is. */
  end: number;
  /** The width of the line from the triangle back to the pointer. */
  line: number;
}

/** How a track places the value and its unit. */
export interface Reading {
  /** The text size of the unit, in px. */
  unit: number;
  /** @returns the text size of the value, in px. */
  size: (texts: TextSizes) => number;
  /** @returns where the value and its unit go, from their sizes and widths in px. */
  place: (valueSize: number, valueWidth: number, unitWidth: number) => ReadingPlace;
}

/**
 * What the ticks of a track go by: round numbers, a number of equal parts with a number
 * at each end, or zero alone, with its number or without.
 */
export type Ticks =
  | { by: "round" }
  | { by: "parts"; count: number }
  | { by: "zero"; numbered: boolean }
  | { by: "none" };

/** A track is a path with its widths, and the places of all that goes along it. */
export interface Track {
  readonly path: Path;
  readonly lanes: Lanes;
  /** The room that the track, its texts, and its target take. */
  readonly box: box.Box;
  /** The gap between the inner edge and a tick, and the length of a tick, in px. */
  readonly tick: { gap: number; length: number };
  readonly ticks: Ticks;
  /** The text size of the numbers along the track, in px. */
  readonly numberSize: number;
  /** The width of the pointer at the value, in px. */
  readonly pointer: number;
  readonly target: Target;
  /**
   * @returns where the number of a tick goes, or null when something covers its place.
   * @param size - The width and the height of the number, in px.
   */
  beside: (tick: Tick, size: dimensions.Dimensions) => Place | null;
  /** Where the numbers of the two ends go, or null when the ends show none. */
  readonly ends: [Place, Place] | null;
  /** Null on a track that shows no value. */
  readonly reading: Reading | null;
}

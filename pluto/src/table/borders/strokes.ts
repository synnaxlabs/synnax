// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { color, table } from "@synnaxlabs/client";
import { box, color as xcolor, deep, direction, xy } from "@synnaxlabs/x";

import { edgeAt, isDrawn, isInside, lineOf } from "@/table/borders/borders";
import type { CellFormat, RowFormat } from "@/table/format";
import type { Merge } from "@/table/merge";
import { type Sizes, totalOf } from "@/table/sizing";

/** What the overlay draws on one edge. */
export interface Stroke extends table.Line {
  /** Whether the stroke is a gridline, and not a line that a person set. */
  grid: boolean;
  /** Whether the stroke shows that cells go on out of view under the frozen ones. */
  edge?: boolean;
}

/** An edge inside a merged cell, which never draws. */
const INSIDE = null;

/**
 * The strokes of a table. It works each one out on demand, so a large table costs only
 * the edges that something draws.
 */
export interface Strokes {
  /** How many columns (x) and rows (y) the table has. */
  count: xy.XY;
  /**
   * @returns what an edge draws, by the direction, the index and the span of an
   * {@link Edge}. It is undefined for nothing, and null inside a merged cell.
   */
  at: (
    direction: direction.Direction,
    index: number,
    span: number,
  ) => Stroke | typeof INSIDE | undefined;
}

const countOf = (rows: RowFormat[]): xy.XY => ({
  x: rows[0]?.cells.length ?? 0,
  y: rows.length,
});

const GRIDLINE: Stroke = { style: "solid", width: 1, grid: true };

const isFilled = (fill?: color.Ref): boolean =>
  fill != null && (fill.type === "named" || xcolor.opacity(fill.value) > 0);

export interface ConstructOptions {
  gridlines: boolean;
  /**
   * Whether the letters and numbers show. Their borders are the gridlines at the top
   * and the left of the cells.
   */
  indicators: boolean;
  merges: Merge.Merges;
}

/** @returns the lines and the gridlines of a table. A fill hides the ones round it. */
export const construct = (
  rows: RowFormat[],
  { gridlines, indicators, merges }: ConstructOptions,
): Strokes => {
  // A merged cell shows the fill of its first cell.
  const isCellFilled = (cell?: CellFormat): boolean => {
    const start = merges.get(cell?.key ?? "")?.start;
    const shown = start == null ? cell : rows[start.y]?.cells[start.x];
    return isFilled(shown?.fillColor);
  };
  const at: Strokes["at"] = (direction, index, span) => {
    const edge = edgeAt(rows, direction, index, span);
    const { before, after } = edge;
    if (before == null && after == null) return undefined;
    if (isInside(merges, edge)) return INSIDE;
    const line = lineOf(edge);
    if (isDrawn(line)) return { ...line, grid: false };
    if (line != null || !gridlines || (indicators && index === 0)) return undefined;
    if (isCellFilled(before?.cell) || isCellFilled(after?.cell)) return undefined;
    return GRIDLINE;
  };
  return { count: countOf(rows), at };
};

/** The first column (x) and row (y) after the frozen ones, when they are hidden. */
export type Covered = Partial<xy.XY>;

// Thicker than a gridline, because it is the only sign that rows are out of view.
const EDGE: Stroke = { ...GRIDLINE, width: 2, edge: true };

/** @returns the strokes with a line where cells go on out of view. */
export const showEdges = (strokes: Strokes, covered: Covered): Strokes => ({
  count: strokes.count,
  at: (dir, index, span) => {
    const stroke = strokes.at(dir, index, span);
    if (index !== covered[direction.swap(dir)]) return stroke;
    return stroke === undefined || stroke?.grid === true ? EDGE : stroke;
  },
});

const OUTLINE: Stroke = { style: "solid", width: 2, grid: false };

/**
 * @returns one line round the selected cells.
 * @param covered - A selected cell there has no line at its near edge, which is the one
 * of the frozen cells.
 */
export const outline = (
  rows: RowFormat[],
  selected: string[],
  covered: Covered = {},
): Strokes => {
  const keys = new Set(selected);
  const at: Strokes["at"] = (dir, index, span) => {
    if (keys.size === 0) return undefined;
    const { before, after } = edgeAt(rows, dir, index, span);
    const isBefore = before != null && keys.has(before.cell.key);
    const isAfter = after != null && keys.has(after.cell.key);
    if (isBefore === isAfter) return undefined;
    return isAfter && index === covered[direction.swap(dir)] ? undefined : OUTLINE;
  };
  return { count: countOf(rows), at };
};

/**
 * @returns how much of the width lies above or to the left of an edge. A line inside
 * the table is centered on its edge, and an outer one stays inside the table. One at
 * the edge of the frozen cells stays inside them, so their part never cuts it.
 * @param frozen - How many rows or columns stay in view.
 */
const leading = (
  width: number,
  index: number,
  last: number,
  frozen: number,
): number => {
  if (index === 0) return 0;
  return index === last || index === frozen ? width : Math.ceil(width / 2);
};

/** @returns the height that the bottom line of a cell takes from it. */
export type BottomInsetOf = (row: number, column: number) => number;

/**
 * @returns the {@link BottomInsetOf} of a table. The last frozen row always leaves room
 * for the line of {@link showEdges}, so nothing in it moves when the table scrolls.
 * @param frozen - How many rows stay in view.
 */
export const bottomInsetOf =
  ({ count, at }: Strokes, frozen = 0): BottomInsetOf =>
  (row, column) => {
    const index = row + 1;
    const width = at("x", index, column)?.width ?? 0;
    const least = index === frozen ? EDGE.width : 0;
    return Math.max(leading(width, index, count.y, frozen), least);
  };

/** The radius of each corner of the table in pixels. */
export interface Corners {
  topLeft: number;
  topRight: number;
  bottomLeft: number;
  bottomRight: number;
}

const SQUARE: Corners = { topLeft: 0, topRight: 0, bottomLeft: 0, bottomRight: 0 };

export interface CornersOptions extends Pick<ConstructOptions, "indicators"> {
  /** The radius of a round corner. */
  radius: number;
  covered?: Covered;
}

/**
 * @returns the corners of the table. A corner is round when its two edges look the same
 * and a curve can join them. It is square where the letters or numbers touch it, and
 * where cells go under it, which would show beside the curve.
 */
export const corners = (
  { count, at: strokeAt }: Strokes,
  { indicators, radius, covered = {} }: CornersOptions,
): Corners => {
  if (count.x === 0 || count.y === 0) return SQUARE;
  const at = (top: boolean, left: boolean): number => {
    if (indicators && (top || left)) return 0;
    if ((top && covered.y != null) || (left && covered.x != null)) return 0;
    const flat = strokeAt("x", top ? 0 : count.y, left ? 0 : count.x - 1);
    const upright = strokeAt("y", left ? 0 : count.x, top ? 0 : count.y - 1);
    if (!deep.equal(flat, upright)) return 0;
    const joins = flat == null || (flat.style === "solid" && flat.width <= radius);
    return joins ? radius : 0;
  };
  return {
    topLeft: at(true, true),
    topRight: at(true, false),
    bottomLeft: at(false, true),
    bottomRight: at(false, false),
  };
};

/** A straight line, in pixels from the top left of the cells. */
export interface Segment {
  stroke: Stroke;
  direction: direction.Direction;
  /** Whether the segment is on the outside of the table. */
  outer: boolean;
  /** The center of the line across its direction. */
  center: number;
  start: number;
  end: number;
}

const offsets = (sizes: number[]): number[] => {
  const all = [0];
  for (const size of sizes) all.push(all[all.length - 1] + size);
  return all;
};

// A line is at most this far from its edge, and reaches at most this far over the lines
// that cross its ends.
const REACH = 8;

const meets = (zone: box.Box, { direction, center, start, end }: Segment): boolean =>
  direction === "x"
    ? start < box.right(zone) &&
      end > box.left(zone) &&
      center > box.top(zone) &&
      center < box.bottom(zone)
    : start < box.bottom(zone) &&
      end > box.top(zone) &&
      center > box.left(zone) &&
      center < box.right(zone);

// The part of a zone along one direction, with room for the lines at its ends.
const boundsOf = (dir: direction.Direction, zone?: box.Box): [number, number] => {
  if (zone == null) return [-Infinity, Infinity];
  const [low, high] =
    dir === "x" ? [box.left(zone), box.right(zone)] : [box.top(zone), box.bottom(zone)];
  return [low - REACH, high + REACH];
};

/**
 * @returns the segments in the order to draw them: gridlines first, then lines from
 * thin to thick. One segment covers all neighbors with the same stroke, so its dashes
 * keep an even rhythm.
 * @param frozen - How many columns (x) and rows (y) stay in view.
 * @param zone - The part of the table to draw, from the first cell. A line can end
 * where it leaves the zone. All of the table when absent.
 */
export const segments = (
  strokes: Strokes,
  sizes: Sizes,
  { topLeft, topRight, bottomLeft, bottomRight }: Corners,
  frozen: xy.XY = xy.ZERO,
  zone?: box.Box,
): Segment[] => {
  const positions = { x: offsets(sizes.x), y: offsets(sizes.y) };
  const all: Segment[] = [];
  const bounds = { x: boundsOf("x", zone), y: boundsOf("y", zone) };
  const lane = (dir: direction.Direction, index: number): void => {
    const across = direction.swap(dir);
    const [near, far] = bounds[across];
    const position = positions[across][index];
    if (position < near || position > far) return;
    const ends = positions[dir];
    const last = ends.length - 1;
    const lastIndex = positions[across].length - 1;
    // A line reaches over the lines that cross its ends, so thick corners close.
    const crossing = (at: number): number => {
      const widths = [index - 1, index].map((span) => {
        const crossed = strokes.at(across, at, span);
        return crossed == null || crossed.grid ? 0 : crossed.width;
      });
      return Math.max(...widths);
    };
    const first = index === 0;
    const outer = first || index === lastIndex;
    let startRadius = 0;
    let endRadius = 0;
    if (first) {
      startRadius = topLeft;
      endRadius = dir === "x" ? topRight : bottomLeft;
    } else if (outer) {
      startRadius = dir === "x" ? bottomLeft : topRight;
      endRadius = bottomRight;
    }
    const strokeAt = (span: number) => strokes.at(dir, index, span);
    const [low, high] = bounds[dir];
    const beyond = ends.findIndex((end) => end >= high);
    const stop = beyond === -1 ? last : beyond;
    let from = Math.max(
      0,
      ends.findLastIndex((end) => end <= low),
    );
    let stroke = strokeAt(from);
    // The dashes count from the start of the line, wherever the zone is.
    if (stroke != null && stroke.style !== "solid")
      while (from > 0 && deep.equal(stroke, strokeAt(from - 1))) from--;
    for (let to = from + 1; to <= stop; to++) {
      const next = to < stop ? strokeAt(to) : undefined;
      if (to < stop && deep.equal(stroke, next)) continue;
      if (stroke != null) {
        const lead = leading(stroke.width, index, lastIndex, frozen[across]);
        const before = (width: number, at: number): number =>
          leading(width, at, last, frozen[dir]);
        const [open, shut] = [crossing(from), crossing(to)];
        const segment: Segment = {
          stroke,
          direction: dir,
          outer,
          center: position - lead + stroke.width / 2,
          start: ends[from] + (from === 0 ? startRadius : -before(open, from)),
          end: ends[to] + (to === last ? -endRadius : shut - before(shut, to)),
        };
        if (zone == null || meets(zone, segment)) all.push(segment);
      }
      from = to;
      stroke = next;
    }
  };
  positions.y.forEach((_, index) => lane("x", index));
  positions.x.forEach((_, index) => lane("y", index));
  const order = ({ stroke, outer }: Segment): number =>
    stroke.grid ? Number(outer) : 1 + stroke.width;
  return all.sort((a, b) => order(a) - order(b));
};

/** A quarter circle that joins two outer lines. */
export interface Arc {
  stroke: Stroke;
  /** The SVG path of the center of the line. */
  path: string;
}

/** @returns the round corners that have a line to join. */
export const arcs = (strokes: Strokes, sizes: Sizes, corners: Corners): Arc[] => {
  const { width, height } = totalOf(sizes);
  const arc = (top: boolean, left: boolean, radius: number): Arc[] => {
    if (radius === 0) return [];
    const { count } = strokes;
    const stroke = strokes.at("x", top ? 0 : count.y, left ? 0 : count.x - 1);
    if (stroke == null) return [];
    const half = stroke.width / 2;
    const [x, inX] = left ? [half, radius] : [width - half, width - radius];
    const [y, inY] = top ? [half, radius] : [height - half, height - radius];
    const r = radius - half;
    const sweep = top === left ? 1 : 0;
    return [{ stroke, path: `M${x} ${inY}A${r} ${r} 0 0 ${sweep} ${inX} ${y}` }];
  };
  return [
    ...arc(true, true, corners.topLeft),
    ...arc(true, false, corners.topRight),
    ...arc(false, true, corners.bottomLeft),
    ...arc(false, false, corners.bottomRight),
  ];
};

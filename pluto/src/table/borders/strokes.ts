// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { color, table } from "@synnaxlabs/client";
import { color as xcolor, deep, type direction } from "@synnaxlabs/x";

import { type Edge, edges, isDrawn, lineOf } from "@/table/borders/borders";
import type { RowFormat } from "@/table/format";
import { type Sizes, totalOf } from "@/table/sizing";

/** What the overlay draws on one edge. */
export interface Stroke extends table.Line {
  /** Whether the stroke is a gridline, and not a line that a person set. */
  grid: boolean;
}

/** The strokes of a table, by the index and then the span of their edge. */
export type Strokes = Record<direction.Direction, Array<Array<Stroke | undefined>>>;

const collect = (
  rows: RowFormat[],
  strokeOf: (edge: Edge) => Stroke | undefined,
): Strokes => {
  const strokes: Strokes = { x: [], y: [] };
  for (const edge of edges(rows)) {
    const { direction, index, span } = edge;
    (strokes[direction][index] ??= [])[span] = strokeOf(edge);
  }
  return strokes;
};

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
}

/** @returns the lines and the gridlines of a table. A fill hides the ones round it. */
export const construct = (
  rows: RowFormat[],
  { gridlines, indicators }: ConstructOptions,
): Strokes =>
  collect(rows, (edge) => {
    const line = lineOf(edge);
    if (isDrawn(line)) return { ...line, grid: false };
    const { index, before, after } = edge;
    if (line != null || !gridlines || (indicators && index === 0)) return undefined;
    if (isFilled(before?.cell.fillColor) || isFilled(after?.cell.fillColor))
      return undefined;
    return GRIDLINE;
  });

const OUTLINE: Stroke = { style: "solid", width: 2, grid: false };

const emptyLanes = (count: number, length: number): Strokes["x"] =>
  Array.from({ length: count }, () => new Array<undefined>(length).fill(undefined));

/** @returns one line round the selected cells. */
export const outline = (rows: RowFormat[], selected: string[]): Strokes => {
  const height = rows.length;
  const width = rows[0]?.cells.length ?? 0;
  if (width === 0) return { x: [], y: [] };
  const strokes: Strokes = {
    x: emptyLanes(height + 1, width),
    y: emptyLanes(width + 1, height),
  };
  const keys = new Set(selected);
  const isSelected = (y: number, x: number): boolean => {
    const cell = rows[y]?.cells[x];
    return cell != null && keys.has(cell.key);
  };
  // Only a selected cell has an edge to draw, so the rest of a table costs little.
  rows.forEach(({ cells }, y) =>
    cells.forEach(({ key }, x) => {
      if (!keys.has(key)) return;
      if (!isSelected(y - 1, x)) strokes.x[y][x] = OUTLINE;
      if (!isSelected(y + 1, x)) strokes.x[y + 1][x] = OUTLINE;
      if (!isSelected(y, x - 1)) strokes.y[x][y] = OUTLINE;
      if (!isSelected(y, x + 1)) strokes.y[x + 1][y] = OUTLINE;
    }),
  );
  return strokes;
};

/**
 * @returns how much of the width lies above or to the left of an edge. A line inside
 * the table is centered on its edge, and an outer one stays inside the table.
 */
const leading = (width: number, index: number, last: number): number => {
  if (index === 0) return 0;
  return index === last ? width : Math.ceil(width / 2);
};

/** @returns the height that the bottom line of each cell takes from it, by row. */
export const bottomInsets = ({ x: lanes }: Strokes): number[][] => {
  const last = lanes.length - 1;
  return lanes
    .slice(1)
    .map((lane, y) =>
      Array.from(lane, (stroke) => leading(stroke?.width ?? 0, y + 1, last)),
    );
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
}

/**
 * @returns the corners of the table. A corner is round when its two edges look the same
 * and a curve can join them, and square where the letters or numbers touch it.
 */
export const corners = (
  { x, y }: Strokes,
  { indicators, radius }: CornersOptions,
): Corners => {
  if (x.length === 0) return SQUARE;
  const at = (top: boolean, left: boolean): number => {
    if (indicators && (top || left)) return 0;
    const flat = x.at(top ? 0 : -1)?.at(left ? 0 : -1);
    const upright = y.at(left ? 0 : -1)?.at(top ? 0 : -1);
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

/**
 * @returns the segments in the order to draw them: gridlines first, then lines from
 * thin to thick. One segment covers all neighbors with the same stroke, so its dashes
 * keep an even rhythm.
 */
export const segments = (
  strokes: Strokes,
  sizes: Sizes,
  { topLeft, topRight, bottomLeft, bottomRight }: Corners,
): Segment[] => {
  const positions = { x: offsets(sizes.x), y: offsets(sizes.y) };
  const all: Segment[] = [];
  const lane = (direction: direction.Direction, index: number): void => {
    const across = direction === "x" ? "y" : "x";
    const ends = positions[direction];
    const last = ends.length - 1;
    const lastIndex = positions[across].length - 1;
    // A line reaches over the lines that cross its ends, so thick corners close.
    const crossing = (at: number): number => {
      const crossed = strokes[across][at] ?? [];
      const widths = [crossed[index - 1], crossed[index]].map((s) =>
        s == null || s.grid ? 0 : s.width,
      );
      return Math.max(...widths);
    };
    const first = index === 0;
    const outer = first || index === lastIndex;
    let startRadius = 0;
    let endRadius = 0;
    if (first) {
      startRadius = topLeft;
      endRadius = direction === "x" ? topRight : bottomLeft;
    } else if (outer) {
      startRadius = direction === "x" ? bottomLeft : topRight;
      endRadius = bottomRight;
    }
    const line = strokes[direction][index] ?? [];
    let from = 0;
    for (let to = 1; to <= last; to++) {
      const stroke = line[from];
      if (to < last && deep.equal(stroke, line[to])) continue;
      if (stroke != null) {
        const lead = leading(stroke.width, index, lastIndex);
        const [open, shut] = [crossing(from), crossing(to)];
        all.push({
          stroke,
          direction,
          outer,
          center: positions[across][index] - lead + stroke.width / 2,
          start: ends[from] + (from === 0 ? startRadius : -leading(open, from, last)),
          end: ends[to] + (to === last ? -endRadius : shut - leading(shut, to, last)),
        });
      }
      from = to;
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
    const stroke = strokes.x.at(top ? 0 : -1)?.at(left ? 0 : -1);
    if (stroke == null || radius === 0) return [];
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

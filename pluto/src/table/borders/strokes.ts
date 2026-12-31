// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { color, table } from "@synnaxlabs/client";
import { color as xcolor, deep, type direction, xy } from "@synnaxlabs/x";

import { type Edge, edges, isDrawn, isInside, lineOf } from "@/table/borders/borders";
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

/** The strokes of a table, by the index and then the span of their edge. */
export type Strokes = Record<
  direction.Direction,
  Array<Array<Stroke | typeof INSIDE | undefined>>
>;

const collect = (
  rows: RowFormat[],
  strokeOf: (edge: Edge) => Stroke | typeof INSIDE | undefined,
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
  return collect(rows, (edge) => {
    if (isInside(merges, edge)) return INSIDE;
    const line = lineOf(edge);
    if (isDrawn(line)) return { ...line, grid: false };
    const { index, before, after } = edge;
    if (line != null || !gridlines || (indicators && index === 0)) return undefined;
    if (isCellFilled(before?.cell) || isCellFilled(after?.cell)) return undefined;
    return GRIDLINE;
  });
};

/** The first column (x) and row (y) after the frozen ones, when they are hidden. */
export type Covered = Partial<xy.XY>;

// Thicker than a gridline, because it is the only sign that rows are out of view.
const EDGE: Stroke = { ...GRIDLINE, width: 2, edge: true };

/** @returns the strokes with a line where cells go on out of view. */
export const showEdges = ({ x, y }: Strokes, covered: Covered): Strokes => {
  const mark = (lanes: Strokes["x"], at?: number): Strokes["x"] =>
    lanes.map((lane, i) =>
      i === at
        ? lane.map((s) => (s === undefined || s?.grid === true ? EDGE : s))
        : lane,
    );
  return { x: mark(x, covered.y), y: mark(y, covered.x) };
};

const OUTLINE: Stroke = { style: "solid", width: 2, grid: false };

const emptyLanes = (count: number, length: number): Strokes["x"] =>
  Array.from({ length: count }, () => new Array<undefined>(length).fill(undefined));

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
  const height = rows.length;
  const width = rows[0]?.cells.length ?? 0;
  if (width === 0) return { x: [], y: [] };
  const strokes: Strokes = {
    x: emptyLanes(height + 1, width),
    y: emptyLanes(width + 1, height),
  };
  if (selected.length === 0) return strokes;
  const keys = new Set(selected);
  const isSelected = (y: number, x: number): boolean => {
    const cell = rows[y]?.cells[x];
    return cell != null && keys.has(cell.key);
  };
  // Only a selected cell has an edge to draw, so the rest of a table costs little.
  rows.forEach(({ cells }, y) =>
    cells.forEach(({ key }, x) => {
      if (!keys.has(key)) return;
      if (y !== covered.y && !isSelected(y - 1, x)) strokes.x[y][x] = OUTLINE;
      if (!isSelected(y + 1, x)) strokes.x[y + 1][x] = OUTLINE;
      if (x !== covered.x && !isSelected(y, x - 1)) strokes.y[x][y] = OUTLINE;
      if (!isSelected(y, x + 1)) strokes.y[x + 1][y] = OUTLINE;
    }),
  );
  return strokes;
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

/**
 * @returns the height that the bottom line of each cell takes from it, by row. The last
 * frozen row always leaves room for the line of {@link showEdges}, so nothing in it
 * moves when the table scrolls.
 * @param frozen - How many rows stay in view.
 */
export const bottomInsets = ({ x: lanes }: Strokes, frozen = 0): number[][] => {
  const last = lanes.length - 1;
  return lanes.slice(1).map((lane, i) =>
    Array.from(lane, (stroke) => {
      const least = i + 1 === frozen ? EDGE.width : 0;
      return Math.max(leading(stroke?.width ?? 0, i + 1, last, frozen), least);
    }),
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
  covered?: Covered;
}

/**
 * @returns the corners of the table. A corner is round when its two edges look the same
 * and a curve can join them. It is square where the letters or numbers touch it, and
 * where cells go under it, which would show beside the curve.
 */
export const corners = (
  { x, y }: Strokes,
  { indicators, radius, covered = {} }: CornersOptions,
): Corners => {
  if (x.length === 0) return SQUARE;
  const at = (top: boolean, left: boolean): number => {
    if (indicators && (top || left)) return 0;
    if ((top && covered.y != null) || (left && covered.x != null)) return 0;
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
 * @param frozen - How many columns (x) and rows (y) stay in view.
 */
export const segments = (
  strokes: Strokes,
  sizes: Sizes,
  { topLeft, topRight, bottomLeft, bottomRight }: Corners,
  frozen: xy.XY = xy.ZERO,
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
        const lead = leading(stroke.width, index, lastIndex, frozen[across]);
        const before = (width: number, at: number): number =>
          leading(width, at, last, frozen[direction]);
        const [open, shut] = [crossing(from), crossing(to)];
        all.push({
          stroke,
          direction,
          outer,
          center: positions[across][index] - lead + stroke.width / 2,
          start: ends[from] + (from === 0 ? startRadius : -before(open, from)),
          end: ends[to] + (to === last ? -endRadius : shut - before(shut, to)),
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

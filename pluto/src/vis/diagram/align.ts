// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, direction, location, math, xy } from "@synnaxlabs/x";

import { snap } from "@/vis/diagram/snap";
import type { NodeLayout } from "@/vis/diagram/util";

/** Aligns nodes to a specific edge (left/right/top/bottom). */
export const alignNodesToLocation = (
  layouts: NodeLayout[],
  loc: location.Outer,
): NodeLayout[] => {
  if (layouts.length === 0) return layouts;

  const alignDir = location.direction(loc);
  const isMin = loc === "left" || loc === "top";

  const target = isMin
    ? Math.min(...layouts.map((l) => box.loc(l.box, loc)))
    : Math.max(...layouts.map((l) => box.loc(l.box, loc)));

  for (const layout of layouts) {
    const offset = target - box.loc(layout.box, loc);
    const newPos = xy.translate(
      box.topLeft(layout.box),
      alignDir === "x" ? { x: offset, y: 0 } : { x: 0, y: offset },
    );
    layout.box = box.construct(newPos, box.dims(layout.box));
  }
  return layouts;
};

/** Aligns nodes by their handles along a direction (x or y). */
export const alignNodesAlongDirection = (
  layouts: NodeLayout[],
  dir: direction.Direction = "x",
): NodeLayout[] => {
  if (layouts.length === 0) return layouts;

  const loc = location.construct(dir);
  const oppositeLoc = location.swap(loc);
  layouts.sort((a, b) => box.loc(a.box, loc) - box.loc(b.box, loc));

  const handlesInDir = layouts.map((layout) =>
    layout.handles.filter(
      (h) => h.orientation === loc || h.orientation === oppositeLoc,
    ),
  );

  for (const [i, layout] of layouts.entries()) {
    if (i === 0) continue;
    const prev = layouts[i - 1];

    const prevHandlesInDir = handlesInDir[i - 1];
    const currentHandlesInDir = handlesInDir[i];

    if (prevHandlesInDir.length === 0 || currentHandlesInDir.length === 0) {
      const prevCenter = box.center(prev.box);
      const currentCenter = box.center(layout.box);
      const dist = xy.set(xy.sub(prevCenter, currentCenter), dir, 0);
      const newPos = xy.translate(box.topLeft(layout.box), dist);
      layout.box = box.construct(newPos, box.dims(layout.box));
      continue;
    }

    const prevHandle =
      prevHandlesInDir.find((h) => h.orientation === oppositeLoc) ??
      prevHandlesInDir[prevHandlesInDir.length - 1];
    const currentHandle =
      currentHandlesInDir.find((h) => h.orientation === loc) ?? currentHandlesInDir[0];

    const dist = xy.set(
      xy.sub(prevHandle.absolutePosition, currentHandle.absolutePosition),
      dir,
      0,
    );
    const newPos = xy.translate(box.topLeft(layout.box), dist);
    layout.box = box.construct(newPos, box.dims(layout.box));
  }
  return layouts;
};

// The point of the layout that lands on the grid: its first handle, or its top left
// corner when it has no handles.
const gridPoint = (l: NodeLayout, dir: direction.Direction): number => {
  const first = l.handles.at(0);
  return first == null ? box.topLeft(l.box)[dir] : first.absolutePosition[dir];
};

const modulo = (value: number, divisor: number): number =>
  ((value % divisor) + divisor) % divisor;

// Lands the grid point of each layout on the grid, so that the gaps around the layouts
// differ by at most one grid step. A gap changes by the move of the layout after it
// less the move of the layout before it. Each change starts in [-grid, 0), and the
// lowest go up one grid step until the changes add up to zero.
const snapToGrid = (
  middle: NodeLayout[],
  dir: direction.Direction,
  grid: number,
): void => {
  const ups = [0, ...middle.map((l) => modulo(-gridPoint(l, dir), grid)), 0];
  const changes = ups.slice(1).map((up, i) => modulo(up - ups[i], grid) - grid);
  const raised = Math.round(-math.sum(changes) / grid);
  const lowest = [...changes.keys()]
    .sort((a, b) => changes[a] - changes[b])
    .slice(0, raised);
  for (const i of lowest) changes[i] += grid;
  let shift = 0;
  for (const [i, l] of middle.entries()) {
    shift += changes[i];
    const point = gridPoint(l, dir);
    l.box = box.translate(l.box, dir, snap.toGrid(point + shift, grid) - point);
  }
};

/**
 * Spaces the layouts evenly along the direction between the first and the last, which
 * stay still.
 * @param grid - when given, each layout that moves lands its first handle on the grid,
 * so that the gaps differ by at most one grid step.
 */
export const distributeNodes = (
  layouts: NodeLayout[],
  dir: direction.Direction,
  grid?: number,
): NodeLayout[] => {
  if (layouts.length <= 2) return layouts;

  const loc = location.construct(dir);
  const oppositeLoc = location.swap(loc);

  const sorted = [...layouts].sort((a, b) => box.loc(a.box, loc) - box.loc(b.box, loc));

  const first = sorted[0];
  const last = sorted[sorted.length - 1];
  const middleNodes = sorted.slice(1, -1);

  const totalSpace = box.loc(last.box, loc) - box.loc(first.box, oppositeLoc);

  const totalMiddleSize = math.sum(middleNodes.map((node) => box.dim(node.box, dir)));

  const numGaps = sorted.length - 1;
  const gapSize = (totalSpace - totalMiddleSize) / numGaps;

  // Distribute middle nodes evenly between first and last (even if gap is negative)
  let current = box.loc(first.box, oppositeLoc) + gapSize;
  for (const node of middleNodes) {
    const pos = xy.construct(
      dir === "x" ? current : box.loc(node.box, "left"),
      dir === "y" ? current : box.loc(node.box, "top"),
    );
    node.box = box.construct(pos, box.dims(node.box));
    current += box.dim(node.box, dir) + gapSize;
  }
  if (grid != null) snapToGrid(middleNodes, dir, grid);

  return layouts;
};

export const rotateNodesAroundCenter = (
  layouts: NodeLayout[],
  dir: direction.Angular,
): NodeLayout[] => {
  if (layouts.length === 0) return [];

  const bounds = box.bound(layouts.map((l) => l.box));
  const center = {
    x: (box.left(bounds) + box.right(bounds)) / 2,
    y: (box.top(bounds) + box.bottom(bounds)) / 2,
  };

  for (const layout of layouts) {
    const nodeCenter = box.center(layout.box);
    const newCenter = xy.rotate(nodeCenter, center, dir);
    const dims = box.dims(layout.box);
    const newPos = {
      x: newCenter.x - dims.width / 2,
      y: newCenter.y - dims.height / 2,
    };
    layout.box = box.construct(newPos, dims);
  }

  return layouts;
};

/**
 * Moves every layout by one offset, so that the anchor's top left corner goes back to
 * where it was. Does nothing when no layout has the anchor's key.
 * @param before - the top left corner of the anchor before the layouts moved.
 */
export const keepStill = (
  layouts: NodeLayout[],
  anchor: string,
  before: xy.XY,
): NodeLayout[] => {
  const a = layouts.find((l) => l.key === anchor);
  if (a == null) return layouts;
  const shift = xy.sub(before, box.topLeft(a.box));
  for (const l of layouts) l.box = box.translate(l.box, shift);
  return layouts;
};

// Position order along a direction. Layouts that start at the same place sort across.
const sortAlong = (layouts: NodeLayout[], dir: direction.Direction): NodeLayout[] => {
  const loc = location.construct(dir);
  const across = direction.swap(dir);
  return [...layouts].sort(
    (a, b) =>
      box.loc(a.box, loc) - box.loc(b.box, loc) ||
      box.center(a.box)[across] - box.center(b.box)[across],
  );
};

/**
 * @returns the gaps between neighboring layouts along the direction, in position
 * order. A gap below zero means that the two layouts overlap.
 */
export const gapsOf = (layouts: NodeLayout[], dir: direction.Direction): number[] => {
  const loc = location.construct(dir);
  const far = location.swap(loc);
  const sorted = sortAlong(layouts, dir);
  return sorted
    .slice(1)
    .map((l, i) => box.loc(l.box, loc) - box.loc(sorted[i].box, far));
};

/**
 * @returns the gap that the layouts share along the direction: the most common gap,
 * rounded to a pixel. Returns null when two gaps differ by more than one grid step, or
 * when there are fewer than two layouts.
 */
export const sharedGap = (
  layouts: NodeLayout[],
  dir: direction.Direction,
  grid: number = snap.GRID,
): number | null => {
  const gaps = gapsOf(layouts, dir).map(Math.round);
  if (gaps.length === 0) return null;
  // Rounding each gap to a pixel can add one pixel to the spread.
  if (Math.max(...gaps) - Math.min(...gaps) > grid + 1) return null;
  const counts = new Map<number, number>();
  for (const g of gaps) counts.set(g, (counts.get(g) ?? 0) + 1);
  return [...counts].reduce((a, b) => (b[1] > a[1] ? b : a))[0];
};

/**
 * Places the layouts one after another along the direction, in position order, with the
 * given gaps between them. The anchor stays still, or the first layout when no layout
 * has the anchor's key.
 * @param gaps - one gap for every pair of neighbors, or each gap in position order.
 */
export const stackNodes = (
  layouts: NodeLayout[],
  dir: direction.Direction,
  gaps: number | number[],
  anchor?: string,
): NodeLayout[] => {
  const loc = location.construct(dir);
  const sorted = sortAlong(layouts, dir);
  const gapAt = (i: number): number => (typeof gaps === "number" ? gaps : gaps[i]);
  const at = Math.max(
    sorted.findIndex((l) => l.key === anchor),
    0,
  );
  const starts = sorted.map((l) => box.loc(l.box, loc));
  for (let i = at + 1; i < sorted.length; i++)
    starts[i] = starts[i - 1] + box.dim(sorted[i - 1].box, dir) + gapAt(i - 1);
  for (let i = at - 1; i >= 0; i--)
    starts[i] = starts[i + 1] - gapAt(i) - box.dim(sorted[i].box, dir);
  for (const [i, l] of sorted.entries())
    l.box = box.construct(xy.set(box.topLeft(l.box), dir, starts[i]), box.dims(l.box));
  return layouts;
};

/**
 * @returns the gaps while a drag changes them by `change` from `base`. A gap that
 * differs from the base eases to it over the first three grid steps of the drag, so
 * that no layout jumps when the drag starts.
 */
export const spreadGaps = (
  gaps: number[],
  base: number,
  change: number,
  grid: number = snap.GRID,
): number[] => {
  const reach = Math.min(3 * grid, Math.max(1, ...gaps.map((g) => Math.abs(g - base))));
  const left = Math.max(0, 1 - Math.abs(change) / reach);
  return gaps.map((g) => base + change + (g - base) * left);
};

/** EPS is the offset under which two handles count as aligned. */
const EPS = 0.01;

/** One end of a line, for {@link straightenLines}. */
export interface LineEnd {
  /** The node that moves to move the end: its symbol, or the symbol's outer group. */
  mover: string;
  /** Whether the mover is a group, so that more than the symbol moves. */
  grouped?: boolean;
  /** The box of the symbol that the end connects to. */
  box: box.Box;
  /** The position of the handle that the end connects to. */
  position: xy.XY;
  /** The side of the symbol that the handle faces. */
  side: location.Outer;
}

/** A line between two ends, for {@link straightenLines}. */
export interface EndedLine {
  source: LineEnd;
  target: LineEnd;
}

export interface StraightenLinesParams {
  /** The lines to straighten. */
  lines: EndedLine[];
  /** The other lines of the diagram. One that runs straight stays straight. */
  others?: EndedLine[];
  /** The movers in the selection. */
  selected: ReadonlySet<string>;
  /** The movers that must not move, such as locked symbols. */
  fixed: ReadonlySet<string>;
  /** The number of lines at each mover. */
  degree: ReadonlyMap<string, number>;
}

/** NEAR is the widest offset that always reads as a mistake: two grid steps. */
const NEAR = 2 * snap.GRID;

interface Facing extends EndedLine {
  offset: number;
  // The size of the smaller symbol across the line. A wider offset reads as a bend. A
  // tall symbol would otherwise reach across the canvas.
  size: number;
}

// facingOf returns the lines whose ends face each other and that a move along across
// can straighten.
const facingOf = (lines: EndedLine[], across: direction.Direction): Facing[] =>
  lines.flatMap(({ source, target }) => {
    const axis = location.direction(source.side);
    if (axis === across || source.mover === target.mover) return [];
    if (target.side !== location.swap(source.side)) return [];
    const forward = source.side === "right" || source.side === "bottom" ? 1 : -1;
    const space = (target.position[axis] - source.position[axis]) * forward;
    // Symbols that sit on each other still face, until one passes the other.
    const depth = Math.min(box.dim(source.box, axis), box.dim(target.box, axis));
    if (space <= -depth) return [];
    return {
      source,
      target,
      offset: target.position[across] - source.position[across],
      size: Math.min(box.dim(source.box, across), box.dim(target.box, across)),
    };
  });

/**
 * Lines up the ends of lines whose handles face each other, the smallest offset first.
 * Movers that straight lines join move as one side, so no straight line bends. Of the
 * two sides of a line, the one with fewer movers outside the selection moves, then the
 * smaller one, then the end with fewer lines. A side with a fixed mover never moves.
 *
 * An offset of up to two grid steps always counts. A wider one counts only while it is
 * under the size of the smaller of the two symbols, and a side then moves only when it
 * is a single symbol or is all selected. When the mover at the other end is selected
 * too, the side must be both.
 * @returns how far each mover moves. A mover that stays is left out.
 */
export const straightenLines = ({
  lines,
  others = [],
  selected,
  fixed,
  degree,
}: StraightenLinesParams): Map<string, xy.XY> => {
  const moves = new Map<string, xy.XY>();
  for (const across of ["x", "y"] as const) {
    const joined = new Map<string, Set<string>>();
    const sideOf = (mover: string): Set<string> => {
      const side = joined.get(mover) ?? new Set([mover]);
      joined.set(mover, side);
      return side;
    };
    const join = (a: Set<string>, b: Set<string>): void => {
      for (const mover of b) joined.set(mover, a.add(mover));
    };
    const shiftOf = ({ mover }: LineEnd): number => moves.get(mover)?.[across] ?? 0;

    const wanted = facingOf(lines, across);
    for (const { source, target, offset } of [...wanted, ...facingOf(others, across)])
      if (Math.abs(offset) < EPS) join(sideOf(source.mover), sideOf(target.mover));
    wanted.sort((a, b) => Math.abs(a.offset) - Math.abs(b.offset));

    for (const { source, target, size, ...line } of wanted) {
      const offset = line.offset + shiftOf(target) - shiftOf(source);
      if (sideOf(source.mover) === sideOf(target.mover)) continue;
      const isFar = Math.abs(offset) > NEAR;
      if (isFar && Math.abs(offset) >= size) continue;
      const [best] = [
        { end: target, other: source, by: -offset },
        { end: source, other: target, by: offset },
      ]
        .map(({ end, other, by }) => {
          const side = [...sideOf(end.mover)];
          const outside = side.filter((m) => !selected.has(m)).length;
          const isAlone = side.length === 1 && !end.grouped;
          const isSelected = outside === 0;
          const mayMoveFar = selected.has(other.mover)
            ? isAlone && isSelected
            : isAlone || isSelected;
          return { by, side, outside, mayMoveFar, lines: degree.get(end.mover) ?? 0 };
        })
        .filter(
          ({ side, mayMoveFar }) =>
            !side.some((m) => fixed.has(m)) && (!isFar || mayMoveFar),
        )
        .sort(
          (a, b) =>
            a.outside - b.outside || a.side.length - b.side.length || a.lines - b.lines,
        );
      if (best == null) continue;
      if (Math.abs(offset) >= EPS)
        for (const mover of best.side)
          moves.set(mover, xy.translate(moves.get(mover) ?? xy.ZERO, across, best.by));
      join(sideOf(source.mover), sideOf(target.mover));
    }
  }
  return moves;
};

/**
 * Mirrors the layouts across the center line of their bounds: the vertical line for
 * "x", the horizontal line for "y". The bounds stay where they are.
 */
export const flipNodesAcrossCenter = (
  layouts: NodeLayout[],
  dir: direction.Direction,
): NodeLayout[] => {
  if (layouts.length === 0) return [];
  const center = box.center(box.bound(layouts.map((l) => l.box)));
  for (const layout of layouts) {
    const c = box.center(layout.box);
    const shift = xy.construct(dir, 2 * (center[dir] - c[dir]));
    layout.box = box.translate(layout.box, shift);
  }
  return layouts;
};

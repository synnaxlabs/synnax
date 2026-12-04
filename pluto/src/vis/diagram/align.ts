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

  layouts.forEach((layout) => {
    const offset = target - box.loc(layout.box, loc);
    const newPos = xy.translate(
      box.topLeft(layout.box),
      alignDir === "x" ? { x: offset, y: 0 } : { x: 0, y: offset },
    );
    layout.box = box.construct(newPos, box.dims(layout.box));
  });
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

  layouts.forEach((layout, i) => {
    if (i === 0) return;
    const prev = layouts[i - 1];

    const prevHandlesInDir = handlesInDir[i - 1];
    const currentHandlesInDir = handlesInDir[i];

    if (prevHandlesInDir.length === 0 || currentHandlesInDir.length === 0) {
      const prevCenter = box.center(prev.box);
      const currentCenter = box.center(layout.box);
      const dist = xy.set(xy.sub(prevCenter, currentCenter), dir, 0);
      const newPos = xy.translate(box.topLeft(layout.box), dist);
      layout.box = box.construct(newPos, box.dims(layout.box));
      return;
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
  });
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
  [...changes.keys()]
    .sort((a, b) => changes[a] - changes[b])
    .slice(0, raised)
    .forEach((i) => {
      changes[i] += grid;
    });
  let shift = 0;
  middle.forEach((l, i) => {
    shift += changes[i];
    const point = gridPoint(l, dir);
    const move = Math.round((point + shift) / grid) * grid - point;
    l.box = box.construct(
      xy.translate(box.topLeft(l.box), xy.set(xy.ZERO, dir, move)),
      box.dims(l.box),
    );
  });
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
  middleNodes.forEach((node) => {
    const pos = xy.construct(
      dir === "x" ? current : box.loc(node.box, "left"),
      dir === "y" ? current : box.loc(node.box, "top"),
    );
    node.box = box.construct(pos, box.dims(node.box));
    current += box.dim(node.box, dir) + gapSize;
  });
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

  layouts.forEach((layout) => {
    const nodeCenter = box.center(layout.box);
    const newCenter = xy.rotate(nodeCenter, center, dir);
    const dims = box.dims(layout.box);
    const newPos = {
      x: newCenter.x - dims.width / 2,
      y: newCenter.y - dims.height / 2,
    };
    layout.box = box.construct(newPos, dims);
  });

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
  layouts.forEach((l) => {
    l.box = box.construct(xy.translate(box.topLeft(l.box), shift), box.dims(l.box));
  });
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
  gaps.forEach((g) => counts.set(g, (counts.get(g) ?? 0) + 1));
  return [...counts].reduce((a, b) => (b[1] > a[1] ? b : a))[0];
};

/**
 * Places the layouts one after another along the direction, in position order, with
 * the given gaps between them. The anchor stays still, or the first layout when no
 * layout has the anchor's key.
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
  sorted.forEach((l, i) => {
    l.box = box.construct(xy.set(box.topLeft(l.box), dir, starts[i]), box.dims(l.box));
  });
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

/** One end of a line, for {@link straightenLines}. */
export interface LineEnd {
  /** The node that moves to move the end: its symbol, or the symbol's outer group. */
  mover: string;
  /** The box of the symbol that the end connects to. */
  box: box.Box;
  /** The position of the handle that the end connects to. */
  position: xy.XY;
  /** The side of the symbol that the handle faces. */
  side: location.Outer;
}

export interface StraightenLinesParams {
  lines: Array<{ source: LineEnd; target: LineEnd }>;
  /** The movers in the selection. */
  selected: ReadonlySet<string>;
  /** The movers that must not move, such as locked symbols. */
  fixed: ReadonlySet<string>;
  /** The number of lines at each mover. */
  degree: ReadonlyMap<string, number>;
}

const overlapsAcross = (a: box.Box, b: box.Box, dir: direction.Direction): boolean => {
  const lo = location.construct(dir);
  const hi = location.swap(lo);
  return box.loc(a, lo) < box.loc(b, hi) && box.loc(b, lo) < box.loc(a, hi);
};

/**
 * @returns how far each mover moves so that lines whose end handles face each other run
 * straight. A line counts only while its two symbols overlap across it, so a wider
 * step stays a bend. A selected mover moves to a partner outside the selection.
 * Otherwise, the mover with fewer lines moves. A fixed mover never moves. Each line
 * sees the moves before it, and an end of a line already straightened never moves.
 */
export const straightenLines = ({
  lines,
  selected,
  fixed,
  degree,
}: StraightenLinesParams): Map<string, xy.XY> => {
  const moves = new Map<string, xy.XY>();
  const held = new Set<string>();
  const moved = (end: LineEnd): LineEnd => {
    const shift = moves.get(end.mover);
    if (shift == null) return end;
    return {
      ...end,
      box: box.translate(end.box, shift),
      position: xy.translate(end.position, shift),
    };
  };
  for (const line of lines) {
    const source = moved(line.source);
    const target = moved(line.target);
    if (source.mover === target.mover || target.side !== location.swap(source.side))
      continue;
    const axis = location.direction(source.side);
    const across = direction.swap(axis);
    const forward = source.side === "right" || source.side === "bottom" ? 1 : -1;
    if ((target.position[axis] - source.position[axis]) * forward <= 0) continue;
    const offset = target.position[across] - source.position[across];
    if (Math.abs(offset) < 0.5 || !overlapsAcross(source.box, target.box, across))
      continue;
    const sourceSelected = selected.has(source.mover);
    let order: LineEnd[];
    if (sourceSelected !== selected.has(target.mover))
      order = sourceSelected ? [source] : [target];
    else
      order =
        (degree.get(source.mover) ?? 0) < (degree.get(target.mover) ?? 0)
          ? [source, target]
          : [target, source];
    const end = order.find((e) => !fixed.has(e.mover) && !held.has(e.mover));
    if (end == null) continue;
    const shift = end === source ? offset : -offset;
    moves.set(end.mover, xy.translate(moves.get(end.mover) ?? xy.ZERO, across, shift));
    held.add(source.mover).add(target.mover);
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
  layouts.forEach((layout) => {
    const c = box.center(layout.box);
    const shift = xy.construct(dir, 2 * (center[dir] - c[dir]));
    layout.box = box.translate(layout.box, shift);
  });
  return layouts;
};

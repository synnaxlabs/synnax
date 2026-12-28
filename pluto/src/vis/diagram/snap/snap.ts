// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { direction, location, xy } from "@synnaxlabs/x";
import * as z from "zod";

/** The grid pitch, in diagram pixels. */
export const GRID = 6;

/** The pitch of the major grid, every fourth grid line, in diagram pixels. */
export const MAJOR_GRID = GRID * 4;

/**
 * The point of a node that a drag snaps: the top left corner of its box, its handles,
 * or its handles with the handle at the other end of an edge first.
 */
export const modeZ = z.enum(["box", "handles", "partner"]);
export type Mode = z.infer<typeof modeZ>;

/** How a drag snaps: on or off, and the point it snaps. */
export const stateZ = z.object({
  disabled: z.boolean().default(false),
  mode: modeZ.default("partner"),
});
export interface State extends z.infer<typeof stateZ> {}

/** A handle of a node, relative to the top left corner of the node. */
export interface Handle {
  id: string;
  offset: xy.XY;
  side: location.Outer;
}

/** The handle at the far end of an edge from a node that moves to a node that stays. */
export interface Partner {
  /** The handle of the moving node that the edge leaves from. */
  handle: Handle;
  /** The key of the moving node. */
  node: string;
  /** The position of the partner handle, in diagram space. */
  position: xy.XY;
  side: location.Outer;
}

/** What a node snaps by, other than its handles. */
export interface Anchor {
  /** The ids of the handles that have an edge. */
  connected: Set<string>;
  /** The grab point, relative to the top left corner of the node. */
  grab: xy.XY;
}

/** A line from a moved handle to the partner handle it lines up with. */
export interface Guide {
  /** The direction the line runs in. */
  direction: direction.Direction;
  from: xy.XY;
  to: xy.XY;
}

export interface DragParams {
  mode: Mode;
  /** The top left corner of the grabbed node, before the snap. */
  position: xy.XY;
  /** The handles of the grabbed node. */
  handles: Handle[];
  anchor: Anchor;
  /** The top left corner of each moving node, before the snap. */
  positions: Map<string, xy.XY>;
  partners: Partner[];
}

export interface DragResult {
  /** The shift to add to the position of each moving node. */
  delta: xy.XY;
  guides: Guide[];
}

// A handle on the left or right side lines up on y, and one on the top or bottom on x.
const axisOf = (side: location.Outer): direction.Direction =>
  direction.swap(location.direction(side));

/** @returns the grid line nearest v, for a grid with lines every grid units. */
export const toGrid = (v: number, grid: number = GRID): number =>
  Math.round(v / grid) * grid;

// Keeps a point a rounding error off a grid line from counting as off the line.
const EPSILON = 1e-6;

const pick = (
  handles: Handle[],
  { connected, grab }: Anchor,
  axis: direction.Direction,
): Handle | undefined => {
  const onAxis = handles.filter((h) => axisOf(h.side) === axis);
  const withEdge = onAxis.filter((h) => connected.has(h.id));
  const pool = withEdge.length > 0 ? withEdge : onAxis;
  let best: Handle | undefined;
  let bestDistance = Infinity;
  for (const h of pool) {
    const d = xy.distance(h.offset, grab);
    if (d >= bestDistance) continue;
    best = h;
    bestDistance = d;
  }
  return best;
};

// The point of the node that lands on the grid, relative to its top left corner. On
// each axis, a handle with an edge comes first, then the handle nearest the grab point.
// With no handle on an axis, the box corner sets that axis.
const anchorOffset = (mode: Mode, handles: Handle[], anchor: Anchor): xy.XY => {
  if (mode === "box") return xy.ZERO;
  return {
    x: pick(handles, anchor, "x")?.offset.x ?? 0,
    y: pick(handles, anchor, "y")?.offset.y ?? 0,
  };
};

interface Match {
  distance: number;
  guide: Guide;
}

// The nearest partner within one grid step on each axis.
const matchPartners = (
  partners: Partner[],
  positions: Map<string, xy.XY>,
): Partial<Record<direction.Direction, Match>> => {
  const best: Partial<Record<direction.Direction, Match>> = {};
  for (const p of partners) {
    const origin = positions.get(p.node);
    if (origin == null) continue;
    const axis = axisOf(p.handle.side);
    if (axisOf(p.side) !== axis) continue;
    const from = xy.translate(origin, p.handle.offset);
    const distance = p.position[axis] - from[axis];
    if (Math.abs(distance) > GRID) continue;
    const prev = best[axis];
    if (prev != null && Math.abs(prev.distance) <= Math.abs(distance)) continue;
    const guide = { direction: direction.swap(axis), from, to: p.position };
    best[axis] = { distance, guide };
  }
  return best;
};

/**
 * @returns the shift that snaps the grabbed node of a drag, and the guides to show.
 * The same shift applies to every moving node, so the selection keeps its shape. In
 * partner mode, a handle within one grid step of the line through its partner snaps to
 * that line, and the grid applies only on an axis with no such partner.
 */
export const drag = ({
  mode,
  position,
  handles,
  anchor,
  positions,
  partners,
}: DragParams): DragResult => {
  const at = xy.translate(position, anchorOffset(mode, handles, anchor));
  const delta = { x: toGrid(at.x) - at.x, y: toGrid(at.y) - at.y };
  if (mode !== "partner") return { delta, guides: [] };
  const matches = matchPartners(partners, positions);
  const guides: Guide[] = [];
  for (const axis of ["x", "y"] as const) {
    const match = matches[axis];
    if (match == null) continue;
    delta[axis] = match.distance;
    guides.push(match.guide);
  }
  return {
    delta,
    guides: guides.map((g) => ({ ...g, from: xy.translate(g.from, delta) })),
  };
};

const ARROWS: Record<string, xy.XY> = {
  ArrowUp: { x: 0, y: -1 },
  ArrowDown: { x: 0, y: 1 },
  ArrowLeft: { x: -1, y: 0 },
  ArrowRight: { x: 1, y: 0 },
};

/** @returns the direction of an arrow key, or null for any other key. */
export const arrowOf = (key: string): xy.XY | null => ARROWS[key] ?? null;

export interface StepParams extends Pick<State, "disabled"> {
  /** The point that lands on the grid. */
  at: xy.XY;
  /** The sign of the move on each axis: -1, 0, or 1. */
  direction: xy.XY;
  /** Whether a person holds Shift. */
  shift: boolean;
}

/**
 * @returns the shift of one arrow key press. With snapping on, the point moves to the
 * next grid line, and 1 px with Shift. With snapping off, it moves 1 px, and one grid
 * step with Shift.
 */
export const step = ({ disabled, at, direction: dir, shift }: StepParams): xy.XY => {
  if (disabled || shift) return xy.scale(dir, disabled && shift ? GRID : 1);
  const next = (v: number, sign: number): number => {
    if (sign === 0) return 0;
    const cell = v / GRID;
    const line =
      sign > 0 ? Math.floor(cell + EPSILON) + 1 : Math.ceil(cell - EPSILON) - 1;
    return line * GRID - v;
  };
  return { x: next(at.x, dir.x), y: next(at.y, dir.y) };
};

export interface NudgeParams extends State, Omit<StepParams, "at"> {
  /** The top left corner of the node. */
  position: xy.XY;
  handles: Handle[];
  anchor: Anchor;
}

/** @returns the {@link step} of the snap point of a node. */
export const nudge = ({
  mode,
  position,
  handles,
  anchor,
  ...params
}: NudgeParams): xy.XY =>
  step({ ...params, at: xy.translate(position, anchorOffset(mode, handles, anchor)) });

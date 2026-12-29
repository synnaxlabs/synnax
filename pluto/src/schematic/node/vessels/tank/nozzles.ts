// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { border, type location, xy } from "@synnaxlabs/x";

import { Border } from "@/schematic/node/common/border";
import {
  type Corners,
  corners,
  isFlat,
  length,
  onWall,
  sag,
} from "@/schematic/node/vessels/tank/wall";

/** Nozzles holds the nozzles of a tank by handle key. */
type Nozzles = Record<string, schematic.Nozzle>;

/**
 * DEFAULTS are the points of a tank that places no nozzles, by handle key: the middle
 * of each side, and a quarter of the width in from each end of the top and bottom.
 */
const DEFAULTS: Readonly<Nozzles> = {
  "1": { edge: "top", at: 0.5, blind: false },
  "2": { edge: "top", at: 0.25, blind: false },
  "3": { edge: "top", at: 0.75, blind: false },
  "4": { edge: "bottom", at: 0.5, blind: false },
  "5": { edge: "bottom", at: 0.25, blind: false },
  "6": { edge: "bottom", at: 0.75, blind: false },
  "7": { edge: "left", at: 0.5, blind: false },
  "8": { edge: "right", at: 0.5, blind: false },
};

const isEmpty = (nozzles?: Nozzles): boolean =>
  nozzles == null || Object.keys(nozzles).length === 0;

/** placed returns the nozzles a tank draws: its own, else the default points. */
export const placed = (nozzles?: Nozzles): Readonly<Nozzles> =>
  isEmpty(nozzles) ? DEFAULTS : (nozzles as Nozzles);

export interface AddParams {
  /** tank is the key of the tank's node. */
  tank: string;
  config: schematic.TankNodeConfig;
  /** held holds the keys of the tank's handles that hold a pipe. */
  held: ReadonlySet<string>;
  /** key is the key of the new nozzle. */
  key: string;
  nozzle: schematic.Nozzle;
}

/**
 * add returns the actions that store a new nozzle on a tank. The first nozzle of a tank
 * also keeps each default point that holds a pipe, under its key, so no pipe comes
 * loose.
 */
export const add = ({
  tank,
  config,
  held,
  key,
  nozzle,
}: AddParams): schematic.Action[] => {
  const kept = isEmpty(config.nozzles)
    ? Object.fromEntries(Object.entries(DEFAULTS).filter(([k]) => held.has(k)))
    : config.nozzles;
  return schematic.setChanged({
    key: tank,
    base: config,
    next: { ...config, nozzles: { ...kept, [key]: nozzle } },
  });
};

type Outline = Pick<
  schematic.TankNodeConfig,
  "dimensions" | "shape" | "heads" | "borderRadius" | "jacketCoverage"
>;

/** outlineOf returns the corners of a tank's outer edge. */
export const outlineOf = ({
  dimensions,
  shape,
  heads,
  borderRadius,
  jacketCoverage,
}: Outline): Corners =>
  corners(dimensions, {
    jacketCoverage,
    shape,
    heads,
    borderRadius: border.constructRadius(borderRadius ?? Border.DEFAULT_RADIUS),
  });

const clamp = (v: number, lo: number, hi: number): number =>
  Math.min(Math.max(v, lo), hi);

/** EDGES are the sides of a tank that a nozzle can leave from. */
const EDGES: readonly location.Outer[] = ["top", "bottom", "left", "right"];

/** STEEP is the slope of the wall against its side past which no nozzle sits: 45°. */
const STEEP = 1;

/** STEP is the run between the points that a scan of the wall reads, in pixels. */
const STEP = 0.5;

const EPSILON = 1e-6;

/**
 * zone returns the run of side, in pixels from its top or left end, where the wall
 * turns at most 45° from the side, so a pipe that leaves the side square to it meets
 * the wall cleanly. The run holds the middle of the side.
 */
const zone = (
  dims: Outline["dimensions"],
  c: Corners,
  side: location.Outer,
): [number, number] => {
  const len = length(dims, side);
  // A wall at 45°, such as the cone of a narrow tank, joins the run of the top or the
  // bottom, not of a side.
  const most = isFlat(side) ? STEEP * STEP + EPSILON : STEEP * STEP - EPSILON;
  const steep = (t: number): boolean =>
    Math.abs(sag(dims, c, side, t + STEP / 2) - sag(dims, c, side, t - STEP / 2)) >
    most;
  let [lo, hi] = [len / 2, len / 2];
  while (lo - STEP >= 0 && !steep(lo - STEP)) lo -= STEP;
  while (hi + STEP <= len && !steep(hi + STEP)) hi += STEP;
  return [lo, hi];
};

/** FILLET is the length of the curve that joins a pipe wall to the tank wall. */
const FILLET = 5;

/**
 * clearance returns how far apart two nozzles of pipes with the given half widths sit
 * at the least, so their fillets do not meet.
 */
export const clearance = (a: number, b: number): number => a + b + 2 * FILLET;

/** Spot is a place on the wall that a person points at. */
export interface Spot {
  nozzle: schematic.Nozzle;
  /** point is where the nozzle meets the outer edge of the wall, in pixels from the
   * tank's top left. */
  point: xy.XY;
}

interface SpotParams {
  outline: Outline;
  /** cursor is the pointer, in pixels from the tank's top left. */
  cursor: xy.XY;
  /** origin is the tank's top left in schematic space, which the grid aligns to. */
  origin: xy.XY;
  /** grid is the pitch a nozzle snaps to, absent when snapping is off. */
  grid?: number;
  /** pull is how near the middle of a side the cursor snaps onto it. */
  pull: number;
  /** reach is how far from the wall the cursor finds it. */
  reach: number;
  /** half is half the width of the pipe that the nozzle takes. */
  half: number;
}

/**
 * spot returns where a nozzle forms when a pipe end drops at the cursor: on the side
 * the cursor is nearest, snapped to the middle of that side when the cursor is within
 * pull of it, else to the grid. The nozzle stays where the wall turns at most 45° from
 * its side, with its pipe on that run. It returns null when the cursor is further
 * than reach from the wall.
 */
export const spot = ({
  outline,
  cursor,
  origin,
  grid,
  pull,
  reach,
  half,
}: SpotParams): Spot | null => {
  const dims = outline.dimensions;
  // The wall sits inside the tank's box, so a cursor further than reach from the box
  // finds no wall. The pen asks every tank on each pointer move.
  const off = {
    x: Math.max(-cursor.x, 0, cursor.x - dims.width),
    y: Math.max(-cursor.y, 0, cursor.y - dims.height),
  };
  if (Math.hypot(off.x, off.y) > reach) return null;
  const c = outlineOf(outline);
  let best: { edge: location.Outer; along: number; lo: number; hi: number } | null =
    null;
  let nearest = reach;
  for (const edge of EDGES) {
    if (edge === "top" && outline.jacketCoverage != null) continue;
    const [lo, hi] = zone(dims, c, edge);
    const along = clamp(isFlat(edge) ? cursor.x : cursor.y, lo, hi);
    const d = xy.distance(onWall(dims, c, edge, along), cursor);
    if (d > nearest) continue;
    nearest = d;
    best = { edge, along, lo, hi };
  }
  if (best == null) return null;
  const { edge, lo, hi } = best;
  const flat = isFlat(edge);
  const len = length(dims, edge);
  const middle = len / 2;
  const [min, max] = [lo + half, hi - half];
  const fit = (t: number): number => (min > max ? middle : clamp(t, min, max));
  let along = fit(best.along);
  if (Math.abs(along - middle) <= pull) along = middle;
  else if (grid != null) {
    const from = flat ? origin.x : origin.y;
    along = fit(Math.round((from + along) / grid) * grid - from);
  }
  return {
    nozzle: { edge, at: along / len, blind: false },
    point: onWall(dims, c, edge, along),
  };
};

/** pointOf returns where nozzle meets the outer edge c of a tank's wall, in pixels
 * from the tank's top left. */
export const pointOf = (
  dims: Outline["dimensions"],
  c: Corners,
  { edge, at }: Pick<schematic.Nozzle, "edge" | "at">,
): xy.XY => onWall(dims, c, edge, at * length(dims, edge));

const handleOf = (node: string, param: string): string => `${node}\u0000${param}`;

const heldBy = (edges: schematic.Edge[]): Set<string> =>
  new Set(
    edges.flatMap((e) => [
      handleOf(e.source.node, e.source.param),
      handleOf(e.target.node, e.target.param),
    ]),
  );

/** NOZZLES is the field of a tank's config that holds its nozzles. */
const NOZZLES = "nozzles";

/** touches returns true when an action can leave a nozzle with no pipe. A node it sets
 * can be a tank pasted without its pipes. */
const touches = (a: schematic.Action): boolean => {
  switch (a.type) {
    case "remove_edge":
    case "remove_node":
    case "set_node":
      return true;
    case "set":
      return a.set.path.includes(NOZZLES);
    case "remove":
      return a.remove.path.includes(NOZZLES);
    default:
      return false;
  }
};

/**
 * release appends to actions the removal of each nozzle that they leave with no pipe:
 * one whose pipe they take away, or one that they make no longer blind. A tank that
 * they add, as a paste or a duplicate does, keeps only the nozzles that a pipe holds
 * or that are blind. The removal undoes in one step with the actions.
 */
export const release = (
  current: schematic.Schematic,
  actions: schematic.Action[],
): schematic.Action[] => {
  if (!actions.some(touches)) return actions;
  const { next } = schematic.reduceAll(current, actions);
  const before = heldBy(current.edges);
  const after = heldBy(next.edges);
  const was = new Map(current.nodes.map((n) => [n.key, n.config]));
  const out = [...actions];
  for (const node of next.nodes) {
    const { config } = node;
    if (config.variant !== "tank" || isEmpty(config.nozzles)) continue;
    const prior = was.get(node.key);
    const added = prior == null;
    const blindBefore = (key: string): boolean =>
      prior?.variant === "tank" && prior.nozzles[key]?.blind === true;
    const kept = Object.fromEntries(
      Object.entries(config.nozzles).filter(([key, nozzle]) => {
        const handle = handleOf(node.key, key);
        if (nozzle.blind || after.has(handle)) return true;
        return !added && !before.has(handle) && !blindBefore(key);
      }),
    );
    if (Object.keys(kept).length === Object.keys(config.nozzles).length) continue;
    out.push(
      ...schematic.setChanged({
        key: node.key,
        base: config,
        next: { ...config, nozzles: kept },
      }),
    );
  }
  return out;
};

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { type dimensions, record, xy } from "@synnaxlabs/x";

import type { Custom } from "@/schematic/node/common/custom";
import { Sketch } from "@/schematic/node/common/sketch";

/** OUTLINES are the names of the built-in outlines, in the order of a picker. */
export const OUTLINES = ["outline_box", "outline_can", "outline_cabinet"] as const;

/** Outline is the name of a built-in outline. */
export type Outline = (typeof OUTLINES)[number];

/** isOutline returns whether the name is the name of a built-in outline. */
export const isOutline = (name: string): name is Outline =>
  (OUTLINES as readonly string[]).includes(name);

/** OUTLINE_NAMES holds the name that the Console shows for each built-in outline. */
export const OUTLINE_NAMES: Record<Outline, string> = {
  outline_box: "Box",
  outline_can: "Can",
  outline_cabinet: "Cabinet",
};

/** KIND_OUTLINES is the built-in outline that each kind of wall takes by default. */
export const KIND_OUTLINES: Record<schematic.WallKind, Outline> = {
  sealed: "outline_can",
  shield: "outline_box",
  enclosure: "outline_cabinet",
  scope: "outline_box",
};

/** WALLS holds the width of the wall of each outline. */
const WALLS: Record<Outline, number> = {
  outline_box: 3.6,
  // Hollow, as a vacuum wall draws.
  outline_can: 1.5,
  outline_cabinet: 5,
};
/** RADII holds the largest radius of the corners of each outline. */
const RADII: Record<Outline, number> = {
  outline_box: 10,
  outline_can: 30,
  outline_cabinet: 5,
};
const SCOPE_WIDTH = 1.25;
/** PLATE is the height of the top plate that the can hangs from. */
const PLATE = 10;
/** LIP is how far the top plate reaches past each side of the can. */
const LIP = 12;
const HINGE_X = WALLS.outline_cabinet / 2 - 4.5;
/** MOUNT is how far the mounting plate of the cabinet sits inside its wall. */
const MOUNT = 10;

const { round: at } = Sketch;

/** FaceShape is a shape that an outline fills: each closed run of its edge, in pixels
 * of the container, and its fill. */
export interface FaceShape {
  runs: xy.XY[][];
  /** fill is the CSS color that the outline fills the shape with. */
  fill: string;
}

/** CORNER_STEP is the longest corner, in pixels of radius, that one segment of a run
 * stands for. With at least two segments on each corner, a chord strays at most 0.4 px
 * from the corner it follows. */
const CORNER_STEP = 2.5;

// corner adds the points of a quarter turn of radius r about c to out, from the angle
// from, clockwise on the screen.
const corner = (c: xy.XY, r: number, from: number, out: xy.XY[]): void => {
  const steps = Math.max(2, Math.ceil(r / CORNER_STEP));
  for (let i = 1; i <= steps; i++) {
    const a = from + (i / steps) * (Math.PI / 2);
    out.push({ x: c.x + r * Math.cos(a), y: c.y + r * Math.sin(a) });
  }
};

/** Rect is a rectangle from (x0, y0) to (x1, y1) with corners of radius r. */
interface Rect {
  x0: number;
  y0: number;
  x1: number;
  y1: number;
  r: number;
}

// inset is the rectangle by pixels inside each edge of a container.
const inset = (
  { width, height }: dimensions.Dimensions,
  by: number,
  r: number,
): Rect => {
  const [x, y] = [Math.min(by, width / 2), Math.min(by, height / 2)];
  return { x0: x, y0: y, x1: width - x, y1: height - y, r };
};

const pathOf = ({ x0, y0, x1, y1, r }: Rect): string => Sketch.box(x0, x1, y0, y1, r);

const plateOf = ({ x0, y0, x1, y1, r }: Rect): Sketch.Shape =>
  Sketch.plate(x0, y0, x1 - x0, y1 - y0, r);

// runOf is the run of points around a rectangle as pathOf draws it, from the start of
// its top edge, clockwise on the screen.
const runOf = ({ x0, y0, x1, y1, r }: Rect): xy.XY[] => {
  const k = Math.max(0, Math.min(r, (x1 - x0) / 2, (y1 - y0) / 2));
  const points: xy.XY[] = [
    { x: x0 + k, y: y0 },
    { x: x1 - k, y: y0 },
  ];
  corner({ x: x1 - k, y: y0 + k }, k, -Math.PI / 2, points);
  points.push({ x: x1, y: y1 - k });
  corner({ x: x1 - k, y: y1 - k }, k, 0, points);
  points.push({ x: x0 + k, y: y1 });
  corner({ x: x0 + k, y: y1 - k }, k, Math.PI / 2, points);
  points.push({ x: x0, y: y0 + k });
  corner({ x: x0 + k, y: y0 + k }, k, Math.PI, points);
  return points;
};

/** roundedRun is the run of points around a box with corners of radius r. */
export const roundedRun = (dims: dimensions.Dimensions, r: number): xy.XY[] =>
  runOf(inset(dims, 0, r));

// paintOf paints shapes in look, or only their edges and lit lines when the canvas
// fills them.
const paintOf = (look: Sketch.Steel, backed: boolean, ...shapes: Sketch.Shape[]) =>
  Sketch.paint(backed ? { ...look, fill: "none" } : look, ...shapes);

// steelWall draws d as a steel wall, gray l4 on a gray l6 edge.
const steelWall = (d: string, width: number): string =>
  Sketch.stroke(d, Sketch.STEEL.edge, width) +
  Sketch.stroke(d, Sketch.STEEL.fill, width - 2);

// wallOf is the middle of the wall of the box or the cabinet, width wide.
const wallOf = (
  outline: Outline,
  dims: dimensions.Dimensions,
  width: number = WALLS[outline],
): Rect => inset(dims, width / 2, RADII[outline]);

const box = (dims: dimensions.Dimensions): string =>
  steelWall(pathOf(wallOf("outline_box", dims)), WALLS.outline_box);

// canOf lays out the wall of the can under its plate: its sides, its bottom, and the
// radius of its bottom corners.
const canOf = ({ width, height }: dimensions.Dimensions) => {
  const [x0, x1, y1] = [LIP, width - LIP, height - WALLS.outline_can / 2];
  const r = Math.max(0, Math.min(RADII.outline_can, (x1 - x0) / 2, y1 - PLATE));
  return { x0, x1, y1, r };
};

const canPlateOf = ({ width }: dimensions.Dimensions): Rect => ({
  x0: 0.5,
  y0: 0.5,
  x1: width - 0.5,
  y1: 0.5 + PLATE,
  r: 2,
});

const canPath = (dims: dimensions.Dimensions): string => {
  const { x0, x1, y1, r } = canOf(dims);
  return (
    `M${at(x0)} ${PLATE}V${at(y1 - r)}Q${at(x0)} ${at(y1)} ${at(x0 + r)} ${at(y1)}` +
    `H${at(x1 - r)}Q${at(x1)} ${at(y1)} ${at(x1)} ${at(y1 - r)}V${PLATE}`
  );
};

/**
 * can is a sealed can hung from a steel top plate that reaches past its sides. Its
 * wall is hollow, Rest at half strength on the ground, as a vacuum wall is.
 */
const can = (dims: dimensions.Dimensions, backed: boolean): string =>
  Sketch.stroke(canPath(dims), Sketch.REST, WALLS.outline_can, {
    extra: ' stroke-opacity="0.5"',
  }) + paintOf(Sketch.STEEL, backed, plateOf(canPlateOf(dims)));

// cabinetOf lays out the cabinet: its wall, its mounting plate, and each door hinge.
const cabinetOf = (dims: dimensions.Dimensions) => {
  const half = WALLS.outline_cabinet / 2;
  const hinges = [half + 34, dims.height - half - 40]
    .filter((y) => y > half + RADII.outline_cabinet && y + 12 < dims.height - half)
    .map((y): Rect => ({ x0: HINGE_X, y0: y, x1: HINGE_X + 3, y1: y + 12, r: 1 }));
  return {
    wall: wallOf("outline_cabinet", dims),
    mount: inset(dims, half + MOUNT, 2),
    hinges,
  };
};

/**
 * cabinet is an electrical cabinet: a sheet steel wall around a mounting plate, filled
 * with the ground, and the hinges of its door on the left.
 */
const cabinet = (dims: dimensions.Dimensions, backed: boolean): string => {
  const { wall, mount, hinges } = cabinetOf(dims);
  const d = pathOf(wall);
  return (
    (backed ? "" : Sketch.fill(d, Sketch.GROUND)) +
    paintOf(Sketch.BACK, backed, { d: pathOf(mount) }) +
    (hinges.length > 0 ? paintOf(Sketch.STEEL, backed, ...hinges.map(plateOf)) : "") +
    steelWall(d, WALLS.outline_cabinet) +
    Sketch.stroke(
      `M${at(wall.x0 + 4)} ${at(wall.y0 + 1.5)}H${at(wall.x1 - 4)}`,
      Sketch.STEEL.lit,
      1,
    )
  );
};

/**
 * scope draws the limit of a skid, a package, or a room along the outline: a dashed
 * line in Rest at 70%, with no wall.
 */
const scope = (outline: Outline, dims: dimensions.Dimensions): string => {
  const limit =
    outline === "outline_can"
      ? `${canPath(dims)}M${LIP} ${PLATE}H${at(dims.width - LIP)}`
      : pathOf(wallOf(outline, dims, SCOPE_WIDTH));
  return Sketch.stroke(limit, Sketch.REST, SCOPE_WIDTH, {
    cap: "butt",
    extra: ' stroke-opacity="0.7" stroke-dasharray="7 5"',
  });
};

const DRAW: Record<Outline, (dims: dimensions.Dimensions, backed: boolean) => string> =
  {
    outline_box: box,
    outline_can: can,
    outline_cabinet: cabinet,
  };

// drawOutline returns the shapes of a built-in outline that fills a container of the
// given size, in its pixels. A scope draws its limit, dashed, where the outline's wall
// would be. Every other kind draws the wall in the theme's steel grays.
const drawOutline = (
  outline: Outline,
  dims: dimensions.Dimensions,
  kind: schematic.WallKind,
  backed: boolean,
): string => (kind === "scope" ? scope(outline, dims) : DRAW[outline](dims, backed));

/** PREVIEW is the size that a built-in outline draws at in a list of symbols. */
const PREVIEW: dimensions.Dimensions = { width: 120, height: 90 };

/**
 * createOutlineSpec returns the spec of a built-in outline drawn at the given size for
 * a kind of wall. It has no states and no looks, so the theme's grays draw it. A backed
 * outline leaves its fills to the canvas, which draws its face.
 */
export const createOutlineSpec = (
  outline: Outline,
  dims: dimensions.Dimensions = PREVIEW,
  kind: schematic.WallKind = "sealed",
  backed: boolean = false,
): schematic.symbol.Spec =>
  Sketch.createBuiltin(
    Sketch.layout({
      shapes: drawOutline(outline, dims, kind, backed),
      padding:
        kind !== "scope" &&
        outline === "outline_cabinet" &&
        cabinetOf(dims).hinges.length > 0
          ? { left: HINGE_X - 0.5, top: 0, bottom: 0, right: 0 }
          : undefined,
      x0: 0,
      x1: dims.width,
      y0: 0,
      y1: dims.height,
    }),
    { looks: [] },
  );

/**
 * Ring is the closed line along the middle of a container's wall. A line crosses the
 * wall where its path crosses the ring.
 */
export interface Ring {
  /** points run around the ring, and the last joins the first. */
  points: xy.XY[];
  /** halves holds half the width of the wall along each segment, from each point to
   * the next. */
  halves: number[];
}

/**
 * Trace is the drawn edge of a custom outline: a ring along each shape it draws, in the
 * units of its drawing, and the size of the drawing, which stretches to its container.
 */
export interface Trace {
  size: dimensions.Dimensions;
  rings: Ring[];
}

/** CURVE_STEPS is how many segments a ring takes along a corner of the can. */
const CURVE_STEPS = 8;

// ring returns a ring through points with a wall of the same half width throughout,
// without the points that repeat the one before them.
const ring = (points: xy.XY[], half: number): Ring => {
  const kept = points.filter((p, i) => i === 0 || !xy.equals(p, points[i - 1], 1e-6));
  if (kept.length > 1 && xy.equals(kept[0], kept[kept.length - 1], 1e-6)) kept.pop();
  return { points: kept, halves: kept.map(() => half) };
};

// quad adds the points of the quadratic curve from a through control c to b to out.
const quad = (a: xy.XY, c: xy.XY, b: xy.XY, out: xy.XY[]): void => {
  for (let i = 1; i <= CURVE_STEPS; i++) {
    const t = i / CURVE_STEPS;
    const [u, v, w] = [(1 - t) * (1 - t), 2 * (1 - t) * t, t * t];
    out.push({ x: u * a.x + v * c.x + w * b.x, y: u * a.y + v * c.y + w * b.y });
  }
};

// canRing is the ring of the can: down its sides and round its bottom as canPath
// draws them, then back across its top at top, where the wall is top half wide.
const canRing = (
  dims: dimensions.Dimensions,
  side: number,
  top: number,
  topHalf: number,
): Ring => {
  const { x0, x1, y1, r } = canOf(dims);
  const points: xy.XY[] = [
    { x: x0, y: top },
    { x: x0, y: y1 - r },
  ];
  quad({ x: x0, y: y1 - r }, { x: x0, y: y1 }, { x: x0 + r, y: y1 }, points);
  points.push({ x: x1 - r, y: y1 });
  quad({ x: x1 - r, y: y1 }, { x: x1, y: y1 }, { x: x1, y: y1 - r }, points);
  points.push({ x: x1, y: top });
  const out = ring(points, side);
  // The last segment closes the ring across the top.
  out.halves[out.halves.length - 1] = topHalf;
  return out;
};

// ringOf returns the ring of a built-in outline that fills a container of the given
// size, for a kind of wall.
const ringOf = (
  outline: Outline,
  dims: dimensions.Dimensions,
  kind: schematic.WallKind,
): Ring => {
  const width = kind === "scope" ? SCOPE_WIDTH : WALLS[outline];
  if (outline !== "outline_can")
    return ring(runOf(wallOf(outline, dims, width)), width / 2);
  if (kind === "scope") return canRing(dims, width / 2, PLATE, width / 2);
  const { y0, y1 } = canPlateOf(dims);
  return canRing(dims, width / 2, (y0 + y1) / 2, (y1 - y0) / 2);
};

/**
 * boundaryOf returns the rings of a container's wall, with the container's top left at
 * origin. A built-in outline gives the middle of the wall it draws, and a missing
 * outline the box it draws instead. A custom outline gives the drawn edge of its shapes
 * from its trace, stretched to the container, and no ring before it is traced.
 */
export const boundaryOf = (
  { kind, outline, dimensions: dims }: schematic.Wall,
  origin: xy.XY = xy.ZERO,
  trace?: Trace,
): Ring[] => {
  if (outline.type === "custom") {
    if (trace == null) return [];
    const sx = dims.width / trace.size.width;
    const sy = dims.height / trace.size.height;
    return trace.rings.map(({ points, halves }) => ({
      halves,
      points: points.map((p) => ({ x: origin.x + p.x * sx, y: origin.y + p.y * sy })),
    }));
  }
  const name =
    outline.type === "builtin" && isOutline(outline.name) ? outline.name : null;
  const local = ringOf(name ?? "outline_box", dims, kind);
  return [{ ...local, points: local.points.map((p) => xy.translate(p, origin)) }];
};

/** DEFINITIONS holds each built-in outline by its name. */
export const DEFINITIONS = record.map(
  OUTLINE_NAMES,
  (name, outline): Custom.Definition => ({ name, spec: createOutlineSpec(outline) }),
);

/**
 * faceOf returns the shapes that a built-in outline fills for a container of the given
 * size and kind of wall, which a backed outline leaves to the canvas.
 */
export const faceOf = (
  outline: Outline,
  dims: dimensions.Dimensions,
  kind: schematic.WallKind,
): FaceShape[] => {
  if (kind === "scope" || outline === "outline_box") return [];
  if (outline === "outline_can")
    return [{ fill: Sketch.STEEL.fill, runs: [runOf(canPlateOf(dims))] }];
  const { wall, mount, hinges } = cabinetOf(dims);
  const face: FaceShape[] = [
    { fill: Sketch.GROUND, runs: [runOf(wall)] },
    { fill: Sketch.BACK.fill, runs: [runOf(mount)] },
  ];
  if (hinges.length > 0)
    face.push({ fill: Sketch.STEEL.fill, runs: hinges.map(runOf) });
  return face;
};

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { color, schematic } from "@synnaxlabs/client";
import { box, direction, type location, map, xy } from "@synnaxlabs/x";

import { connector } from "@/schematic/edge/common/connector";
import { disjoint } from "@/schematic/edge/common/disjoint";
import { Crossings } from "@/schematic/edge/common/lines/crossings";
import { fittings } from "@/schematic/edge/common/lines/fittings";
import { joints } from "@/schematic/edge/common/lines/joints";
import { Labels } from "@/schematic/edge/common/lines/labels";
import { walls } from "@/schematic/edge/common/lines/walls";
import { Path } from "@/schematic/edge/common/path";
import { Pen } from "@/schematic/edge/common/pen";
import { Route } from "@/schematic/edge/common/route";
import { type Draw, tubular } from "@/schematic/edge/spec";
import type { Keepout } from "@/schematic/keepout";
import type { Node } from "@/schematic/node";
import { Tube } from "@/schematic/tube";
import type { diagram } from "@/vis/diagram/aether";

/**
 * tubeWidth maps a line's stroke width to the outer width of its tube. Stroke widths 1
 * to 4 draw tubes 6, 10, 14, and 20 wide, so the widest of them reads as a main. Each
 * stroke width past 4 adds 4 to the width, from 22.
 */
export const tubeWidth = (strokeWidth: number): number =>
  Tube.WIDTHS[strokeWidth - 1] ?? 2 + 4 * strokeWidth;

/** JACKET_GAP is the clear space between a tube's wall and its jacket. */
const JACKET_GAP = 3;

/** jacketWidth maps a jacketed line's stroke width to the outer width of its jacket. */
export const jacketWidth = (strokeWidth: number): number =>
  tubeWidth(strokeWidth) + 2 * (JACKET_GAP + Tube.WALL);

/** widthOf returns the full width a line draws at a stroke width, extra lines
 * included. */
export const widthOf = (draw: Draw, strokeWidth: number): number => {
  if (!tubular(draw)) return draw.heavy === true ? strokeWidth * 1.5 : strokeWidth;
  return draw === "jacketed" ? jacketWidth(strokeWidth) : tubeWidth(strokeWidth);
};

/** cornerRadius is the radius of a line's corners, measured on its center, so a wider
 * line bends wider. */
export const cornerRadius = (width: number): number => Math.max(6, width);

/** Body is a symbol as lines see it. */
export interface Body {
  key: string;
  /** box is the symbol's body. */
  box: box.Box;
  /** routing is how lines treat the body. A free body is a point that a line meets from
   * any side, such as the end of a line a person still draws. */
  routing: Node.Routing | "free";
  /** keepouts are the parts drawn outside the body, such as the name. */
  keepouts: Keepout.Part[];
  /** fitting is the look of a tee that lines meet at the center of: its ends look, or
   * its olet or block body. */
  fitting?: Exclude<fittings.Look, "mate">;
  /** arms are the sides to keep visible while a tee is being connected. */
  arms?: location.Outer[];
  /** wall is the wall of a container, which marks where a line passes through it. */
  wall?: walls.Wall;
  /** inline is true for a symbol that a tube runs on through, such as a meter or a
   * check valve. */
  inline?: boolean;
}

/** solid returns whether lines keep clear of a body with the routing. */
export const solid = (routing: Body["routing"]): boolean =>
  routing === "around" || routing === "under";

/** End is one end of a pipe: the symbol it connects to and the handle it uses. */
export interface End {
  node: string;
  handle: diagram.EdgeEndpoint;
  /** fitting is what the pipe draws where it meets the part at the end. */
  fitting?: fittings.Look;
  /** start is where on the pipe the fitting starts, just outside the part's outline
   * when absent. */
  start?: xy.XY;
  /** face is where the part's own drawing of the joint ends along the pipe, as at the
   * face of a tank's nozzle. The pipe draws from TUCK under it, so it shows only past
   * the face. Absent, the pipe draws from its handle. */
  face?: xy.XY;
  overlap?: number;
}

/** Pipe is one edge and the settings that shape how it draws. */
export interface Pipe {
  key: string;
  source: End;
  target: End;
  draw: Draw;
  /** bends are the corners of a path a person drew. The leg from a handle to its
   * nearest corner is straight when the corner lies straight out of the handle, else
   * routed. */
  bends: xy.XY[];
  /** unfinished is true for a pipe a person is still drawing. Its corners stay where
   * the pen put them. */
  unfinished?: boolean;
  /** replaced is true for a pipe a person draws again. It draws nothing, but keeps the
   * sides it takes at its tees, so the pull turns no other end. */
  replaced?: boolean;
  /** segments is a path dragged before bends existed. It draws only when bends is
   * empty. Both empty means the router draws the line. */
  segments: schematic.Segment[];
  strokeWidth: number;
  color?: color.Ref;
  /** wire is true for a line that carries a signal on a conductor, such as an electric
   * signal. It passes a wall at a feedthrough or a gland, where a line that carries
   * fluid passes at a port. */
  wire?: boolean;
  /** width is the full width the line draws, extra lines included. */
  width: number;
  /** rank sets which pipe passes over where two pipes cross: the higher rank. Pipes of
   * equal rank cross by the default rule. Defaults to 0. */
  rank?: number;
  /** label is the text written along the pipe, and where a person placed each copy of
   * it. Absent or blank text writes none. */
  label?: { text: string; size: number; positions: schematic.EdgeLabelPosition[] };
}

/** Line is a pipe laid out for drawing. */
export interface Line {
  key: string;
  /** An open arm draws with its tee but is not an edge. */
  openArm?: boolean;
  /** points is the path of the line from handle to handle. A tee, a grip, or a label
   * that goes on the line goes on these points. */
  points: xy.XY[];
  /** bridges are the points where this line passes over another. */
  bridges: Crossings.Bridge[];
  /** gaps are the points where another line passes over this one. */
  gaps: Crossings.Gap[];
  draw: Draw;
  strokeWidth: number;
  /** width is the full width the line draws. */
  width: number;
  /** rank sets which line passes over where two lines cross. */
  rank?: number;
  color?: color.Ref;
  /** labels are the copies of the line's label that it draws. */
  labels: Labels.Label[];
  /** labelGroup is the key of the lines that share the line's label, if it has one. */
  labelGroup?: string;
  /** pipeGroup is the key of the lines that join into one pipe with this one. Absent
   * for an open arm. */
  pipeGroup?: string;
  /** joint is what the line draws where it meets other tubular lines. Absent for a line
   * that meets none. */
  joint?: joints.Joint;
  /** fittings are the looks the line draws at its first and last points, where it
   * meets a symbol or a tee. */
  fittings?: [fittings.Fitting | undefined, fittings.Fitting | undefined];
  /** drawn is the path to paint when it differs from points. It can extend under a
   * part, ease an offset between ports, or split at a tee in the preview. */
  drawn?: xy.XY[];
  /** wallCrossings are the points where the line passes through the wall of a
   * container that marks it, in order along the line. Absent where it passes none. */
  wallCrossings?: walls.Crossing[];
}

export interface LayoutParams {
  /** join marks the cut where the draft meets an existing pipe. */
  join?: { key: string; part: number; after: number; at: xy.XY };
  bodies: ReadonlyMap<string, Body>;
  pipes: Pipe[];
  /** cache keeps routes between passes, so a pass re-routes only what moved. */
  cache: Route.Cache;
  /** budget caps the search steps the router spends on lines that only might get
   * better. See Route.Params. */
  budget?: number;
}

/** Layout is the lines laid out around a schematic's symbols. */
export interface Layout {
  lines: Line[];
  bodies: ReadonlyMap<string, Body>;
  /** meets is where the lines at a junction or line part meet, from its center. */
  meets: ReadonlyMap<string, xy.XY>;
  /** unrouted holds the pipes between two symbols that no path joins. */
  unrouted: ReadonlySet<string>;
}

/** faces reports whether the run from a toward b leaves a handle straight out. */
const faces = (a: xy.XY, b: xy.XY, handle: diagram.EdgeEndpoint): boolean =>
  xy.dot(xy.sub(b, a), Route.OUTWARD[handle.orientation]) > 0.5;

/** tuck runs an end of a line under its symbol, the way the router ends a line. */
const tuck = (end: xy.XY, next: xy.XY): xy.XY => {
  const d = xy.distance(end, next);
  if (d === 0) return end;
  return xy.translate(end, xy.scale(xy.sub(end, next), Route.TUCK / d));
};

/**
 * stitch draws a dragged path between its handles. It returns null when the path enters
 * a handle from behind, which happens when a symbol turns or moves past it.
 */
const stitch = (pipe: Pipe, source: Body, target: Body): xy.XY[] | null => {
  const points = Route.simplify(
    connector.segmentsToPoints(
      pipe.source.handle.position,
      connector.stitchEdge({
        source: pipe.source.handle,
        target: pipe.target.handle,
        middleSegments: pipe.segments,
      }),
    ),
  );
  const n = points.length;
  if (n < 2) return null;
  if (source.routing !== "center" && !faces(points[0], points[1], pipe.source.handle))
    return null;
  if (
    target.routing !== "center" &&
    !faces(points[n - 1], points[n - 2], pipe.target.handle)
  )
    return null;
  points[0] = tuck(points[0], points[1]);
  points[n - 1] = tuck(points[n - 1], points[n - 2]);
  return points;
};

/** SAME is the distance under which a drawn corner sits on its handle. */
const SAME = 0.01;

/** endOf is where a pipe's line meets the body at one end. */
const endOf = (end: End, body: Body): xy.XY =>
  body.routing === "center" ? box.center(body.box) : end.handle.position;

/**
 * under runs the end of a tube at a body that routes "under" on to the body's center,
 * along the run out of its handle. Every other end stays, so a line with no tube, such
 * as a connection to an instrument tap, stops at its handle.
 */
const under = (at: xy.XY, end: End, body: Body, draw: Draw): xy.XY => {
  if (!tubular(draw) || body.routing !== "under") return at;
  const center = box.center(body.box);
  return Route.OUTWARD[end.handle.orientation].x !== 0
    ? { x: center.x, y: at.y }
    : { x: at.x, y: center.y };
};

/**
 * faced starts the drawn end of a line TUCK under the part's drawing of the joint, from
 * the face the end gives. The end moves only along its straight run and keeps clear of
 * the curve of the corner past it, so no corner changes. A line with no corner leaves
 * half of its run to its other end.
 */
const faced = (
  path: xy.XY[],
  first: boolean,
  { face, overlap = Route.TUCK }: End,
  radius: number,
): xy.XY => {
  const n = path.length;
  const at = first ? path[0] : path[n - 1];
  if (face == null || n < 2) return at;
  const next = first ? path[1] : path[n - 2];
  const run = xy.distance(at, next);
  if (run === 0) return at;
  let room = run / 2;
  if (n > 2) {
    const after = first ? path[2] : path[n - 3];
    // A corner rounds by at most half of each run beside it.
    room = run - 2 * Math.min(radius, run / 2, xy.distance(next, after) / 2);
  }
  const by = Math.min(xy.distance(at, face) - overlap, room);
  if (by <= 0) return at;
  return xy.translate(at, xy.scale(xy.sub(next, at), by / run));
};

/**
 * settle slides the end corners of a drawn pipe onto the lines out of its handles, so a
 * symbol or tee that moves alone drags the parts beside it at their angles. A pipe
 * leaves a tee from its center, out of the port it joins. A handle that moves past a
 * corner leaves it out, and the next corner follows instead. It returns no corners when
 * the drawn path no longer fits between the handles, so the router draws the pipe. The
 * stored corners stay, so the pipe draws as drawn again when the symbol moves back.
 */
const settle = (pipe: Pipe, source: Body, target: Body): xy.XY[] => {
  const { stub } = Route.DEFAULT_OPTIONS;
  let { bends } = pipe;
  const ends = [
    [pipe.source, source, endOf(pipe.target, target)],
    [pipe.target, target, endOf(pipe.source, source)],
  ] as const;
  // Each pass settles one end, then reverses the corners so the next pass starts at the
  // other end. Follow never fails for one corner, so a corner always stays.
  for (const [end, body, rest] of ends) {
    const from = endOf(end, body);
    const out = Route.OUTWARD[end.handle.orientation];
    let followed: xy.XY[] | null = null;
    for (let i = 0; followed == null && i < bends.length; i++)
      followed = Pen.follow(from, out, bends.slice(i), rest, stub);
    bends = [...(followed ?? bends)].reverse();
  }
  // The second pass can pull the one corner left behind the first handle.
  const leaves = (end: End, body: Body, corner: xy.XY): boolean => {
    const out = Route.OUTWARD[end.handle.orientation];
    return xy.dot(xy.sub(corner, endOf(end, body)), out) > SAME;
  };
  const fits =
    leaves(pipe.source, source, bends[0]) &&
    leaves(pipe.target, target, bends[bends.length - 1]);
  return fits ? bends : [];
};

/** Resolved is a pipe and the bodies at its ends. */
interface Resolved {
  pipe: Pipe;
  source: Body;
  target: Body;
}

/** sidesOf returns the sides of `from` that p lies on, farthest first. */
const sidesOf = (from: xy.XY, p: xy.XY): location.Outer[] => {
  const d = xy.sub(p, from);
  const across: location.Outer | null =
    Math.abs(d.x) > SAME ? (d.x < 0 ? "left" : "right") : null;
  const along: location.Outer | null =
    Math.abs(d.y) > SAME ? (d.y < 0 ? "top" : "bottom") : null;
  const sides = Math.abs(d.x) >= Math.abs(d.y) ? [across, along] : [along, across];
  return sides.filter((side) => side != null);
};

/**
 * face turns each end of a drawn pipe that would hook back over its tee: an end whose
 * nearest corner lies behind or beside the port it joins. The end turns to a side of
 * the tee that the corner lies on and no other end uses, so a moved tee drags the
 * corner at its angle. Every other end keeps its port. A pipe a person is still drawing
 * takes no side, so it never turns another end. A pipe it replaces keeps its sides.
 */
const face = (resolved: Resolved[]): Resolved[] => {
  const used = new Map<string, Set<location.Outer>>();
  const claim = (node: string, side: location.Outer): void => {
    const sides = used.get(node) ?? new Set();
    sides.add(side);
    used.set(node, sides);
  };
  interface Hook {
    index: number;
    first: boolean;
    end: End;
    center: xy.XY;
    corner: xy.XY;
  }
  const hooks: Hook[] = [];
  resolved.forEach(({ pipe, source, target }, index) => {
    if (pipe.unfinished === true) return;
    const drawn = pipe.bends.length > 0;
    for (const [end, body, first] of [
      [pipe.source, source, true],
      [pipe.target, target, false],
    ] as const) {
      if (body.routing !== "center") continue;
      const center = box.center(body.box);
      const corner = first ? pipe.bends[0] : pipe.bends[pipe.bends.length - 1];
      const out = Route.OUTWARD[end.handle.orientation];
      if (drawn && xy.dot(xy.sub(corner, center), out) <= SAME)
        hooks.push({ index, first, end, center, corner });
      else claim(end.node, end.handle.orientation);
    }
  });
  // Hooks turn in key order, so the order of the pipes never changes a side.
  const keyOf = (h: Hook): string => resolved[h.index].pipe.key;
  hooks.sort((a, b) =>
    keyOf(a) !== keyOf(b) ? (keyOf(a) < keyOf(b) ? -1 : 1) : a.first ? -1 : 1,
  );
  const out = resolved.map((r) => ({ ...r, pipe: { ...r.pipe } }));
  for (const { index, first, end, center, corner } of hooks) {
    const taken = used.get(end.node);
    const side =
      sidesOf(center, corner).find((s) => taken?.has(s) !== true) ??
      end.handle.orientation;
    claim(end.node, side);
    const turned = { ...end, handle: { ...end.handle, orientation: side } };
    if (first) out[index].pipe.source = turned;
    else out[index].pipe.target = turned;
  }
  return out;
};

const SOURCE_LEG = ":source";
const TARGET_LEG = ":target";

/** exitOf is how the router meets an end on a body. */
const exitOf = (body: Body): { free: boolean; centered: boolean } => ({
  free: body.routing === "free",
  centered: body.routing === "center",
});

/** legOf asks the router for the leg from a handle to a drawn corner. */
const legOf = (
  pipe: Pipe,
  end: End,
  body: Body,
  bend: xy.XY,
  first: boolean,
): Route.Request => {
  const free = { position: bend, orientation: "left" as const };
  const point = box.construct(bend, { width: 0, height: 0 });
  const exit = exitOf(body);
  return {
    key: `${pipe.key}${first ? SOURCE_LEG : TARGET_LEG}`,
    owner: pipe.key,
    source: first ? end.handle : free,
    target: first ? free : end.handle,
    sourceBox: first ? body.box : point,
    targetBox: first ? point : body.box,
    sourceFree: first ? exit.free : true,
    targetFree: first ? true : exit.free,
    sourceCentered: first && exit.centered,
    targetCentered: !first && exit.centered,
    width: pipe.width,
  };
};

/**
 * straightLeg is the leg from a handle to a drawn corner that lies straight out of it,
 * or null when the corner lies to a side. Like the parts between two drawn corners, it
 * stays where it is, even beside or through a symbol.
 */
const straightLeg = (end: End, body: Body, corner: xy.XY): xy.XY[] | null => {
  const from = endOf(end, body);
  const out = Route.OUTWARD[end.handle.orientation];
  const d = xy.sub(corner, from);
  if (Math.abs(d.x * out.y - d.y * out.x) > SAME || xy.dot(d, out) <= SAME) return null;
  return [
    exitOf(body).free || exitOf(body).centered ? from : tuck(from, corner),
    corner,
  ];
};

/** fittingAt returns the fitting a line draws where its end, at point, meets a part. */
const fittingAt = (
  { fitting, start }: End,
  point: xy.XY | undefined,
  origin?: xy.XY,
): fittings.Fitting | undefined => {
  if (fitting == null || fitting === "plain") return undefined;
  const at =
    start == null || point == null
      ? fittings.STANDOFF
      : xy.distance(origin ?? point, start);
  return { look: fitting, at, origin };
};

/** room returns how far a line runs straight from its first or last point before its
 * first corner starts to curve. A line that runs straight to its other end has room up
 * to the fitting there, or to the fillets of the tee there when tee is true. */
const room = (line: Line, first: boolean, tee: boolean): number => {
  const leaves = Path.leave(line.points, first);
  if (leaves == null) return 0;
  const { len, next } = leaves;
  if (next !== (first ? line.points.length - 1 : 0))
    return len - cornerRadius(line.width);
  const far = line.fittings?.[first ? 1 : 0];
  const a = line.width / 2;
  return len - Math.max(tee ? a + 2.5 : 0, far == null ? 0 : fittings.extent(far, a));
};

/** TeeArm is one tubular line that leaves a tee. */
interface TeeArm {
  line: Line;
  first: boolean;
  /** u is the direction the arm leaves the tee, or null for a line with no length. */
  u: xy.XY | null;
}

/**
 * teeFittings gives each tubular line that meets a tee with a fitting the look it
 * draws on its arm: an ends look past the fillets on every arm, an olet on each branch,
 * or a block on the widest arm. A look that the arm's straight run cannot hold draws
 * nothing.
 */
const teeFittings = (
  bodies: ReadonlyMap<string, Body>,
  junctions: Iterable<Route.Junction>,
  lines: Line[],
): void => {
  const byKey = new Map(lines.map((ln) => [ln.key, ln]));
  const tees = [...junctions];
  // centered holds each line end that meets a tee, by its line's key and end.
  const centered = new Set(
    tees.flatMap(({ ends }) => ends.map(({ line, first }) => `${line} ${first}`)),
  );
  for (const j of tees) {
    const look = bodies.get(j.key)?.fitting;
    if (look == null || look === "plain") continue;
    const arms = j.ends.flatMap(({ line: key, first }): TeeArm[] => {
      const line = byKey.get(key);
      if (line == null || !tubular(line.draw)) return [];
      return [{ line, first, u: Path.leave(line.points, first)?.u ?? null }];
    });
    if (arms.length === 0) continue;
    const reach = Math.max(...arms.map(({ line }) => line.width / 2));
    const set = ({ line, first }: TeeArm, fitting: fittings.Fitting): void => {
      const both = line.fittings ?? [undefined, undefined];
      line.fittings = first ? [fitting, both[1]] : [both[0], fitting];
    };
    // A block is a body, so it draws while any pipe meets it.
    if (look === "block") {
      const widest = arms.reduce((a, b) => (b.line.width > a.line.width ? b : a));
      set(widest, { look, at: 0, half: reach + 3.5 });
      continue;
    }
    // Two lines meet as a bend or a straight run, where no look draws.
    if (arms.length < 3) continue;
    const place = (arm: TeeArm, fitting: fittings.Fitting): void => {
      const { line, first } = arm;
      const tee = centered.has(`${line.key} ${!first}`);
      if (fittings.extent(fitting, line.width / 2) <= room(line, first, tee))
        set(arm, fitting);
    };
    // opposite returns the arm that runs straight on from arm, if any.
    const opposite = (arm: TeeArm): TeeArm | undefined =>
      arms.find(
        (o) => o !== arm && arm.u != null && o.u != null && xy.dot(arm.u, o.u) < -0.99,
      );
    if (look === "olet") {
      for (const arm of arms)
        if (opposite(arm) == null) place(arm, { look, at: reach });
      continue;
    }
    const at = fittings.armAt(look, reach);
    for (const arm of arms) {
      // A thin run tapers from the wide run it meets head on, so its look starts past
      // the taper, at its own size.
      const taper = arm.line.joint?.ends[arm.first ? 0 : 1].reach ?? 0;
      place(arm, { look, at: Math.max(at, taper) });
    }
  }
};

// Open arms take part in the joint and its fittings only. Use the actual directions
// and meeting point after routing, since a drawn pipe can turn away from its port.
const openArms = (
  bodies: Body[],
  junctions: Map<string, Route.Junction>,
  paths: ReadonlyMap<string, xy.XY[]>,
  pipes: ReadonlyMap<string, Pipe>,
): Line[] => {
  const out: Line[] = [];
  for (const { key, box: bounds, arms } of bodies) {
    if (arms == null || arms.length === 0) continue;
    const j = junctions.get(key) ?? { key, at: box.center(bounds), ends: [] };
    const tubes = j.ends.every(({ line }) => {
      const pipe = pipes.get(line);
      return pipe != null && tubular(pipe.draw);
    });
    if (j.ends.length >= 3 || !tubes) continue;
    const sides = new Set(arms);
    let at = j.at;
    let source: Pipe | undefined;
    for (const { line, first } of j.ends) {
      const path = paths.get(line);
      if (path == null) continue;
      at = first ? path[0] : path[path.length - 1];
      const u = Path.leave(path, first)?.u;
      if (u != null) sides.delete(sidesOf(xy.ZERO, u)[0]);
      source ??= pipes.get(line);
    }
    if (sides.size + j.ends.length !== arms.length) continue;
    const width = source?.width ?? Tube.DEFAULT_WIDTH;
    const length = Math.max(box.width(bounds) / 2, width / 2 + 6);
    for (const side of sides) {
      const line = `${key}:arm:${side}`;
      j.ends.push({ line, first: true });
      out.push({
        key: line,
        openArm: true,
        points: [at, xy.translate(at, xy.scale(Route.OUTWARD[side], length))],
        draw: source?.draw ?? "tube",
        strokeWidth: source?.strokeWidth ?? 2,
        width,
        color: source?.color,
        bridges: [],
        gaps: [],
        labels: [],
      });
    }
    junctions.set(key, j);
  }
  return out;
};

// Keep both mouths square to their ports while easing the small offset between
// them. These two control points are for paint alone, never editable bends.
const ease = (a: xy.XY, b: xy.XY): xy.XY[] => {
  const axis = Math.abs(a.x - b.x) > Math.abs(a.y - b.y) ? "x" : "y";
  if (a.x === b.x || a.y === b.y) return [a, b];
  const step = (b[axis] - a[axis]) / 3;
  return [a, { ...a, [axis]: a[axis] + step }, { ...b, [axis]: b[axis] - step }, b];
};

// The router can merge nearby tracks, or leave a short sideways step on a
// junction. Keep the step clear of the tee and the paint centered on both ports.
const align = (path: xy.XY[], { pipe, source, target }: Resolved, joining: boolean) => {
  if (
    !tubular(pipe.draw) ||
    path.length < 2 ||
    path.length > 4 ||
    pipe.segments.length > 0 ||
    pipe.bends.length > (pipe.unfinished ? 1 : 0)
  )
    return;
  const a = path[0],
    b = path[path.length - 1];
  const axis = Math.abs(a.x - b.x) > Math.abs(a.y - b.y) ? "x" : "y";
  const cross = direction.swap(axis);
  const span = b[axis] - a[axis];
  const first = source.routing === "center";
  const last = target.routing === "center" || joining;
  const lo = first ? a[cross] : pipe.source.handle.position[cross];
  const hi =
    last || target.routing === "free" ? b[cross] : pipe.target.handle.position[cross];
  const delta = Math.abs(hi - lo);
  if (
    (delta === 0 && path.length === 2 && a[cross] === lo && b[cross] === hi) ||
    Math.abs(span) < Route.DEFAULT_OPTIONS.stub ||
    delta >= Route.SNAP ||
    (delta > 1 && !first && !last)
  )
    return;
  const sign = Math.sign(span);
  if (
    (!first && Route.OUTWARD[pipe.source.handle.orientation][axis] !== sign) ||
    (!last &&
      target.routing !== "free" &&
      Route.OUTWARD[pipe.target.handle.orientation][axis] !== -sign)
  )
    return;
  if (
    path.some(
      (p, i) =>
        p[cross] < Math.min(lo, hi) - SAME ||
        p[cross] > Math.max(lo, hi) + SAME ||
        (i > 0 && (p[axis] - path[i - 1][axis]) * sign < 0),
    )
  )
    return;
  const start = { ...a, [cross]: lo };
  const end = { ...b, [cross]: hi };
  const mid = (a[axis] + b[axis]) / 2;
  const at = first ? lo : last ? hi : (lo + hi) / 2;
  // Keep the straight hit path inside the tube for the whole curve.
  const curved = delta > 0 && delta <= pipe.width / 2 && delta <= Math.abs(span) / 5;
  const points =
    delta > 0 && !curved
      ? [start, { ...start, [axis]: mid }, { ...end, [axis]: mid }, end]
      : [
          { ...a, [cross]: at },
          { ...b, [cross]: at },
        ];
  return { points, cross, start, end, curved };
};

const tubeOf = (line: Line): joints.Tube => ({
  key: line.key,
  points: line.drawn ?? line.points,
  width: line.width,
  inner: Math.min(line.width, tubeWidth(line.strokeWidth)),
  radius: cornerRadius(line.width),
});

// Only the painted tube splits. Picking the next tap still uses the whole path.
const previewJoin = (
  lines: Line[],
  tubes: joints.Tube[],
  { key, part, after, at }: NonNullable<LayoutParams["join"]>,
) => {
  const host = lines.find((l) => l.key === key);
  const tube = tubes.find((t) => t.key === key);
  if (!host || !tube || after >= host.points.length) return;
  const direct = host.points.length === 2;
  const before = direct
    ? ease(tube.points[0], at)
    : [...tube.points.slice(0, part + 1), at];
  const rest = direct
    ? ease(at, tube.points[tube.points.length - 1])
    : [at, ...tube.points.slice(after)];
  const tail = `${key}:tail`;
  // The draft draws the overlap. The repeated point keeps the elbow square.
  tubes.splice(tubes.indexOf(tube), 1);
  tubes.push({ ...tube, points: before }, { ...tube, key: tail, points: rest });
  host.drawn = [...before, ...rest];
  return { head: key, tail };
};

/** joinPipes returns the lines that make one pipe, as sets of their keys. A pipe runs
 * on through a tee and through a part on the line. A tube also runs on through an
 * inline symbol where exactly two tubes meet. A tube never joins a signal, and a pipe a
 * person is still drawing joins no other. */
const joinPipes = (
  pipes: readonly Pipe[],
  bodies: ReadonlyMap<string, Body>,
): disjoint.Sets => {
  const sets = new disjoint.Sets();
  const tubes = new Map<string, string[]>();
  const signals = new Map<string, string[]>();
  for (const { key, draw, source, target, unfinished } of pipes) {
    if (unfinished === true) continue;
    const at = tubular(draw) ? tubes : signals;
    for (const { node } of [source, target])
      map.getOrInsert(at, node, () => []).push(key);
  }
  for (const at of [tubes, signals])
    for (const [node, [first, ...rest]] of at) {
      const { routing, inline } = bodies.get(node) ?? {};
      const runsOn = routing === "center" || routing === "under";
      const through = inline === true && at === tubes && rest.length === 1;
      if (runsOn || through) rest.forEach((key) => sets.union(key, first));
    }
  return sets;
};

/**
 * layout turns pipes into drawn lines. A pipe with drawn corners keeps them. The leg
 * from a handle to its nearest corner is straight when the corner lies straight out of
 * the handle, else routed. A pipe with a dragged path keeps it. The router draws every
 * other pipe clear of every body, keepout, and drawn path. A pipe a person is still
 * drawing routes after the others, so it never moves them, and it never decides where a
 * tee sits. Lines that meet at a center straighten into tees, and each crossing bridges
 * exactly one of its two lines. Where a line passes through the wall of a container, it
 * takes the wall's mark. Labels go where `Labels.place` puts them. A pipe whose symbol
 * is missing, or that the router cannot draw, is left out.
 */
export const layout = ({
  bodies,
  pipes,
  cache,
  budget,
  join,
}: LayoutParams): Layout => {
  const obstacles: Route.Obstacle[] = [];
  const incomplete: Body[] = [];
  for (const b of bodies.values()) {
    if (b.arms != null) incomplete.push(b);
    if (b.routing === "through") continue;
    if (solid(b.routing) && box.area(b.box) > 0)
      obstacles.push({ key: b.key, box: b.box });
    b.keepouts.forEach((k, i) =>
      obstacles.push({
        key: `${b.key}:${i}`,
        box: k.box,
        body: k.drawing ? b.box : null,
      }),
    );
  }
  const resolved = face(
    pipes.flatMap((pipe): Resolved[] => {
      const source = bodies.get(pipe.source.node);
      const target = bodies.get(pipe.target.node);
      return source == null || target == null ? [] : [{ pipe, source, target }];
    }),
  ).filter(({ pipe }) => pipe.replaced !== true);
  const square = new Map<string, xy.XY[]>();
  const fixed: Route.Fixed[] = [];
  const settled: Route.Request[] = [];
  const unfinished: Route.Request[] = [];
  // drawn holds the corners of each drawn pipe and the legs that need no router.
  const drawn = new Map<
    string,
    { bends: xy.XY[]; head: xy.XY[] | null; tail: xy.XY[] | null }
  >();
  for (const { pipe, source, target } of resolved) {
    const requests = pipe.unfinished === true ? unfinished : settled;
    const bends =
      pipe.bends.length === 0 || pipe.unfinished === true
        ? pipe.bends
        : settle(pipe, source, target);
    if (bends.length > 0) {
      const last = bends[bends.length - 1];
      const head = xy.equals(endOf(pipe.source, source), bends[0], SAME)
        ? []
        : straightLeg(pipe.source, source, bends[0]);
      const tail = xy.equals(endOf(pipe.target, target), last, SAME)
        ? []
        : (straightLeg(pipe.target, target, last)?.reverse() ?? null);
      drawn.set(pipe.key, { bends, head, tail });
      if (pipe.unfinished !== true)
        fixed.push({
          key: pipe.key,
          points: Pen.clean([...(head ?? []), ...bends, ...(tail ?? [])]),
          width: pipe.width,
        });
      if (head == null) requests.push(legOf(pipe, pipe.source, source, bends[0], true));
      if (tail == null) requests.push(legOf(pipe, pipe.target, target, last, false));
      continue;
    }
    const points = pipe.segments.length > 0 ? stitch(pipe, source, target) : null;
    if (points != null) {
      square.set(pipe.key, points);
      fixed.push({ key: pipe.key, points, width: pipe.width });
      continue;
    }
    const from = exitOf(source);
    const to = exitOf(target);
    requests.push({
      key: pipe.key,
      source: pipe.source.handle,
      target: pipe.target.handle,
      sourceBox: source.box,
      targetBox: target.box,
      sourceFree: from.free,
      targetFree: to.free,
      sourceCentered: from.centered,
      targetCentered: to.centered,
      width: pipe.width,
    });
  }
  const routed = Route.route({ requests: settled, obstacles, fixed, cache, budget });
  if (unfinished.length > 0) {
    const widthOf = new Map(resolved.map(({ pipe }) => [pipe.key, pipe.width]));
    const laid = settled.flatMap((r): Route.Fixed[] => {
      const points = routed.get(r.key);
      const width = widthOf.get(r.owner ?? r.key);
      return points == null || width == null ? [] : [{ key: r.key, points, width }];
    });
    const after = Route.route({
      requests: unfinished,
      obstacles,
      fixed: [...fixed, ...laid],
    });
    for (const [key, points] of after) routed.set(key, points);
  }
  for (const [key, points] of routed) square.set(key, points);
  for (const [key, { bends, ...legs }] of drawn) {
    const head = legs.head ?? routed.get(`${key}${SOURCE_LEG}`);
    const tail = legs.tail ?? routed.get(`${key}${TARGET_LEG}`);
    square.delete(`${key}${SOURCE_LEG}`);
    square.delete(`${key}${TARGET_LEG}`);
    if (head == null || tail == null) continue;
    square.set(key, Pen.clean([...head, ...bends, ...tail]));
  }
  const junctions = new Map<string, Route.Junction>();
  for (const { pipe, source, target } of resolved)
    for (const [end, body, first] of [
      [pipe.source, source, true],
      [pipe.target, target, false],
    ] as const) {
      if (body.routing !== "center") continue;
      const j = junctions.get(end.node) ?? {
        key: end.node,
        at: box.center(body.box),
        ends: [],
      };
      j.ends.push({
        line: pipe.key,
        first,
        passive: !tubular(pipe.draw) || pipe.unfinished === true,
      });
      junctions.set(end.node, j);
    }
  // A placed tee's first pipe can already have a short step to straighten.
  const tees = [...junctions.values()].filter(
    (j) => j.ends.length > 1 || (bodies.get(j.key)?.arms != null && !j.ends[0].passive),
  );
  // Signal lines follow a tube through a tee. A tee of signal lines alone joins as one.
  const drawing = new Set(
    resolved.filter(({ pipe }) => pipe.unfinished === true).map(({ pipe }) => pipe.key),
  );
  for (const j of tees) {
    const placed = j.ends.filter((e) => !drawing.has(e.line));
    if (placed.every((e) => e.passive === true))
      for (const e of placed) e.passive = false;
  }
  const joined = Route.join(square, tees);
  const lines: Line[] = [];
  const meets = new Map<string, xy.XY>();
  const unrouted = new Set<string>();
  for (const item of resolved) {
    const { pipe, source, target } = item;
    const route = joined.get(pipe.key);
    if (route == null) {
      if (pipe.unfinished !== true) unrouted.add(pipe.key);
      continue;
    }
    const span = align(route, item, pipe.unfinished === true && join != null);
    const path = span?.points ?? route;
    const points = [...path];
    const last = points.length - 1;
    for (const [body, at] of [
      [source, points[0]],
      [target, points[last]],
    ] as const)
      if (body.routing === "center" || body.routing === "under")
        meets.set(body.key, xy.sub(at, box.center(body.box)));
    const drawn = [...path];
    const radius = cornerRadius(pipe.width);
    drawn[0] = under(
      faced(path, true, pipe.source, radius),
      pipe.source,
      source,
      pipe.draw,
    );
    drawn[last] = under(
      faced(path, false, pipe.target, radius),
      pipe.target,
      target,
      pipe.draw,
    );
    if (span != null) {
      const { cross, start, end } = span;
      drawn[0] = { ...drawn[0], [cross]: start[cross] };
      drawn[last] = { ...drawn[last], [cross]: end[cross] };
    }
    const runs = !xy.equals(drawn[0], path[0]) || !xy.equals(drawn[last], path[last]);
    lines.push({
      drawn: span?.curved ? ease(drawn[0], drawn[last]) : runs ? drawn : undefined,
      key: pipe.key,
      points,
      bridges: [],
      gaps: [],
      draw: pipe.draw,
      strokeWidth: pipe.strokeWidth,
      width: pipe.width,
      rank: pipe.rank,
      color: pipe.color,
      labels: [],
      fittings: [
        fittingAt(pipe.source, points[0], span?.start),
        fittingAt(pipe.target, points[last], span?.end),
      ],
    });
  }
  const pipeOf = new Map(resolved.map(({ pipe }) => [pipe.key, pipe]));
  const arms = openArms(incomplete, junctions, joined, pipeOf);
  const drawnLines = arms.length === 0 ? lines : [...lines, ...arms];
  const tubes = drawnLines.filter((l) => tubular(l.draw)).map(tubeOf);
  const split =
    join != null &&
    tubes.some((t) => drawing.has(t.key) && xy.equals(t.points.at(-1)!, join.at, SAME))
      ? previewJoin(lines, tubes, join)
      : undefined;
  const met = joints.meet(tubes);
  if (split != null) {
    const a = met.get(split.head) ?? joints.createJoint();
    const b = met.get(split.tail) ?? joints.createJoint();
    met.set(split.head, {
      ends: [a.ends[0], b.ends[1]],
      shapes: [...a.shapes, ...b.shapes],
    });
  }
  for (const line of drawnLines) {
    const joint = met.get(line.key);
    if (joint != null) line.joint = joint;
  }
  teeFittings(bodies, junctions.values(), drawnLines);
  const crossings = Crossings.cross(lines);
  for (const line of lines) {
    line.bridges = crossings.bridges.get(line.key) ?? [];
    line.gaps = crossings.gaps.get(line.key) ?? [];
  }
  const walled: walls.Keyed[] = [];
  for (const b of bodies.values())
    if (b.wall != null) walled.push({ key: b.key, ...b.wall });
  if (walled.length > 0) {
    const through = walls.cross(
      lines.map((ln) => ({
        key: ln.key,
        points: ln.points,
        wire: pipeOf.get(ln.key)?.wire === true,
      })),
      walled,
    );
    for (const line of lines) {
      const found = through.get(line.key);
      if (found != null) line.wallCrossings = found;
    }
  }
  const blocks: box.Box[] = [];
  for (const b of bodies.values()) {
    if (b.routing !== "through" && box.area(b.box) > 0) blocks.push(b.box);
    for (const k of b.keepouts) blocks.push(k.box);
  }
  const placed = Labels.place(
    lines.map((ln) => {
      const { source, target, label } = pipeOf.get(ln.key)!;
      const text = label?.text.trim() ?? "";
      return {
        ...ln,
        ends: [source.node, target.node],
        label: label == null || text === "" ? undefined : { ...label, text },
      };
    }),
    blocks,
  );
  const joinedPipes = joinPipes(
    resolved.map(({ pipe }) => pipe),
    bodies,
  );
  for (const line of lines) {
    line.pipeGroup = joinedPipes.find(line.key);
    line.labels = placed.labels.get(line.key) ?? [];
    const group = placed.groups.get(line.key);
    if (group != null) line.labelGroup = group;
  }
  return { lines: drawnLines, bodies, meets, unrouted };
};

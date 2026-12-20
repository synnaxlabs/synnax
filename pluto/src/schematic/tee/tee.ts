// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { deep, direction, id, location, uuid, xy } from "@synnaxlabs/x";

import { Edge } from "@/schematic/edge";
import { Node } from "@/schematic/node";
import { bind } from "@/schematic/node/symbol/bind";
import { port } from "@/schematic/port";
import type { Diagram } from "@/vis/diagram";
import { snap } from "@/vis/diagram/snap";

/** JUNCTION is the symbol a tee puts where a branch joins a pipe. Lines meet at its
 * center, and it draws nothing until selected. */
const JUNCTION = "cross_junction";

/** HALF is half the size of a junction at scale 1, so its center lands on the tee. */
const HALF = Node.JUNCTION_SIZE / 2;

/** PORT is the port of a junction that a pipe leaving it toward each side joins. */
const PORT: Record<location.Outer, string> = {
  left: "1",
  right: "2",
  bottom: "3",
  top: "4",
};

/** EPS is the drift under which a part counts as horizontal or vertical. */
const EPS = 0.01;

/** outward returns the side of a that b lies on, along a straight part. */
const outward = (a: xy.XY, b: xy.XY): location.Outer => {
  if (Math.abs(a.y - b.y) < EPS) return b.x < a.x ? "left" : "right";
  return b.y < a.y ? "top" : "bottom";
};

/** holds reports whether two handles are the same. */
const holds = (a: schematic.Handle, b: schematic.Handle): boolean =>
  a.node === b.node && a.param === b.param;

/**
 * split shares the copies of a pipe's label between the two halves of a cut through the
 * pipe. Each copy goes to the half it sits on, or past the middle of the cut, the half
 * nearer it. head and tail are the lengths of the two halves.
 */
const split = (
  label: schematic.EdgeLabel,
  total: number,
  head: number,
  tail: number,
): [schematic.EdgeLabel, schematic.EdgeLabel] => {
  const cut = head + (total - head - tail) / 2;
  const first: schematic.EdgeLabelPosition[] = [];
  const second: schematic.EdgeLabelPosition[] = [];
  for (const p of label.positions) {
    const d = p.along * total;
    if (d <= cut) first.push({ ...p, along: head > 0 ? Math.min(d / head, 1) : 0 });
    else
      second.push({
        ...p,
        along: tail > 0 ? Math.max(d - (total - tail), 0) / tail : 0,
      });
  }
  return [
    { ...label, positions: first },
    { ...label, positions: second },
  ];
};

/** Tap is a point on a pipe where a branch joins it. */
export interface Tap {
  pipe: schematic.Edge;
  /** points are the drawn path of the pipe. */
  points: xy.XY[];
  /** part is the index of the part that holds at, from points[part]. */
  part: number;
  /** elbow is the free side a branch takes at the end of part. */
  elbow?: location.Outer;
  /** distance measures a rounded elbow at the visible pipe, before the cut. */
  distance?: number;
  at: xy.XY;
}

/** axisAt returns the axis that the part of a tap runs along. */
export const axisAt = ({ points, part }: Tap): "x" | "y" =>
  Math.abs(points[part].y - points[part + 1].y) < EPS ? "x" : "y";

export interface TouchParams {
  pipe: schematic.Edge;
  points: xy.XY[];
  cursor: xy.XY;
  /** reach is how far from the pipe the cursor may be. */
  reach: number;
  /** margin is how far from each corner a tap must be. */
  margin: number;
}

/** touch returns the point on a straight part of a pipe nearest the cursor, or null
 * when no horizontal or vertical part is within reach. */
export const touch = ({
  pipe,
  points,
  cursor,
  reach,
  margin,
}: TouchParams): Tap | null => {
  let best: Tap | null = null;
  let near = reach;
  for (let part = 0; part + 1 < points.length; part++) {
    const [a, b] = [points[part], points[part + 1]];
    const horizontal = Math.abs(a.y - b.y) < EPS;
    if (!horizontal && Math.abs(a.x - b.x) >= EPS) continue;
    const axis = horizontal ? "x" : "y";
    const [lo, hi] = [Math.min(a[axis], b[axis]), Math.max(a[axis], b[axis])];
    if (hi - lo < 2 * margin) continue;
    const along = Math.min(Math.max(cursor[axis], lo + margin), hi - margin);
    const at = horizontal ? { x: along, y: a.y } : { x: a.x, y: along };
    const d = xy.distance(at, cursor);
    if (d >= near) continue;
    near = d;
    best = { pipe, points, part, at };
  }
  return best;
};

export interface NearestParams extends Omit<TouchParams, "pipe" | "points"> {
  /** lines are the drawn paths of pipes, by the keys of the pipes. */
  lines: Iterable<{ key: string; points: xy.XY[]; width?: number; tubular?: boolean }>;
  /** source lets a pipe drawn directly from a port join a bend. */
  source?: Edge.Lines.End["handle"];
  /** pipes are the pipes the cursor may join. Lines of other pipes are left out. */
  pipes: schematic.Edge[];
}

// Measure the bend in coordinates along its two arms. The rounded path between
// the tangents has coordinates r(1-t)² and rt². Include the short straight pieces
// between the tangents and the first place a straight tap can land.
const bendDistance = (x: number, y: number, radius: number, margin: number): number => {
  const leg = (v: number) => Math.max(0, radius - v, v - margin);
  let d = Math.min(Math.hypot(x, y), Math.hypot(leg(x), y), Math.hypot(x, leg(y)));
  let lo = 0;
  let hi = 1;
  for (let i = 0; i < 10; i++) {
    const t = (lo + hi) / 2;
    const u = 1 - t;
    const dx = radius * u * u - x;
    const dy = radius * t * t - y;
    d = Math.min(d, Math.hypot(dx, dy));
    if (t * dy > u * dx) hi = t;
    else lo = t;
  }
  return d;
};

/** nearest returns the nearest eligible straight part or elbow. */
export const nearest = ({
  lines,
  pipes,
  cursor,
  reach,
  margin,
  source,
}: NearestParams): Tap | null => {
  const byKey = new Map(pipes.map((p) => [p.key, p]));
  let best: Tap | null = null;
  let near = Infinity;
  for (const { key, points, tubular, width } of lines) {
    const pipe = byKey.get(key);
    if (pipe == null) continue;
    const tube = source != null && tubular === true && width != null;
    const limit = tube ? Math.max(reach, width / 2 + EPS) : reach;
    const straight = touch({
      pipe,
      points,
      cursor,
      reach: Math.min(limit, near),
      margin,
    });
    if (straight != null) {
      near = xy.distance(straight.at, cursor);
      best = straight;
    }
    if (!tube) continue;
    const elbow = location.swap(source.orientation);
    const heading = Edge.Route.OUTWARD[source.orientation];
    const radius = Edge.Lines.cornerRadius(width);
    for (let i = 1; i < points.length - 1; i++) {
      const at = points[i];
      if (xy.distance(at, cursor) > Math.max(margin, radius) + limit) continue;
      const a = xy.sub(points[i - 1], at);
      const b = xy.sub(points[i + 1], at);
      const shortest = Math.min(Math.hypot(a.x, a.y), Math.hypot(b.x, b.y));
      if (
        shortest < margin ||
        !(
          (Math.abs(a.x) < EPS && Math.abs(b.y) < EPS) ||
          (Math.abs(a.y) < EPS && Math.abs(b.x) < EPS)
        ) ||
        xy.dot(a, heading) < -EPS ||
        xy.dot(b, heading) < -EPS
      )
        continue;
      const delta = xy.sub(at, source.position);
      const off = Math.abs(delta.x * heading.y - delta.y * heading.x);
      if (xy.dot(delta, heading) < (off <= 1 ? margin : 2 * margin)) continue;
      const p = xy.sub(cursor, at);
      const d = bendDistance(
        xy.dot(p, xy.normalize(a)),
        xy.dot(p, xy.normalize(b)),
        Math.min(radius, shortest / 2),
        margin,
      );
      if (d >= limit || d >= near) continue;
      near = d;
      best = { pipe, points, at, part: i - 1, elbow, distance: d };
    }
  }
  return best;
};

/** AWAY is how far out along its pipe a tee joins a pipe at a handle in use: one major
 * grid step. */
const AWAY = snap.MAJOR_GRID;

export interface AwayParams {
  pipe: schematic.Edge;
  /** points are the drawn path of the pipe. */
  points: xy.XY[];
  /** from is the handle that holds one end of the pipe, and position where it sits. */
  from: schematic.Handle;
  position: xy.XY;
  /** margin is how far from each corner the tap must be. */
  margin: number;
}

/** away returns the tap AWAY out along a pipe from the handle that holds one of its
 * ends, or null when no straight part of the pipe can hold a tee. */
export const away = ({
  pipe,
  points,
  from,
  position,
  margin,
}: AwayParams): Tap | null => {
  const out = holds(pipe.source, from) ? points : points.toReversed();
  // A line ends under its symbol, so AWAY counts from the handle.
  const cursor = Edge.Path.pointAt(out, AWAY + xy.distance(out[0], position));
  return touch({ pipe, points, cursor, reach: Infinity, margin });
};

/** sideOf returns the side of the line along axis through at that p lies on, or null
 * when p lies on the line. */
const sideOf = (at: xy.XY, axis: "x" | "y", p: xy.XY): location.Outer | null => {
  const d = axis === "x" ? p.y - at.y : p.x - at.x;
  if (Math.abs(d) < EPS) return null;
  if (axis === "x") return d < 0 ? "top" : "bottom";
  return d < 0 ? "left" : "right";
};

/** side returns the side of a tap's part that p lies on, or null when p lies on the
 * line of the part. */
export const side = (tap: Tap, p: xy.XY): location.Outer | null =>
  tap.elbow ?? sideOf(tap.at, axisAt(tap), p);

export interface ApproachParams {
  tap: Tap;
  /** from is the last point of the branch so far, and heading its direction there. */
  from: xy.XY;
  heading: xy.XY;
  /** leaving is true when from is a handle, so the branch first runs a stub out. */
  leaving: boolean;
  stub: number;
  /** pull is how far along the pipe the tap moves to meet from in a straight part. */
  pull: number;
}

export interface Approach {
  tap: Tap;
  /** path holds the points after from, and ends at the tap. */
  path: xy.XY[];
}

/**
 * approach returns a square path from the last point of a branch into a tap. Its last
 * part meets the pipe square, and no part turns straight back. It returns null when
 * from lies on the line of the pipe.
 */
export const approach = ({
  tap,
  from,
  heading,
  leaving,
  stub,
  pull,
}: ApproachParams): Approach | null => {
  const [a, b] = [tap.points[tap.part], tap.points[tap.part + 1]];
  const along =
    tap.elbow == null ? axisAt(tap) : direction.swap(location.direction(tap.elbow));
  const across = along === "x" ? "y" : "x";
  const toward = Math.sign(tap.at[across] - from[across]);
  if (toward === 0 || Math.abs(tap.at[across] - from[across]) < EPS) return null;
  const point = (al: number, ac: number): xy.XY =>
    along === "x" ? { x: al, y: ac } : { x: ac, y: al };
  const path: xy.XY[] = [];
  let p = from;
  if (leaving && heading[across] !== toward) {
    p = xy.translate(from, xy.scale(heading, stub));
    path.push(p);
  }
  const [lo, hi] = [Math.min(a[along], b[along]), Math.max(a[along], b[along])];
  const lined =
    tap.elbow == null &&
    Math.abs(tap.at[along] - p[along]) <= pull &&
    p[along] > lo &&
    p[along] < hi;
  const at = lined ? point(p[along], tap.at[across]) : tap.at;
  const mid = (p[across] + at[across]) / 2;
  const jog = [point(p[along], mid), point(at[along], mid), at];
  const offset = Math.abs(at[along] - p[along]);
  if (tap.elbow == null ? offset <= EPS : offset < Edge.Route.SNAP) path.push(at);
  else if (heading[across] === 0) {
    const ahead = Math.sign(at[along] - p[along]) !== -heading[along];
    path.push(...(ahead ? [point(at[along], p[across]), at] : jog));
  } else
    path.push(
      ...(heading[across] === toward ? jog : [point(at[along], p[across]), at]),
    );
  return { tap: { ...tap, at }, path };
};

/** Cut is where a symbol splits a pipe in two. */
interface Cut {
  /** into is where the first half ends, at head. */
  into: xy.XY;
  head: schematic.Handle;
  /** out is where the second half starts, at tail. */
  out: xy.XY;
  tail: schematic.Handle;
}

/** Halves are the keys of the two halves of a cut pipe: head from its source, and tail
 * to its target. */
interface Halves {
  head: string;
  tail: string;
}

/** after returns the first vertex past the cut. An elbow consumes its vertex. */
export const after = ({ part, elbow }: Tap): number => part + (elbow == null ? 1 : 2);

/** halve returns the actions that split the pipe of a tap in two at a cut. Each half
 * keeps its corners and label copies. */
const halve = (
  tap: Tap,
  { into, head, out, tail }: Cut,
  keys: Halves,
): schematic.Action[] => {
  const { pipe, points, part } = tap;
  const { config } = pipe;
  const drawn = config.bends.length > 0 || config.segments.length > 0;
  const bendsOf = (path: xy.XY[]): xy.XY[] =>
    drawn ? Edge.Pen.clean(path).slice(1, -1) : [];
  const headPath = [...points.slice(0, part + 1), into];
  const tailPath = [out, ...points.slice(after(tap))];
  const [headLabel, tailLabel] = split(
    config.label,
    Edge.Path.lengthOf(points),
    Edge.Path.lengthOf(headPath),
    Edge.Path.lengthOf(tailPath),
  );
  return [
    schematic.removeEdge({ key: pipe.key }),
    schematic.addEdge({
      edge: {
        ...pipe,
        key: keys.head,
        target: head,
        config: { ...config, bends: bendsOf(headPath), segments: [], label: headLabel },
      },
    }),
    schematic.addEdge({
      edge: {
        ...pipe,
        key: keys.tail,
        source: tail,
        config: { ...config, bends: bendsOf(tailPath), segments: [], label: tailLabel },
      },
    }),
  ];
};

export interface Tee {
  /** actions put a junction at the tap and split the pipe in two through it. */
  actions: schematic.Action[];
  /** end is the handle of the junction that the branch joins. */
  end: schematic.Handle;
}

/** Keys are the keys of the junction a tee adds and of the two halves of its pipe. */
export interface Keys extends Halves {
  node: string;
}

export interface Options {
  /** keys default to new keys for the junction and the tail, and to the key of the pipe
   * for the head. */
  keys?: Keys;
  /** parent is the group the junction joins. */
  parent?: string;
}

/**
 * tee splits a pipe at a tap through a new junction, with a branch leaving toward
 * `branch`. Unless `keys` says otherwise, the first half keeps the key of the pipe.
 * Each pipe joins the junction port on the side it leaves toward. A drawn pipe keeps
 * its corners on both halves, and a routed pipe stays routed. Both halves keep the
 * label, and each keeps the copies that sit on it.
 */
export const tee = (
  tap: Tap,
  branch: location.Outer,
  { keys, parent }: Options = {},
): Tee => {
  const { points, part, at } = tap;
  const { node, head, tail } = keys ?? {
    node: id.create(),
    head: tap.pipe.key,
    tail: id.create(),
  };
  return {
    actions: [
      schematic.setNode({
        node: {
          key: node,
          name: Node.builtinLabel(JUNCTION),
          position: xy.translate(at, { x: -HALF, y: -HALF }),
          config: Node.createConfig({
            variant: "symbol",
            spec: { type: "builtin", name: JUNCTION },
          }),
          ...(parent == null ? {} : { parent }),
        },
      }),
      ...halve(
        tap,
        {
          into: at,
          head: { node, param: PORT[outward(at, points[part])] },
          out: at,
          tail: { node, param: PORT[outward(at, points[after(tap)])] },
        },
        { head, tail },
      ),
    ],
    end: { node, param: PORT[branch] },
  };
};

const centerOf = (node: schematic.Node): xy.XY => {
  const scale = "scale" in node.config ? node.config.scale : 1;
  return xy.translate(node.position, { x: HALF * scale, y: HALF * scale });
};

/** Leg is a pipe seen from the end away from the symbol it is joined through. */
interface Leg {
  end: schematic.Handle;
  /** bends run from end toward the symbol. */
  bends: xy.XY[];
}

const legOf = (pipe: schematic.Edge, node: string): Leg =>
  pipe.target.node === node
    ? { end: pipe.source, bends: pipe.config.bends }
    : { end: pipe.target, bends: pipe.config.bends.toReversed() };

const drawnText = ({ name, config }: schematic.Edge): string =>
  Node.Label.drawnText(config.label, name);

// Joins two pipes through a symbol. A drawn join turns at through when it is not null,
// and runs straight from the last corner of one pipe to the first of the other when it
// is. The join keeps the name and label of the first pipe, with the copies of both pipes
// when their labels draw the same text. lengthOf estimates how long each pipe draws.
const join = (
  node: string,
  [a, b]: [schematic.Edge, schematic.Edge],
  through: xy.XY | null,
  lengthOf: (pipe: schematic.Edge) => number,
): schematic.Edge => {
  const [first, second] =
    b.target.node === node && a.target.node !== node ? [b, a] : [a, b];
  const head = legOf(first, node);
  const tail = legOf(second, node);
  const drawn = head.bends.length > 0 || tail.bends.length > 0;
  const middle = through == null ? [] : [through];
  const bends = drawn
    ? Edge.Pen.clean([...head.bends, ...middle, ...tail.bends.toReversed()])
    : [];
  const [la, lb] = [lengthOf(first), lengthOf(second)];
  const along = (pipe: schematic.Edge, flipped: boolean, from: number, len: number) =>
    pipe.config.label.positions.map((p) => ({
      ...p,
      along:
        la + lb > 0
          ? (from + (flipped ? 1 - p.along : p.along) * len) / (la + lb)
          : p.along,
    }));
  const { label } = first.config;
  const positions = [
    ...along(first, first.target.node !== node, 0, la),
    ...(drawnText(second) === drawnText(first)
      ? along(second, second.source.node !== node, la, lb)
      : []),
  ];
  return {
    ...first,
    source: head.end,
    target: tail.end,
    config: { ...first.config, bends, segments: [], label: { ...label, positions } },
  };
};

// Estimates how long a pipe draws from the centers of its symbols and its corners. A
// routed pipe runs square, so its estimate is the distance along both axes.
const estimate =
  (nodes: Map<string, schematic.Node>) =>
  (pipe: schematic.Edge): number => {
    const a = nodes.get(pipe.source.node);
    const b = nodes.get(pipe.target.node);
    if (a == null || b == null) return 0;
    const [from, to] = [centerOf(a), centerOf(b)];
    if (pipe.config.bends.length === 0)
      return Math.abs(to.x - from.x) + Math.abs(to.y - from.y);
    return Edge.Path.lengthOf([from, ...pipe.config.bends, to]);
  };

// Whether two pipes left on a symbol close up into one when the symbol goes.
const joinable = (node: string, pipes: schematic.Edge[]): boolean => {
  const [a, b] = pipes;
  if (a.config.variant !== b.config.variant || !continuous(node, pipes)) return false;
  const ends = [a, b].map((e) => (e.source.node === node ? e.target : e.source));
  return ends.every((h) => h.node !== node) && ends[0].node !== ends[1].node;
};

// Joining can reverse one pipe. A line moves its bands from source to target, so a
// reversed pipe shows its flow the wrong way round.
const continuous = (node: string, [a, b]: schematic.Edge[]): boolean => {
  const x = a.config;
  const y = b.config;
  if (x.stalenessTimeout !== y.stalenessTimeout || x.states.length !== y.states.length)
    return false;
  const reversed = (a.source.node === node) === (b.source.node === node);
  return x.states.every((state) => {
    if (reversed && state.key !== "contents" && bind.sourced(state)) return false;
    return deep.equal(
      state,
      y.states.find((other) => other.key === state.key),
    );
  });
};

const gone = (node: string, pipes: schematic.Edge[], joins: boolean): boolean =>
  pipes.length === 0 || (joins && pipes.length === 2 && joinable(node, pipes));

/** vanishes is true when the junction node goes away once the pipe with key leaving no
 * longer ends on it. joins is false for a junction that never joins its last two pipes,
 * such as a block tee. heal follows the same rule. */
export const vanishes = (
  pipes: schematic.Edge[],
  node: string,
  leaving: string,
  joins: boolean = true,
): boolean =>
  gone(
    node,
    pipes.filter(
      (e) => e.key !== leaving && (e.source.node === node || e.target.node === node),
    ),
    joins,
  );

/**
 * heal appends to actions what closes up each line they break. A removed symbol that
 * holds two pipes joins them only if their kinds, readings and directions agree. A
 * junction left with two pipes joins them through its center under the same conditions,
 * and one left with none goes away. A join keeps the key of the pipe that entered the
 * symbol or junction.
 */
export const heal = (
  current: schematic.Schematic,
  actions: schematic.Action[],
): schematic.Action[] => {
  const removed = new Set<string>();
  const edges = new Map(current.edges.map((e) => [e.key, e]));
  const touched = new Set<string>();
  const drop = (e: schematic.Edge): void => {
    edges.delete(e.key);
    touched.add(e.source.node).add(e.target.node);
  };
  for (const a of actions)
    if (a.type === "remove_node") removed.add(a.removeNode.key);
    else if (a.type === "remove_edge") {
      const e = edges.get(a.removeEdge.key);
      if (e != null) drop(e);
    } else if (a.type === "add_edge") edges.set(a.addEdge.edge.key, a.addEdge.edge);
  if (touched.size === 0 && removed.size === 0) return actions;
  const held = (node: string): schematic.Edge[] =>
    [...edges.values()].filter((e) => e.source.node === node || e.target.node === node);
  // after holds the pipes the actions leave. A removed symbol takes its pipes with it.
  const after = new Map(edges);
  for (const node of removed) for (const e of held(node)) after.delete(e.key);
  const nodes = new Map(current.nodes.map((n) => [n.key, n]));
  for (const key of removed) {
    const pipes = held(key);
    pipes.forEach(drop);
    const node = nodes.get(key);
    if (node == null) continue;
    const routing = Node.routingOf(node.config);
    if (routing !== "around" && routing !== "under") continue;
    if (pipes.length !== 2 || !joinable(key, pipes)) continue;
    const pipe = join(key, [pipes[0], pipes[1]], null, estimate(nodes));
    edges.set(pipe.key, pipe);
  }
  const before = (node: string): number =>
    current.edges.filter((e) => e.source.node === node || e.target.node === node)
      .length;
  const vanished: string[] = [];
  for (const node of current.nodes) {
    if (!touched.has(node.key) || removed.has(node.key)) continue;
    if (Node.routingOf(node.config) !== "center") continue;
    const pipes = held(node.key);
    // A junction changes only when the actions take a pipe from it.
    const goes = gone(node.key, pipes, Node.heals(node.config));
    if (pipes.length >= before(node.key) || !goes) continue;
    vanished.push(node.key);
    if (pipes.length === 0) continue;
    pipes.forEach((e) => edges.delete(e.key));
    const pipe = join(node.key, [pipes[0], pipes[1]], centerOf(node), estimate(nodes));
    edges.set(pipe.key, pipe);
  }
  return [
    ...actions,
    ...[...after]
      .filter(([key, e]) => edges.get(key) !== e)
      .map(([key]) => schematic.removeEdge({ key })),
    ...vanished.map((key) => schematic.removeNode({ key })),
    ...[...edges]
      .filter(([key, e]) => after.get(key) !== e)
      .map(([, edge]) => schematic.addEdge({ edge })),
  ];
};

/** Inline is a symbol a pipe may run through, from one port to the port across. */
export interface Inline {
  key: string;
  position: xy.XY;
  ports: Diagram.Port[];
}

const ACROSS: Record<"x" | "y", [location.Outer, location.Outer]> = {
  x: ["left", "right"],
  y: ["top", "bottom"],
};

/** axisOf returns the axis an inline symbol runs along, or null when it has no two
 * ports that face away from each other on one line. */
export const axisOf = ({ ports }: Inline): "x" | "y" | null => {
  if (ports.length !== 2) return null;
  for (const axis of ["x", "y"] as const) {
    const [lo, hi] = ACROSS[axis];
    const a = ports.find((p) => p.orientation === lo);
    const b = ports.find((p) => p.orientation === hi);
    const across = axis === "x" ? "y" : "x";
    if (a != null && b != null && Math.abs(a.position[across] - b.position[across]) < 1)
      return axis;
  }
  return null;
};

/**
 * splice cuts a pipe at a tap and runs it through an inline symbol that has no pipes
 * yet. The symbol moves square onto the part, and onto the tap too when centered is
 * true. It returns null when the symbol runs across the part or does not fit inside it.
 * The first half keeps the key of the pipe. Both halves keep the label, and each keeps
 * the copies that sit on it.
 */
export const splice = (
  tap: Tap,
  node: Inline,
  centered: boolean,
): schematic.Action[] | null => {
  const { points, part, at } = tap;
  const [a, b] = [points[part], points[part + 1]];
  const along = axisAt(tap);
  if (axisOf(node) !== along) return null;
  const across = along === "x" ? "y" : "x";
  const [lo, hi] = ACROSS[along].map((o) =>
    node.ports.find((p) => p.orientation === o)!,
  );
  const shift = {
    [along]: centered ? at[along] - (lo.position[along] + hi.position[along]) / 2 : 0,
    [across]: a[across] - lo.position[across],
  } as xy.XY;
  const [first, second] = b[along] > a[along] ? [lo, hi] : [hi, lo];
  const into = xy.translate(first.position, shift);
  const out = xy.translate(second.position, shift);
  const [min, max] = [Math.min(a[along], b[along]), Math.max(a[along], b[along])];
  if ([into, out].some((p) => p[along] <= min || p[along] >= max)) return null;
  return [
    schematic.setNodePosition({
      key: node.key,
      position: xy.translate(node.position, shift),
    }),
    ...halve(
      tap,
      {
        into,
        head: { node: node.key, param: first.param },
        out,
        tail: { node: node.key, param: second.param },
      },
      { head: tap.pipe.key, tail: id.create() },
    ),
  ];
};

/** NAMESPACE makes each key that convert adds from the point it converts, so two
 * Consoles that convert one schematic at once add the same keys. */
const NAMESPACE = "4b084847-d901-455b-989a-cf621b554615";

/** keyAt returns the key of a part that convert adds at a point, from the pipe the part
 * comes from. A later conversion at the same point then adds new keys. */
const keyAt = (at: schematic.Handle, part: string): string =>
  uuid.fromName(`${at.node}---${at.param}---${part}`, NAMESPACE);

const tubular = (pipe: schematic.Edge): boolean =>
  Edge.tubular(Edge.resolveSpec(pipe.config.variant).draw);

/** byKind puts tubes before signal lines, then orders by key. */
const byKind = (a: schematic.Edge, b: schematic.Edge): number => {
  if (tubular(a) !== tubular(b)) return tubular(a) ? -1 : 1;
  return a.key < b.key ? -1 : a.key > b.key ? 1 : 0;
};

export interface ConvertParams {
  nodes: schematic.Node[];
  edges: schematic.Edge[];
  /** portsOf returns where the handles of a symbol sit now. */
  portsOf: (node: string) => Diagram.Port[];
  /** pathOf returns the path of a pipe from its source to its target that ends at its
   * handles, or undefined when the pipe does not draw. */
  pathOf: (key: string) => xy.XY[] | undefined;
}

/**
 * convert returns the actions that put a tee at each port that more than one drawn pipe
 * holds. The handles of a node at one point are one port, and ports go in the key order
 * of their first handle. At each, tubes go before signal lines, and the first pipe that
 * can hold a tee AWAY out keeps its handle. Its tee joins two more pipes, and each
 * further two get another tee AWAY further along. A handle of a junction first gives
 * its extra pipes the free ports of the junction. A moved pipe keeps its label and its
 * corners as drawn, less those between the handle and its tee. A pipe that loops back
 * to its own symbol stays. Each key the actions add comes from the handle and the pipe
 * it splits or moves, so a second conversion of the same schematic adds the same keys.
 * It returns no actions when no port holds more than one drawn pipe.
 */
export const convert = ({
  nodes,
  edges,
  portsOf,
  pathOf,
}: ConvertParams): schematic.Action[] => {
  const { stub } = Edge.Route.DEFAULT_OPTIONS;
  const nodeOf = new Map(nodes.map((n) => [n.key, n]));
  const pipes = new Map(edges.map((e) => [e.key, e]));
  const paths = new Map<string, xy.XY[]>();
  for (const e of edges) {
    const path = pathOf(e.key);
    if (path != null && e.source.node !== e.target.node) paths.set(e.key, path);
  }
  const junctions: schematic.Node[] = [];

  // meets reports whether the end h of a pipe is at the port of the handle at.
  const meets = (h: schematic.Handle, at: schematic.Handle): boolean =>
    h.node === at.node && port.keysAt(portsOf(at.node), at.param).includes(h.param);

  // endAt returns the end of a pipe at the port of the handle at.
  const endAt = (pipe: schematic.Edge, at: schematic.Handle): schematic.Handle =>
    meets(pipe.source, at) ? pipe.source : pipe.target;

  const pipesAt = (at: schematic.Handle): schematic.Edge[] =>
    [...pipes.values()]
      .filter((e) => paths.has(e.key) && (meets(e.source, at) || meets(e.target, at)))
      .sort(byKind);

  // fromAt returns the path of a pipe from its end at the port of a handle.
  const fromAt = (pipe: schematic.Edge, at: schematic.Handle): xy.XY[] => {
    const path = paths.get(pipe.key)!;
    return meets(pipe.source, at) ? path : path.toReversed();
  };

  // move takes the end of a pipe at the port of a handle onto another handle, whose
  // lines meet at to. It drops the leading corners that behind reports, as they lie
  // behind to.
  const move = (
    pipe: schematic.Edge,
    at: schematic.Handle,
    onto: schematic.Handle,
    to: xy.XY,
    behind: (corner: xy.XY) => boolean,
  ): void => {
    const path = fromAt(pipe, at);
    const corners = Edge.Pen.clean(path).slice(1, -1);
    const first = corners.findIndex((c) => !behind(c));
    const kept = first === -1 ? [] : corners.slice(first);
    const forward = meets(pipe.source, at);
    const drawn = pipe.config.bends.length > 0 || pipe.config.segments.length > 0;
    const key = keyAt(at, pipe.key);
    pipes.delete(pipe.key);
    paths.delete(pipe.key);
    pipes.set(key, {
      ...pipe,
      key,
      source: forward ? onto : pipe.source,
      target: forward ? pipe.target : onto,
      config: {
        ...pipe.config,
        bends: drawn ? (forward ? kept : kept.toReversed()) : [],
        segments: [],
      },
    });
    const next = [to, ...kept, path[path.length - 1]];
    paths.set(key, forward ? next : next.toReversed());
  };

  // spread moves the extra pipes at a port of a junction to the free ports on the side
  // each heads, or any free port. It returns the pipes no port is left for.
  const spread = (
    at: schematic.Handle,
    point: Diagram.Port,
    owner: schematic.Node,
    extra: schematic.Edge[],
  ): schematic.Edge[] => {
    const center = centerOf(owner);
    const used = new Set<string>();
    for (const e of pipes.values())
      for (const h of [e.source, e.target]) if (h.node === at.node) used.add(h.param);
    const free = portsOf(at.node).filter((p) => !used.has(p.param));
    const axis = location.direction(point.orientation);
    const left: schematic.Edge[] = [];
    for (const pipe of extra) {
      const heads = fromAt(pipe, at)
        .map((p) => sideOf(center, axis, p))
        .find((s) => s != null);
      const i = free.findIndex((p) => p.orientation === heads);
      const [onto] = free.splice(Math.max(i, 0), 1);
      if (onto == null) left.push(pipe);
      else
        move(pipe, at, { node: at.node, param: onto.param }, center, (c) =>
          xy.equals(c, center, EPS),
        );
    }
    return left;
  };

  // chain tees the first pipe that can hold a tee AWAY out, and moves the others onto
  // the free ports of its junction, two to a junction.
  const chain = (
    at: schematic.Handle,
    point: Diagram.Port,
    owner: schematic.Node,
    here: schematic.Edge[],
  ): void => {
    let tap: Tap | null = null;
    for (const pipe of here) {
      const points = paths.get(pipe.key)!;
      const from = endAt(pipe, at);
      tap = away({ pipe, points, from, position: point.position, margin: stub });
      if (tap != null) break;
    }
    if (tap == null) return;
    const kept = tap.pipe;
    const rest = here.filter((e) => e !== kept);
    let near = endAt(kept, at);
    while (tap != null && rest.length > 0) {
      const t: Tap = tap;
      const split = t.pipe.key;
      const node = keyAt(at, `junction---${split}`);
      const [toward, beyond] = [
        keyAt(at, `near---${split}`),
        keyAt(at, `far---${split}`),
      ];
      const forward = holds(t.pipe.source, near);
      const keys = {
        node,
        head: forward ? toward : beyond,
        tail: forward ? beyond : toward,
      };
      const pair = rest.splice(0, 2);
      let free = [...ACROSS[axisAt(t) === "x" ? "y" : "x"]];
      const sides = pair.map((pipe) => {
        const heads = fromAt(pipe, at)
          .map((p) => side(t, p))
          .find((s) => s != null);
        const s = heads != null && free.includes(heads) ? heads : free[0];
        free = free.filter((f) => f !== s);
        return s;
      });
      for (const a of tee(t, sides[0], { keys, parent: owner.parent }).actions)
        if (a.type === "set_node") junctions.push(a.setNode.node);
        else if (a.type === "remove_edge") {
          pipes.delete(a.removeEdge.key);
          paths.delete(a.removeEdge.key);
        } else if (a.type === "add_edge") pipes.set(a.addEdge.edge.key, a.addEdge.edge);
      paths.set(keys.head, [...t.points.slice(0, t.part + 1), t.at]);
      paths.set(keys.tail, [t.at, ...t.points.slice(t.part + 1)]);
      const reach = xy.distance(point.position, t.at);
      pair.forEach((pipe, j) =>
        move(
          pipe,
          at,
          { node, param: PORT[sides[j]] },
          t.at,
          (c) => side(t, c) == null || xy.distance(point.position, c) <= reach,
        ),
      );
      const far = pipes.get(beyond)!;
      near = far.source.node === node ? far.source : far.target;
      const points = paths.get(beyond)!;
      tap = away({ pipe: far, points, from: near, position: t.at, margin: stub });
    }
  };

  const counts = new Map<string, { at: schematic.Handle; count: number }>();
  for (const e of edges) {
    if (!paths.has(e.key)) continue;
    for (const at of [e.source, e.target]) {
      const [first] = port.keysAt(portsOf(at.node), at.param);
      const name = `${at.node}\u0000${first}`;
      const c = counts.get(name) ?? { at, count: 0 };
      c.count++;
      counts.set(name, c);
    }
  }
  const shared = [...counts]
    .filter(([, { count }]) => count > 1)
    .sort(([a], [b]) => (a < b ? -1 : 1))
    .map(([, { at }]) => at);
  for (const at of shared) {
    const owner = nodeOf.get(at.node);
    const point = portsOf(at.node).find((p) => p.param === at.param);
    const [first, ...extra] = pipesAt(at);
    if (owner == null || point == null || extra.length === 0) continue;
    const left =
      Node.routingOf(owner.config) === "center"
        ? spread(at, point, owner, extra)
        : extra;
    if (left.length > 0) chain(at, point, owner, [first, ...left]);
  }

  const before = new Map(edges.map((e) => [e.key, e]));
  return [
    ...junctions.map((node) => schematic.setNode({ node })),
    ...edges
      .filter((e) => pipes.get(e.key) !== e)
      .map((e) => schematic.removeEdge({ key: e.key })),
    ...[...pipes.values()]
      .filter((e) => before.get(e.key) !== e)
      .map((edge) => schematic.addEdge({ edge })),
  ];
};

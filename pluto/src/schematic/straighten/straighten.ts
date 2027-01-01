// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { box, map, unique, xy } from "@synnaxlabs/x";

import { Edge } from "@/schematic/edge";
import { Group } from "@/schematic/group";
import { Node } from "@/schematic/node";
import { rect } from "@/schematic/rect";
import { Diagram } from "@/vis/diagram";

/** REACH is the widest step in a line that straightening removes. */
const REACH = 2 * Diagram.snap.GRID;

/** SPACE is the least space between two lines that still reads as two lines. */
const SPACE = 2;

/** LEVEL is the widest offset at which a part still counts as running along an axis. */
const LEVEL = 1;

export interface ActionsParams {
  /** doc is the schematic as it is now. */
  doc: schematic.Schematic;
  /** keys is the selection. */
  keys: readonly string[];
  /** endpointOf returns the port of a symbol, where it sits on the canvas, or null when
   * the symbol draws no such port. */
  endpointOf: (handle: schematic.Handle) => Diagram.EdgeEndpoint | null;
  /** lines are the lines as they draw now. */
  lines: readonly Edge.Lines.Line[];
  /** bodies are the symbols that the lines were laid out around. */
  bodies: ReadonlyMap<string, Edge.Lines.Body>;
}

type Shifts = ReadonlyMap<string, xy.XY>;

const isSolid = ({ routing }: Edge.Lines.Body): boolean => Edge.Lines.solid(routing);

const partsOf = (points: xy.XY[]): [xy.XY, xy.XY][] =>
  points.slice(1).map((p, i) => [points[i], p]);

const runsThrough = (points: xy.XY[], b: box.Box): boolean =>
  partsOf(points).some(([p, q]) => Edge.Pen.through(p, q, b));

// shiftsOf returns how far each node moves to line up the ports of the lines. A group
// moves as one, except to straighten a line inside it. A line that would then run
// through a symbol that it passes now stays bent.
const shiftsOf = (
  { doc, keys, endpointOf, lines, bodies }: ActionsParams,
  edges: readonly schematic.Edge[],
  parentOf: Map<string, string>,
  pinned: ReadonlySet<string>,
): Shifts => {
  const shifts = new Map<string, xy.XY>();
  const shiftOf = (node: string): xy.XY => shifts.get(node) ?? xy.ZERO;
  const drawn = new Map(lines.map((l) => [l.key, l.points]));
  const straightenable = new Set(edges.map((e) => e.key));
  const depthOf = (group: string | null): number =>
    group == null ? -1 : Node.GroupBox.depthOf(group, parentOf);
  // The lines inside a group come first. The group then moves whole, which keeps them
  // straight. Null stands for the lines in no group.
  const groups = unique.unique(edges.map((e) => Group.ownerOf(e, parentOf)));
  groups.sort((a, b) => depthOf(b) - depthOf(a));

  const laidOut = new Set(
    doc.nodes.filter((n) => Node.GroupBox.isLaidOut(n.config)).map((n) => n.key),
  );
  for (const group of groups) {
    // A group with a layout places its own parts.
    if (group != null && laidOut.has(group)) continue;
    // Inside a group, its direct members move, and all that is outside it stays.
    const isWithin = (node: string): boolean =>
      group == null || Group.isInside(node, group, parentOf);
    const moverOf = (node: string): string => Group.itemOf(node, group, parentOf);
    const fixed = new Set(pinned);
    for (const { key } of doc.nodes) if (!isWithin(key)) fixed.add(moverOf(key));
    const degree = new Map<string, number>();
    for (const { source, target } of doc.edges)
      for (const { node } of [source, target]) map.increment(degree, moverOf(node));
    const endOf = (handle: schematic.Handle): Diagram.LineEnd | null => {
      const { node } = handle;
      const port = endpointOf(handle);
      const body = bodies.get(node);
      if (port == null || body == null) return null;
      const mover = moverOf(node);
      return {
        mover,
        grouped: mover !== node,
        box: box.translate(body.box, shiftOf(node)),
        position: xy.translate(port.position, shiftOf(node)),
        side: port.orientation,
      };
    };
    const ended = doc.edges.flatMap((edge) => {
      // A line that is all outside the group has no end that can move.
      if (!isWithin(edge.source.node) && !isWithin(edge.target.node)) return [];
      const source = endOf(edge.source);
      const target = endOf(edge.target);
      return source == null || target == null ? [] : [{ edge, source, target }];
    });
    const selected = new Set(keys.filter((k) => !pinned.has(k)).map(moverOf));
    const candidates = new Set(
      ended.filter(
        ({ edge }) =>
          straightenable.has(edge.key) && Group.ownerOf(edge, parentOf) === group,
      ),
    );
    let moves: Map<string, xy.XY>;
    // Each pass drops at least one line, so the loop ends.
    while (true) {
      moves = Diagram.straightenLines({
        lines: [...candidates],
        others: ended.filter((l) => !candidates.has(l)),
        selected,
        fixed,
        degree,
      });
      if (moves.size === 0) break;
      const moveOf = (mover: string): xy.XY => moves.get(mover) ?? xy.ZERO;
      const symbols = [...bodies.values()].filter(isSolid).map((b) => {
        const by = xy.translate(shiftOf(b.key), moveOf(moverOf(b.key)));
        const after = box.translate(b.box, by);
        return { key: b.key, before: b.box, after, area: rect.construct(after) };
      });
      const blocked = [...candidates].filter(({ edge, source, target }) => {
        if (!moves.has(source.mover) && !moves.has(target.mover)) return false;
        const from = xy.translate(source.position, moveOf(source.mover));
        const to = xy.translate(target.position, moveOf(target.mover));
        if (Math.min(Math.abs(from.x - to.x), Math.abs(from.y - to.y)) > LEVEL)
          return false;
        const run = rect.bounds([from, to]);
        return symbols.some(
          ({ key, before, after, area }) =>
            rect.overlaps(run, area) &&
            key !== edge.source.node &&
            key !== edge.target.node &&
            Edge.Pen.through(from, to, after) &&
            !runsThrough(drawn.get(edge.key) ?? [], before),
        );
      });
      if (blocked.length === 0) break;
      for (const line of blocked) candidates.delete(line);
    }
    for (const { key } of doc.nodes) {
      const by = moves.get(moverOf(key));
      if (by != null) shifts.set(key, xy.translate(shiftOf(key), by));
    }
  }
  return shifts;
};

// dragEnds moves the ends of a path with their symbols. The part at each end keeps its
// direction, so it moves sideways whole and stretches along itself. A path with no
// corner moves only when both of its symbols move the same way.
const dragEnds = (points: xy.XY[], source: xy.XY, target: xy.XY): xy.XY[] => {
  if (points.length < 3)
    return xy.equals(source, target, LEVEL)
      ? points.map((p) => xy.translate(p, source))
      : points;
  const next = [...points];
  const move = (end: number, inner: number, by: xy.XY): void => {
    const n = xy.normal(xy.sub(points[inner], points[end]));
    next[end] = xy.translate(next[end], by);
    next[inner] = xy.translate(next[inner], xy.scale(n, xy.dot(by, n)));
  };
  move(0, 1, source);
  move(points.length - 1, points.length - 2, target);
  return next;
};

const grow = (b: box.Box, by: number): box.Box =>
  box.construct(
    { x: box.left(b) - by, y: box.top(b) - by },
    { width: box.width(b) + 2 * by, height: box.height(b) + 2 * by },
  );

const spanOf = (a: number, b: number): [number, number] => [
  Math.min(a, b),
  Math.max(a, b),
];

// alongside returns how far two paths run side by side, closer than gap from center to
// center.
const alongside = (a: xy.XY[], b: xy.XY[], gap: number): number => {
  let length = 0;
  for (const [p, q] of partsOf(a))
    for (const [r, s] of partsOf(b))
      for (const dir of ["x", "y"] as const) {
        const across = dir === "x" ? "y" : "x";
        if (
          Math.abs(p[across] - q[across]) > LEVEL ||
          Math.abs(r[across] - s[across]) > LEVEL
        )
          continue;
        if (Math.abs(p[across] - r[across]) >= gap) continue;
        const [lo, hi] = spanOf(p[dir], q[dir]);
        const [from, to] = spanOf(r[dir], s[dir]);
        length += Math.max(0, Math.min(hi, to) - Math.max(lo, from));
      }
  return length;
};

/** Clear is the space that a path keeps, past its own width for a line. */
interface Clear {
  /** symbol is the space to the center of the path from a symbol or a label. */
  symbol: number;
  /** line is the space between the sides of the path and another line. */
  line: number;
}

/**
 * Straightens each selected line and each line joined to a selected symbol, except
 * those inside a selected group. First, it moves symbols so that ports which face each
 * other line up. Then it removes the small steps left in each line. A line keeps a step
 * that takes it around a symbol, a label, or another line. A locked symbol does not
 * move.
 * @returns the actions, or none when no line can get straighter.
 */
export const actions = (params: ActionsParams): schematic.Action[] => {
  const { doc, keys, lines, bodies } = params;
  const parentOf = Group.buildParentOf(doc.nodes);
  const pinned = Group.pinnedOf(doc.nodes, doc.edges);
  const edges = Group.straightenableOf(keys, doc.edges, parentOf, pinned);
  const shifts = shiftsOf(params, edges, parentOf, pinned);
  const shiftOf = (node: string): xy.XY => shifts.get(node) ?? xy.ZERO;

  const { stub, margin, gap } = Edge.Route.DEFAULT_OPTIONS;
  const linesByKey = new Map(lines.map((l) => [l.key, l]));
  // Each line as it runs once the symbols have moved.
  const paths = new Map(lines.map((l) => [l.key, l.points]));
  for (const { key, source, target } of doc.edges) {
    const points = paths.get(key);
    if (points == null) continue;
    paths.set(key, dragEnds(points, shiftOf(source.node), shiftOf(target.node)));
  }
  const obstacles = [...bodies.values()].filter(isSolid).flatMap((b) =>
    [{ box: b.box, drawing: true }, ...b.keepouts].map(({ box: at, drawing }) => {
      const moved = box.translate(at, shiftOf(b.key));
      return { node: b.key, drawing, box: moved, area: rect.construct(moved) };
    }),
  );

  const reshaped = edges.flatMap((edge) => {
    const { config } = edge;
    const line = linesByKey.get(edge.key);
    const from = paths.get(edge.key);
    if (line == null || from == null || !("bends" in config)) return [];
    const area = rect.bounds(from, REACH + margin + line.width);
    // A line runs into the drawing of its own symbols, but not over their labels.
    const near = obstacles.filter(
      (o) =>
        rect.overlaps(o.area, area) &&
        (!o.drawing || (o.node !== edge.source.node && o.node !== edge.target.node)),
    );
    const beside = lines.flatMap(({ key, width }) => {
      const points = paths.get(key) ?? [];
      return key !== edge.key && rect.overlaps(rect.bounds(points, width), area)
        ? [{ points, width }]
        : [];
    });
    // meets returns whether a path comes too close to a symbol, a label, or another
    // line where the path before does not. Beside a line, a stub more is still fine.
    const meets = (points: xy.XY[], clear: Clear, before: xy.XY[] = []): boolean =>
      near.some((o) => {
        const b = grow(o.box, clear.symbol);
        return runsThrough(points, b) && !runsThrough(before, b);
      }) ||
      beside.some((o) => {
        const apart = clear.line + (o.width + line.width) / 2;
        return (
          alongside(points, o.points, apart) > alongside(before, o.points, apart) + stub
        );
      });
    const next = Edge.Pen.straighten(from, {
      reach: REACH,
      stub,
      accept: (points) => !meets(points, { symbol: line.width / 2, line: SPACE }, from),
    });
    if (next.length >= line.points.length) return [];
    paths.set(edge.key, next);
    let bends = next.slice(1, -1);
    // The router draws a straight line itself, unless something sits so close that it
    // would step aside. A corner on the line then holds it straight.
    if (bends.length === 0 && meets(next, { symbol: margin + 2, line: gap }))
      bends = [xy.scale(xy.translate(next[0], next[1]), 0.5)];
    return schematic.setChanged({
      key: edge.key,
      base: config,
      next: { ...config, bends, segments: [] },
    });
  });

  const positions = doc.nodes.flatMap(({ key, position }) => {
    const shift = shifts.get(key);
    if (shift == null) return [];
    return [
      schematic.setNodePosition({ key, position: xy.translate(position, shift) }),
    ];
  });
  return [...positions, ...reshaped];
};

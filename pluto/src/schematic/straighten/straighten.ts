// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { box, location, map, unique, xy } from "@synnaxlabs/x";

import { Edge } from "@/schematic/edge";
import { Group } from "@/schematic/group";
import { Diagram } from "@/vis/diagram";

/** REACH is the widest step in a line that straightening removes: two grid steps. */
const REACH = 12;

/** SPACE is the least space between two lines that still reads as two lines. */
const SPACE = 2;

export interface ActionsParams {
  /** doc is the schematic as it is now. */
  doc: schematic.Schematic;
  /** keys is the selection. */
  keys: readonly string[];
  /** portsOf returns the ports of a symbol, where they sit on the canvas. */
  portsOf: (key: string) => Diagram.Port[];
  /** boxOf returns the box that a symbol draws in. */
  boxOf: (key: string) => box.Box;
  /** lines are the lines as they draw now. */
  lines: readonly Edge.Lines.Line[];
  /** bodies are the symbols that the lines were laid out around. */
  bodies: ReadonlyMap<string, Edge.Lines.Body>;
}

type Shifts = ReadonlyMap<string, xy.XY>;

const isRoutedAround = ({ routing }: Edge.Lines.Body): boolean =>
  routing === "around" || routing === "under";

const partsOf = (points: xy.XY[]): [xy.XY, xy.XY][] =>
  points.slice(1).map((p, i) => [points[i], p]);

// meetOf returns where a line meets a symbol. A line runs on to the center of a tee, so
// a neighbor that overlaps the tee's port still faces it.
const meetOf = (
  { position, orientation }: Diagram.Port,
  body: Edge.Lines.Body | undefined,
): xy.XY => {
  if (body?.routing !== "center") return position;
  const along = location.direction(orientation);
  return { ...position, [along]: box.center(body.box)[along] };
};

// holdersOf returns a key and the groups that hold it, from the inside out.
const holdersOf = (parentOf: Map<string, string>, key: string): string[] => {
  const holders = [key];
  for (let p = parentOf.get(key); p != null; p = parentOf.get(p)) holders.push(p);
  return holders;
};

// shiftsOf returns how far each node moves to line up the ports of the lines. A group
// moves as one, except to straighten a line inside it. A line that would then run
// through a symbol that it passes now stays bent.
const shiftsOf = (
  { doc, keys, portsOf, boxOf, lines, bodies }: ActionsParams,
  edges: readonly schematic.Edge[],
  parentOf: Map<string, string>,
  pinned: ReadonlySet<string>,
): Shifts => {
  const shifts = new Map<string, xy.XY>();
  const shiftOf = (node: string): xy.XY => shifts.get(node) ?? xy.ZERO;
  const drawn = new Map(lines.map((l) => [l.key, partsOf(l.points)]));
  const passes = (key: string, b: box.Box): boolean =>
    !drawn.get(key)?.some(([p, q]) => Edge.Pen.through(p, q, b));
  const groupOf = ({ source, target }: schematic.Edge): string | undefined => {
    const holders = holdersOf(parentOf, target.node).slice(1);
    return holdersOf(parentOf, source.node)
      .slice(1)
      .find((g) => holders.includes(g));
  };
  const depthOf = (group: string | undefined): number =>
    group == null ? 0 : holdersOf(parentOf, group).length;
  const groups = unique.unique(edges.map(groupOf));
  groups.sort((a, b) => depthOf(a) - depthOf(b));

  for (const group of groups) {
    // Inside a group, its direct members move, and all that is outside it stays.
    const moverOf = (node: string): string => {
      const holders = holdersOf(parentOf, node);
      return (
        holders.find((h) => parentOf.get(h) === group) ?? holders[holders.length - 1]
      );
    };
    const isInside = (node: string): boolean =>
      group == null || holdersOf(parentOf, node).slice(1).includes(group);
    const fixed = new Set(pinned);
    for (const { key } of doc.nodes) if (!isInside(key)) fixed.add(moverOf(key));
    const degree = new Map<string, number>();
    for (const { source, target } of doc.edges)
      for (const { node } of [source, target]) map.increment(degree, moverOf(node));
    const endOf = ({ node, param }: schematic.Handle): Diagram.LineEnd | null => {
      const port = portsOf(node).find((p) => p.param === param);
      if (port == null) return null;
      const mover = moverOf(node);
      return {
        mover,
        grouped: mover !== node,
        box: box.translate(boxOf(node), shiftOf(node)),
        position: xy.translate(meetOf(port, bodies.get(node)), shiftOf(node)),
        side: port.orientation,
      };
    };
    const ended = doc.edges.flatMap((edge) => {
      const source = endOf(edge.source);
      const target = endOf(edge.target);
      return source == null || target == null ? [] : [{ edge, source, target }];
    });
    const selected = new Set(keys.filter((k) => !pinned.has(k)).map(moverOf));
    let candidates = ended.filter(
      ({ edge }) => edges.includes(edge) && groupOf(edge) === group,
    );
    let moves: Map<string, xy.XY>;
    // Each pass drops at least one line, so the loop ends.
    while (true) {
      moves = Diagram.straightenLines({
        lines: candidates,
        others: ended.filter((l) => !candidates.includes(l)),
        selected,
        fixed,
        degree,
      });
      const moveOf = (mover: string): xy.XY => moves.get(mover) ?? xy.ZERO;
      const isClear = ({ edge, source, target }: (typeof candidates)[number]) => {
        if (!moves.has(source.mover) && !moves.has(target.mover)) return true;
        const from = xy.translate(source.position, moveOf(source.mover));
        const to = xy.translate(target.position, moveOf(target.mover));
        if (Math.min(Math.abs(from.x - to.x), Math.abs(from.y - to.y)) > 1) return true;
        return ![...bodies.values()].some((b) => {
          if (!isRoutedAround(b)) return false;
          if (b.key === edge.source.node || b.key === edge.target.node) return false;
          const by = xy.translate(shiftOf(b.key), moveOf(moverOf(b.key)));
          return (
            Edge.Pen.through(from, to, box.translate(b.box, by)) &&
            passes(edge.key, b.box)
          );
        });
      };
      const clear = candidates.filter(isClear);
      if (clear.length === candidates.length) break;
      candidates = clear;
    }
    for (const { key } of doc.nodes) {
      const by = moves.get(moverOf(key));
      if (by != null) shifts.set(key, xy.translate(shiftOf(key), by));
    }
  }
  return shifts;
};

// carry moves the ends of a path with their symbols. The part at each end keeps its
// direction, so it moves sideways whole and stretches along itself.
const carry = (points: xy.XY[], source: xy.XY, target: xy.XY): xy.XY[] => {
  if (points.length < 3) return points;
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
        if (Math.abs(p[across] - q[across]) > 1 || Math.abs(r[across] - s[across]) > 1)
          continue;
        if (Math.abs(p[across] - r[across]) >= gap) continue;
        const [lo, hi] = spanOf(p[dir], q[dir]);
        const [from, to] = spanOf(r[dir], s[dir]);
        length += Math.max(0, Math.min(hi, to) - Math.max(lo, from));
      }
  return length;
};

// Obstacle returns whether a path comes closer to a symbol, a label, or another line
// than the clear space for that kind of obstacle, for more than a stub longer than the
// path before does.
interface Obstacle {
  kind: "body" | "line";
  meets: (points: xy.XY[], clear: number, before?: xy.XY[]) => boolean;
}

/**
 * Straightens each selected line and each line that leaves the selection. First, it
 * moves symbols so that ports which face each other line up. Then it removes the small
 * steps left in each line. A line keeps a step that takes it around a symbol, a label,
 * or another line. A locked symbol does not move.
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
  const paths = new Map(lines.map((l) => [l.key, l.points]));
  const obstacles = (edge: schematic.Edge, width: number): Obstacle[] => [
    ...[...bodies.values()].flatMap((b): Obstacle[] => {
      if (!isRoutedAround(b)) return [];
      const own = b.key === edge.source.node || b.key === edge.target.node;
      const boxes = b.keepouts.filter((k) => !own || !k.drawing).map((k) => k.box);
      if (!own) boxes.push(b.box);
      const at = boxes.map((x) => box.translate(x, shiftOf(b.key)));
      return [
        {
          kind: "body",
          meets: (points, clear, before) => {
            const through = (path: xy.XY[]): boolean =>
              at.some((x) =>
                partsOf(path).some(([p, q]) => Edge.Pen.through(p, q, grow(x, clear))),
              );
            return through(points) && (before == null || !through(before));
          },
        },
      ];
    }),
    ...lines.flatMap((l): Obstacle[] =>
      l.key === edge.key
        ? []
        : [
            {
              kind: "line",
              meets: (points, clear, before = []) => {
                const other = paths.get(l.key) ?? [];
                const gap = clear + (l.width + width) / 2;
                return (
                  alongside(points, other, gap) > alongside(before, other, gap) + stub
                );
              },
            },
          ],
    ),
  ];

  const reshaped = edges.flatMap((edge) => {
    const { config } = edge;
    const line = lines.find((l) => l.key === edge.key);
    if (line == null || !("bends" in config)) return [];
    const from = carry(
      line.points,
      shiftOf(edge.source.node),
      shiftOf(edge.target.node),
    );
    const near = obstacles(edge, line.width);
    const meets = (
      points: xy.XY[],
      clear: Record<Obstacle["kind"], number>,
      before?: xy.XY[],
    ): boolean => near.some((o) => o.meets(points, clear[o.kind], before));
    const next = Edge.Pen.straighten(from, {
      reach: REACH,
      stub,
      accept: (points) => !meets(points, { body: line.width / 2, line: SPACE }, from),
    });
    if (next.length >= line.points.length) return [];
    paths.set(edge.key, next);
    let bends = next.slice(1, -1);
    // The router draws a straight line itself, unless something sits so close that it
    // would step aside. A corner on the line then holds it straight.
    const crowded = meets(next, { body: margin + 2, line: gap });
    if (bends.length === 0 && crowded)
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

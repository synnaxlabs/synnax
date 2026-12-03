// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { box, direction, location, xy } from "@synnaxlabs/x";

import type { ElementConfig } from "@/schematic/element";
import { Group } from "@/schematic/group";
import { Node } from "@/schematic/node";
import { Diagram } from "@/vis/diagram";

/** A connection point of a symbol and where it sits on the canvas. */
export interface Port {
  key: string;
  at: xy.XY;
}

/**
 * Maps each port to the port that sits where it was once the symbol flips across
 * center along dir. A port with no other port within reach of that spot is left out.
 */
export const ports = (
  all: readonly Port[],
  center: xy.XY,
  dir: direction.Direction,
  reach: number,
): Map<string, string> => {
  const out = new Map<string, string>();
  for (const p of all) {
    const spot = xy.set(p.at, dir, 2 * center[dir] - p.at[dir]);
    let best: Port | null = null;
    let bestDistance = reach;
    for (const q of all) {
      const d = xy.distance(q.at, spot);
      if (d > bestDistance) continue;
      best = q;
      bestDistance = d;
    }
    if (best != null && best.key !== p.key) out.set(p.key, best.key);
  }
  return out;
};

/** @returns whether a flip draws the node that the config belongs to mirrored. */
export const appliesTo = (config: ElementConfig): boolean =>
  Node.isConfig(config) && config.variant === "symbol" && !Node.isJunction(config);

/** Where a node draws on the canvas, and where its ports sit. */
export interface Drawn {
  box: box.Box;
  ports: Port[];
}

export interface ActionsParams {
  /** doc is the schematic as it is now. */
  doc: schematic.Schematic;
  /** keys is the selection. */
  keys: readonly string[];
  /** dir is "x" to flip across the vertical axis, and "y" across the horizontal one. */
  dir: direction.Direction;
  drawnOf: (key: string) => Drawn;
}

// flip draws the symbol mirrored, or back the right way, and turns it so that the flip
// is along dir on the canvas.
const flip = (
  config: schematic.SymbolNodeConfig,
  dir: direction.Direction,
): schematic.SymbolNodeConfig => ({
  ...config,
  mirrored: !config.mirrored,
  orientation:
    direction.construct(config.orientation) === dir
      ? config.orientation
      : location.swap(config.orientation),
});

// lineActions moves each line of a symbol flipped in place to the port that now sits
// where its old port was, so the lines stay where they are.
const lineActions = (
  edges: readonly schematic.Edge[],
  key: string,
  dir: direction.Direction,
  { box: b, ports: all }: Drawn,
): schematic.Action[] => {
  const reach = Math.min(box.width(b), box.height(b)) / 4;
  const moves = ports(all, box.center(b), dir, reach);
  return edges.flatMap((e) => {
    const s = e.source.node === key ? moves.get(e.source.param) : undefined;
    const t = e.target.node === key ? moves.get(e.target.param) : undefined;
    if (s == null && t == null) return [];
    const source = s == null ? e.source : { ...e.source, param: s };
    const target = t == null ? e.target : { ...e.target, param: t };
    return [
      schematic.removeEdge({ key: e.key }),
      schematic.addEdge({ edge: { ...e, source, target } }),
    ];
  });
};

const depthOf = (key: string, parentOf: Map<string, string>): number => {
  let depth = 0;
  for (let p = parentOf.get(key); p != null; p = parentOf.get(p)) depth++;
  return depth;
};

interface PositionParams {
  nodes: readonly schematic.Node[];
  moved: readonly schematic.Node[];
  boxes: readonly schematic.Node[];
  parentOf: Map<string, string>;
  dir: direction.Direction;
  drawnOf: (key: string) => Drawn;
}

// positionActions mirrors the moved nodes across the center of their bounds, and moves
// each group box so that it keeps its place around its members. Every other member of
// a moved group box gets its own position, so the group's move does not carry it.
const positionActions = ({
  nodes,
  moved,
  boxes,
  parentOf,
  dir,
  drawnOf,
}: PositionParams): schematic.Action[] => {
  const rectOf = (key: string): box.Box => drawnOf(key).box;
  const next = new Map<string, box.Box>(
    Diagram.flipNodesAcrossCenter(
      moved.map((n) => new Diagram.NodeLayout(n.key, rectOf(n.key), [])),
      dir,
    ).map((l) => [l.key, l.box]),
  );
  const children = Group.childrenOf(parentOf);
  // Inner boxes go first, since an outer box fits around them.
  const sorted = [...boxes].sort(
    (a, b) => depthOf(b.key, parentOf) - depthOf(a.key, parentOf),
  );
  for (const g of sorted) {
    const members = children.get(g.key) ?? [];
    if (members.length === 0) continue;
    const before = box.bound(members.map(rectOf));
    const after = box.bound(members.map((m) => next.get(m) ?? rectOf(m)));
    const shift = xy.sub(box.topLeft(after), box.topLeft(before));
    next.set(g.key, box.translate(rectOf(g.key), shift));
  }
  const carried = new Set(Group.withMembers([...next.keys()], parentOf));
  return nodes.flatMap((n) => {
    if (!carried.has(n.key)) return [];
    const to = next.get(n.key);
    const shift =
      to == null ? xy.ZERO : xy.sub(box.topLeft(to), box.topLeft(rectOf(n.key)));
    return [
      schematic.setNodePosition({
        key: n.key,
        position: xy.translate(n.position, shift),
      }),
    ];
  });
};

/**
 * Flips the selection along dir. Each symbol draws mirrored and turns so the flip is
 * along dir on the canvas. One symbol flips in place, and its lines move to the ports
 * that now sit where their old ports were. Two or more symbols also trade places across
 * the center of the selection, and each group box moves to stay around its members. A
 * locked symbol and the members of a locked group do not flip.
 * @returns the actions, or none when the selection holds no symbol that a flip draws
 * mirrored.
 */
export const actions = ({
  doc,
  keys,
  dir,
  drawnOf,
}: ActionsParams): schematic.Action[] => {
  const byKey = new Map(doc.nodes.map((n) => [n.key, n]));
  const parentOf = Group.buildParentOf(doc.nodes);
  const locked = Group.lockedOf(doc.nodes);
  const selected = Group.withMembers(
    keys.filter((k) => byKey.has(k)),
    parentOf,
  );
  const shielded = Group.shielded(selected, parentOf, locked);
  const free = selected.flatMap((k) => {
    const n = byKey.get(k);
    return n == null || locked.has(k) || shielded.has(k) ? [] : [n];
  });
  const turns = free.flatMap((n) =>
    n.config.variant === "symbol" && appliesTo(n.config)
      ? schematic.setChanged({ key: n.key, base: n.config, next: flip(n.config, dir) })
      : [],
  );
  if (turns.length === 0) return [];
  const isBox = (n: schematic.Node): boolean =>
    n.config.variant === Node.GroupBox.VARIANT;
  const moved = free.filter((n) => !isBox(n));
  if (moved.length === 1) {
    const [only] = moved;
    return [...turns, ...lineActions(doc.edges, only.key, dir, drawnOf(only.key))];
  }
  return [
    ...turns,
    ...positionActions({
      nodes: doc.nodes,
      moved,
      boxes: free.filter(isBox),
      parentOf,
      dir,
      drawnOf,
    }),
  ];
};

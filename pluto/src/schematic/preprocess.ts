// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { xy } from "@synnaxlabs/x";

import { Assembly } from "@/schematic/assembly";
import { Edge } from "@/schematic/edge";
import { inheritedColor } from "@/schematic/element";
import { Group } from "@/schematic/group";
import { Node } from "@/schematic/node";
import { Order } from "@/schematic/order";
import { tee } from "@/schematic/tee";

// A drag ends with a frame that moves nothing. Kept, it records an undo step of its
// own, so one undo takes back nothing.
const dropStillMoves = (
  current: schematic.Schematic,
  actions: schematic.Action[],
): schematic.Action[] => {
  const at = new Map(current.nodes.map((n) => [n.key, n.position]));
  return actions.filter((a) => {
    if (a.type !== "set_node_position") return true;
    const prev = at.get(a.setNodePosition.key);
    return prev == null || !xy.equals(prev, a.setNodePosition.position);
  });
};

const SHAPE_FIELDS = ["bends", "segments"];

// Returns the keys of the edges whose path the batch sets itself.
const reshapedOf = (actions: schematic.Action[]): Set<string> =>
  new Set(
    actions.flatMap((a) => {
      if (a.type !== "set") return [];
      const [root, key, , field] = a.set.path;
      const sets = field == null || SHAPE_FIELDS.includes(field);
      return root === "edges" && sets ? [key] : [];
    }),
  );

// An edge that the batch reshapes already has its final path, so it keeps it.
const augmentWithEdgePaths = (
  current: schematic.Schematic,
  actions: schematic.Action[],
): schematic.Action[] => {
  const at = new Map(current.nodes.map((n) => [n.key, n.position]));
  const deltas = new Map<string, xy.XY>();
  for (const action of actions) {
    if (action.type !== "set_node_position") continue;
    const { key, position } = action.setNodePosition;
    const prev = at.get(key);
    if (prev != null) deltas.set(key, xy.sub(position, prev));
  }
  if (deltas.size === 0) return actions;
  const next = new Map<string, Partial<schematic.EdgeConfig>>();
  const patch = (key: string, p: Partial<schematic.EdgeConfig>): void => {
    next.set(key, { ...next.get(key), ...p });
  };
  for (const { key, segments } of Edge.connector.carry(current.edges, deltas))
    patch(key, { segments });
  for (const { key, bends } of Edge.Pen.carry(current.edges, deltas))
    patch(key, { bends });
  const edgeByKey = new Map(current.edges.map((e) => [e.key, e]));
  const reshaped = reshapedOf(actions);
  const extra = [...next].flatMap(([key, p]) => {
    const existing = edgeByKey.get(key)?.config;
    if (existing == null || reshaped.has(key)) return [];
    return schematic.setChanged({ key, base: existing, next: { ...existing, ...p } });
  });
  return [...actions, ...extra];
};

// An edge added in this batch whose config names no stroke takes its source symbol's
// stroke, so a pipe drawn out of a colored symbol matches it. A pipe that the document
// already holds is not new, so it keeps its own stroke when a flip or a split adds it
// again.
const inheritEdgeColor = (
  current: schematic.Schematic,
  actions: schematic.Action[],
): schematic.Action[] => {
  if (!actions.some((a) => a.type === "add_edge")) return actions;
  const nodeByKey = new Map(current.nodes.map((n) => [n.key, n]));
  const held = new Set(current.edges.map((e) => e.key));
  return actions.map((a) => {
    if (a.type !== "add_edge") return a;
    const { edge } = a.addEdge;
    if (edge.config.strokeColor != null || held.has(edge.key)) return a;
    const strokeColor = inheritedColor(nodeByKey.get(edge.source.node)?.config);
    if (strokeColor == null) return a;
    return schematic.addEdge({
      edge: { ...edge, config: { ...edge.config, strokeColor } },
    });
  });
};

/** Params are what the preprocess of a batch reads of the canvas. */
export interface Params extends Pick<Group.LayOutParams, "drawnOf" | "held"> {}

/**
 * createPreprocess returns a function that rewrites a batch of actions on the schematic
 * before it applies. Group moves and assembly resizes come first, then the layouts of
 * groups, and edge paths follow them, so every moved part gets an update. Heal follows
 * the paths so it sees every pipe the batch removes. Still moves drop after the
 * layouts, which a still move asks for, so a member that the batch holds in place stays
 * there. Box refits run after heal, so they see each junction that heal removes, and a
 * still frame refits nothing. A nozzle leaves with its pipe last, once heal has settled
 * which pipes stay.
 */
export const createPreprocess =
  ({ drawnOf, held }: Params) =>
  (current: schematic.Schematic, actions: schematic.Action[]): schematic.Action[] => {
    const stacked = Order.stackNew(current, actions);
    const moved = Group.fanOutMoves(current, stacked);
    const fitted = Assembly.reflow(current, moved);
    const placed = Group.layOut({ current, actions: fitted, drawnOf, held });
    const paths = augmentWithEdgePaths(current, dropStillMoves(current, placed));
    const healed = tee.heal(current, inheritEdgeColor(current, paths));
    const refits = Group.refitBoxes(current, healed).slice(healed.length);
    const boxes = augmentWithEdgePaths(current, refits);
    return Node.Tank.release(current, [...healed, ...boxes]);
  };

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { box, type dimensions, map, patch, xy } from "@synnaxlabs/x";

import type { Keepout } from "@/schematic/keepout";
import { Node } from "@/schematic/node";

const {
  ancestorsOf,
  cornerOf,
  depthOf,
  fitsNames,
  frameOf,
  isConfig,
  isContainer,
  isLaidOut,
  paddingOf,
  partBox,
  slotsOf,
  inOrder,
  withMoving,
} = Node.GroupBox;

/** Drawn is what the canvas draws of a node now. */
export interface Drawn extends Keepout.Extent {
  /** size is the size of the box of the node. */
  size: dimensions.Dimensions;
}

/** DrawnOf returns what the canvas draws of a node, or null when it draws none. */
export interface DrawnOf {
  (key: string): Drawn | null;
}

const NONE: ReadonlySet<string> = new Set();

/** Boxes finds the boxes that the nodes and the groups draw in, at their places. */
class Boxes {
  readonly nodes: ReadonlyMap<string, schematic.Node>;
  readonly parentOf: ReadonlyMap<string, string>;
  readonly children = new Map<string, string[]>();
  /** at holds the place of each node. */
  readonly at = new Map<string, xy.XY>();
  /** held are the nodes that a person drags. */
  readonly held: ReadonlySet<string>;
  private readonly drawnOf: DrawnOf;

  constructor(
    nodes: readonly schematic.Node[],
    drawnOf: DrawnOf,
    held: ReadonlySet<string> = NONE,
  ) {
    this.nodes = new Map(nodes.map((n) => [n.key, n]));
    this.drawnOf = drawnOf;
    this.held = held;
    const parentOf = new Map<string, string>();
    for (const { key, position, parent } of nodes) {
      this.at.set(key, position);
      if (parent == null) continue;
      parentOf.set(key, parent);
      map.getOrInsert(this.children, parent, () => []).push(key);
    }
    this.parentOf = parentOf;
  }

  /** of returns the box that a node draws in, or null when the canvas does not draw all
   * of it. */
  of(key: string, { laidOut = false, names = true } = {}): box.Box | null {
    const node = this.nodes.get(key);
    const position = this.at.get(key);
    if (node == null || position == null) return null;
    const { config, name } = node;
    if (!isConfig(config) || isContainer(config)) {
      const drawn = this.drawnOf(key);
      if (drawn == null) return null;
      const body = box.construct(position, drawn.size);
      if (!names) return body;
      return partBox(body, drawn, laidOut ? Node.iconRoomOf(config) : undefined);
    }
    const parts = this.partsOf(key, config);
    if (parts == null) return null;
    const label = this.drawnOf(key)?.label;
    return frameOf({ config, name, position, parts, label, held: this.held }).box;
  }

  /** partsOf returns the parts that the frame of a group fits, or null when the canvas
   * does not draw one of them. */
  partsOf(key: string, config: Node.GroupBox.Config): Node.GroupBox.Item[] | null {
    const laidOut = isLaidOut(config);
    const names = fitsNames(config);
    const parts: Node.GroupBox.Item[] = [];
    for (const k of this.children.get(key) ?? []) {
      // A tee is part of its lines, so it takes no place in a layout.
      if (laidOut && Node.isJunction(this.nodes.get(k)?.config)) continue;
      const b = this.of(k, { laidOut, names });
      if (b == null) return null;
      parts.push({ key: k, box: b });
    }
    return parts;
  }

  /** within returns the nodes that a group holds at any depth. */
  within(key: string): string[] {
    return (this.children.get(key) ?? []).flatMap((k) => [k, ...this.within(k)]);
  }
}

export interface LayOutParams {
  current: schematic.Schematic;
  actions: schematic.Action[];
  drawnOf: DrawnOf;
  /**
   * held is true while a person drags the nodes that the batch moves. They stay under
   * the pointer, and the other parts make room for them.
   */
  held?: boolean;
}

const layoutOf = (node: schematic.Node | undefined): schematic.GroupLayout | null =>
  isLaidOut(node?.config) ? node.config.layout : null;

// Whether the action can give a layout to a group that has none.
const bringsLayout = (action: schematic.Action): boolean => {
  if (action.type === "set_node") return isLaidOut(action.setNode.node.config);
  if (action.type !== "set") return false;
  const [root, , field, part] = action.set.path;
  return root === "nodes" && field === "config" && (part == null || part === "layout");
};

// editedOf returns the key of the node that the action adds, or whose name or config it
// changes, or null for any other action.
const editedOf = (action: schematic.Action): string | null => {
  if (action.type === "set_node") return action.setNode.node.key;
  if (action.type !== "set" && action.type !== "remove") return null;
  const [root, key, field] = patch.pathOf(action);
  return root === "nodes" && (field === "config" || field === "name") ? key : null;
};

/**
 * resizedBy returns the nodes that can draw at another size after an edit and that a
 * group with a layout holds or is. A still move of each one, once the canvas draws the
 * edit, puts the parts of those groups in their places.
 */
export const resizedBy = (
  nodes: readonly schematic.Node[],
  actions: readonly schematic.Action[],
): string[] => {
  const laidOut = new Set(nodes.filter((n) => isLaidOut(n.config)).map((n) => n.key));
  if (laidOut.size === 0) return [];
  const parentOf = new Map(
    nodes.flatMap(({ key, parent }) => (parent == null ? [] : [[key, parent]])),
  );
  const keys = new Set<string>();
  for (const action of actions) {
    const key = editedOf(action);
    if (key == null) continue;
    const around = ancestorsOf(key, parentOf);
    if (![key, ...around].some((k) => laidOut.has(k))) continue;
    // A new part takes the place that it is at. A part that grows keeps its place, so
    // the group around it lays out with no part that moves.
    if (action.type === "set_node") keys.add(key);
    else if (around.length > 0) keys.add(around[0]);
  }
  return [...keys];
};

/** Plan moves the parts of the groups that a batch touches into their places. */
class Plan {
  private readonly before: ReadonlyMap<string, schematic.Node>;
  private readonly boxes: Boxes;
  /** alone holds the nodes that the batch moves without the group that holds them. */
  private readonly alone: ReadonlySet<string>;
  /** asked holds the nodes that the batch moves by nothing. */
  private readonly asked = new Set<string>();

  constructor({ current, actions, drawnOf, held = false }: LayOutParams) {
    this.before = new Map(current.nodes.map((n) => [n.key, n]));
    const { nodes } = schematic.reduceAll(current, actions).next;
    const parentOf = new Map(nodes.map((n) => [n.key, n.parent]));
    const moved = new Set<string>();
    for (const a of actions) {
      if (a.type !== "set_node_position") continue;
      const { key, position } = a.setNodePosition;
      moved.add(key);
      const from = this.before.get(key)?.position;
      if (from != null && xy.equals(from, position)) this.asked.add(key);
    }
    this.alone = new Set(
      [...moved].filter((key) => {
        const parent = parentOf.get(key);
        return parent == null || !moved.has(parent);
      }),
    );
    this.boxes = new Boxes(nodes, drawnOf, held ? this.alone : undefined);
  }

  /** moves returns the places that differ from what the batch gives. */
  moves(): schematic.SetNodePositionPayload[] {
    const { nodes, at, parentOf } = this.boxes;
    const dirty = [...this.dirty()].sort(
      (a, b) => depthOf(b, parentOf) - depthOf(a, parentOf),
    );
    for (const key of dirty)
      if (layoutOf(nodes.get(key)) != null) this.layOut(key);
      else this.refit(key);
    const moves: schematic.SetNodePositionPayload[] = [];
    for (const [key, { position: from }] of nodes) {
      const position = at.get(key) ?? from;
      if (!xy.equals(position, from)) moves.push({ key, position });
    }
    return moves;
  }

  // The groups that the batch changes, and those around them, up to the outermost one
  // with a layout. A container keeps its size, so nothing around it changes.
  private dirty(): Set<string> {
    const { nodes, parentOf } = this.boxes;
    const was = new Map<string, string>();
    for (const { key, parent } of this.before.values())
      if (parent != null) was.set(key, parent);
    const dirty = new Set<string>();
    const climb = (start?: string, parents = parentOf): void => {
      if (start == null) return;
      const chain: string[] = [];
      for (const key of [start, ...ancestorsOf(start, parents)]) {
        const config = nodes.get(key)?.config;
        if (config == null) continue;
        if (!isConfig(config) || isContainer(config)) break;
        chain.push(key);
      }
      const end = chain.findLastIndex((k) => layoutOf(nodes.get(k)) != null);
      for (const key of chain.slice(0, end + 1)) dirty.add(key);
    };
    for (const [key, { parent, config }] of nodes) {
      const prev = this.before.get(key);
      const joined = prev == null || prev.parent !== parent;
      if (joined || this.alone.has(key)) climb(parent);
      if (joined) climb(prev?.parent, was);
      if (!isConfig(config)) continue;
      if (prev?.config !== config || this.asked.has(key)) climb(key);
    }
    for (const [key, { parent }] of this.before)
      if (!nodes.has(key)) climb(parent, was);
    return dirty;
  }

  private layOut(key: string): void {
    const { nodes, at, held } = this.boxes;
    const config = nodes.get(key)?.config;
    const position = at.get(key);
    if (position == null || !isLaidOut(config)) return;
    const parts = this.boxes.partsOf(key, config);
    // A part that the canvas does not draw has no size to make room for.
    if (parts == null || parts.length === 0) return;
    const { layout } = config;
    const prev = this.before.get(key);
    const was = prev == null ? layout : layoutOf(prev);
    // The parts stay where they are when the padding changes, and the edge moves.
    const { left, top } = paddingOf(
      prev != null && isLaidOut(prev.config) ? prev.config : config,
    );
    const origin =
      was == null
        ? box.topLeft(box.bound(parts.map((p) => p.box)))
        : xy.translate(position, { x: left, y: top });
    const order =
      was?.type === layout.type
        ? withMoving(
            parts,
            (k) => this.alone.has(k) || this.before.get(k)?.parent !== key,
            origin,
            layout,
          )
        : inOrder(parts, was?.type ?? null);
    const slots = slotsOf(
      order.map((p) => box.dims(p.box)),
      layout,
    );
    for (const [i, part] of order.entries()) {
      // What a person drags stays under the pointer, and so does the group around it.
      if ([part.key, ...this.boxes.within(part.key)].some((k) => held.has(k))) continue;
      const by = xy.sub(xy.translate(origin, slots.at[i]), box.topLeft(part.box));
      this.shift(part.key, by);
    }
    at.set(key, cornerOf(config, origin));
  }

  private refit(key: string): void {
    const { nodes, at, children } = this.boxes;
    const config = nodes.get(key)?.config;
    const corners = (children.get(key) ?? []).flatMap((k) => at.get(k) ?? []);
    if (!isConfig(config) || corners.length === 0) return;
    at.set(key, cornerOf(config, box.topLeft(box.bound(corners))));
  }

  private shift(key: string, by: xy.XY): void {
    const { at } = this.boxes;
    for (const k of [key, ...this.boxes.within(key)]) {
      const from = at.get(k);
      if (from != null) at.set(k, xy.translate(from, by));
    }
  }
}

/**
 * layOut keeps the parts of each group with a layout in their places. It lays out the
 * groups that the batch changes, from the innermost out: one that gains, loses, or
 * moves a part, one whose config changes, and one that the batch moves by nothing,
 * which asks for it. A group with a part that the canvas does not draw stays as it is.
 * @returns the actions, with the moves that put the parts in their places.
 */
export const layOut = (params: LayOutParams): schematic.Action[] => {
  const { current, actions } = params;
  if (!current.nodes.some((n) => isLaidOut(n.config)) && !actions.some(bringsLayout))
    return actions;
  const moves = new Plan(params).moves();
  if (moves.length === 0) return actions;
  const placed = new Set(moves.map((m) => m.key));
  return [
    ...actions.filter(
      (a) => a.type !== "set_node_position" || !placed.has(a.setNodePosition.key),
    ),
    ...moves.map((m) => schematic.setNodePosition(m)),
  ];
};

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";

import { Edge } from "@/schematic/edge";
import { Group } from "@/schematic/group";
import { Node } from "@/schematic/node";
import { Order } from "@/schematic/order";

/** LINES is the key of the item that holds the lines that no group holds. */
export const LINES = "lines";

const linesKey = (group: string): string => `${LINES}:${group}`;

const LINES_NAME = "Lines";
const GROUP_NAME = Node.resolveSpec(Node.GroupBox.VARIANT).name;
const CUSTOM_NAME = "Custom symbol";

/** Kind is what an item of the layers stands for. */
export type Kind = "symbol" | "group" | "lines" | "line";

/** Item is what the layers show of one item. */
export interface Item {
  key: string;
  kind: Kind;
  name: string;
  /** locked is whether a lock of its own holds a symbol or group in place. */
  locked: boolean;
  /** variant is the kind of a line. */
  variant?: string;
  /** lines holds the keys of the lines that a Lines item lists. */
  lines?: string[];
}

/** Branch is one item of the tree and the items inside it. */
export interface Branch {
  key: string;
  children?: Branch[];
}

/** Layers is the tree of the layers, top of the stack first, and its items. */
export interface Layers {
  tree: Branch[];
  items: Item[];
}

/** Zone is where a drop lands: over the item, under it, or inside it on top. */
export type Zone = "before" | "after" | "inside";

const isBox = (config: schematic.NodeConfig | undefined): boolean =>
  config?.variant === Node.GroupBox.VARIANT;

const nameOf = (config: schematic.NodeConfig): string => {
  if (config.variant === Node.GroupBox.VARIANT)
    return config.name === "" ? GROUP_NAME : config.name;
  if ("label" in config && config.label.label !== "") return config.label.label;
  if (config.variant === "symbol")
    return config.spec.type === "builtin"
      ? (Node.builtInName(config.spec.name) ?? config.spec.name)
      : CUSTOM_NAME;
  return Node.resolveSpec(config.variant).name;
};

export interface BuildParams {
  nodes: readonly schematic.Node[];
  edges: readonly schematic.Edge[];
}

/**
 * Lists the symbols top of the stack first, with each group where its topmost member
 * draws. A group lists its members, then a Lines item with the lines it holds. The
 * top-level Lines item sits where the lines draw, and holds the lines that join two
 * groups or no group. Lines list top first. Junctions are not listed.
 */
export const build = ({ nodes, edges }: BuildParams): Layers => {
  const parentOf = Group.buildParentOf(nodes);
  const tree: Branch[] = [];
  const folders = new Map<string, Branch[]>();
  const folderOf = (group: string): Branch[] => {
    let children = folders.get(group);
    if (children == null) {
      children = [];
      folders.set(group, children);
      placeIn(group).push({ key: group, children });
    }
    return children;
  };
  const placeIn = (key: string): Branch[] => {
    const parent = parentOf.get(key);
    return parent == null ? tree : folderOf(parent);
  };
  const held = new Map<string, string[]>();
  const loose: string[] = [];
  edges
    .map((e, i) => ({ e, i }))
    .sort((a, b) => b.e.zIndex - a.e.zIndex || b.i - a.i)
    .forEach(({ e }) => {
      const owner = Group.ownerOf(e, parentOf);
      if (owner == null) loose.push(e.key);
      else {
        const lines = held.get(owner);
        if (lines == null) held.set(owner, [e.key]);
        else lines.push(e.key);
      }
    });
  for (const key of Order.stackOf(nodes).reverse())
    if (key != null) placeIn(key).push({ key });
    else if (loose.length > 0)
      tree.push({ key: LINES, children: loose.map((k) => ({ key: k })) });
  for (const n of nodes) if (isBox(n.config)) folderOf(n.key);
  const items: Item[] = [];
  for (const [owner, lines] of held) {
    const key = linesKey(owner);
    folderOf(owner).push({ key, children: lines.map((k) => ({ key: k })) });
    items.push({ key, kind: "lines", name: LINES_NAME, locked: false, lines });
  }
  if (loose.length > 0)
    items.push({
      key: LINES,
      kind: "lines",
      name: LINES_NAME,
      locked: false,
      lines: loose,
    });
  const byKey = new Map(nodes.map((n) => [n.key, n]));
  for (const n of nodes)
    if (isBox(n.config) || Order.appliesTo(n.config))
      items.push({
        key: n.key,
        kind: isBox(n.config) ? "group" : "symbol",
        name: nameOf(n.config),
        locked: n.locked,
      });
  for (const e of edges) {
    const source = byKey.get(e.source.node);
    const target = byKey.get(e.target.node);
    items.push({
      key: e.key,
      kind: "line",
      name:
        source == null || target == null
          ? Edge.resolveSpec(e.config.variant).name
          : `${nameOf(source.config)} to ${nameOf(target.config)}`,
      locked: false,
      variant: e.config.variant,
    });
  }
  return { tree, items };
};

export interface MoveParams {
  nodes: readonly schematic.Node[];
  /** moving holds the keys of the dragged symbols and groups. */
  moving: readonly string[];
  /** target is the key of the item under the drop: a symbol, a group, or LINES. */
  target: string;
  zone: Zone;
}

/**
 * Drops the moving symbols and groups at the zone of the target: over it, under it, or
 * inside it on top when it is a group. Each moved item joins the group that the drop
 * lands in, or leaves its group for the top level. A group left empty goes away.
 * @returns the actions that write the parent and z_index of the items that move, and
 * remove the groups left empty. No actions when the drop changes nothing or would put
 * a group inside itself.
 */
export const move = ({
  nodes,
  moving,
  target,
  zone,
}: MoveParams): schematic.Action[] => {
  const byKey = new Map(nodes.map((n) => [n.key, n]));
  const parentOf = Group.buildParentOf(nodes);
  const movingSet = new Set(moving);
  const underMoving = (key: string): boolean => {
    for (let p = parentOf.get(key); p != null; p = parentOf.get(p))
      if (movingSet.has(p)) return true;
    return false;
  };
  const units = moving.filter((k) => byKey.has(k) && !underMoving(k));
  if (units.length === 0 || units.includes(target)) return [];
  if (target !== LINES && !byKey.has(target)) return [];
  if (zone === "inside" && !isBox(byKey.get(target)?.config)) return [];
  const dest =
    zone === "inside" ? target : target === LINES ? undefined : parentOf.get(target);
  for (let p = dest; p != null; p = parentOf.get(p)) if (movingSet.has(p)) return [];

  const children = Group.childrenOf(parentOf);
  const leaves = (key: string): string[] =>
    isBox(byKey.get(key)?.config) ? (children.get(key) ?? []).flatMap(leaves) : [key];
  const blockSet = new Set(units.flatMap(leaves));
  const stack = Order.stackOf(nodes);
  const block = stack.filter((k) => k != null && blockSet.has(k));
  const rest = stack.filter((k) => k == null || !blockSet.has(k));
  const at = new Set<Order.Layer>(target === LINES ? [Order.LINES] : leaves(target));
  const indices = rest.flatMap((k, i) => (at.has(k) ? [i] : []));
  // The tree lists the stack top first, so over the target is higher in the stack.
  let insert = rest.length;
  if (indices.length > 0)
    insert = zone === "after" ? Math.min(...indices) : Math.max(...indices) + 1;
  const next = [...rest.slice(0, insert), ...block, ...rest.slice(insert)];

  const actions: schematic.Action[] = [];
  for (const u of units) {
    if (parentOf.get(u) === dest) continue;
    actions.push(
      dest == null
        ? schematic.remove({ path: ["nodes", u], key: "parent" })
        : schematic.set({ path: ["nodes", u, "parent"], value: dest }),
    );
  }
  if (!next.every((k, i) => k === stack[i]))
    actions.push(...Order.restack({ nodes, stack: next, moved: blockSet }));

  const nextParentOf = new Map(parentOf);
  for (const u of units)
    if (dest == null) nextParentOf.delete(u);
    else nextParentOf.set(u, dest);
  const holds =
    (kids: Map<string, string[]>) =>
    (key: string): boolean =>
      (kids.get(key) ?? []).some((c) => !isBox(byKey.get(c)?.config) || holds(kids)(c));
  const heldBefore = holds(children);
  const heldAfter = holds(Group.childrenOf(nextParentOf));
  for (const n of nodes)
    if (isBox(n.config) && heldBefore(n.key) && !heldAfter(n.key))
      actions.push(schematic.removeNode({ key: n.key }));
  return actions;
};

// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import {
  box,
  deep,
  type dimensions,
  map,
  patch,
  unique,
  uuid,
  xy,
} from "@synnaxlabs/x";

import { Node } from "@/schematic/node";
import type { Diagram } from "@/vis/diagram";

const {
  ancestorsOf,
  cornerOf,
  createConfig,
  depthOf,
  isAssembly,
  isConfig,
  isContainer,
  isLaidOut,
  isPlain,
  paddingOf,
} = Node.GroupBox;

/** buildParentOf maps the key of each grouped node to the key of its group. */
export const buildParentOf = (
  nodes: readonly schematic.Node[],
): Map<string, string> => {
  const parentOf = new Map<string, string>();
  for (const n of nodes) if (n.parent != null) parentOf.set(n.key, n.parent);
  return parentOf;
};

/** childrenOf maps the key of each group to the keys of the nodes it holds. */
export const childrenOf = (parentOf: Map<string, string>): Map<string, string[]> => {
  const children = new Map<string, string[]>();
  for (const [key, parent] of parentOf)
    map.getOrInsert(children, parent, () => []).push(key);
  return children;
};

/** rootOf returns the key of the outermost group that holds a key, or the key. */
export const rootOf = (parentOf: Map<string, string>, key: string): string =>
  ancestorsOf(key, parentOf).at(-1) ?? key;

/**
 * itemOf returns the item of the group that is the key or holds it: a node directly
 * inside the group. For a key outside the group, or with no group, it returns the
 * outermost group that holds the key, or the key.
 */
export const itemOf = (
  key: string,
  group: string | null,
  parentOf: Map<string, string>,
): string => {
  const chain = [key, ...ancestorsOf(key, parentOf)];
  const at = group == null ? -1 : chain.indexOf(group, 1);
  return chain[(at === -1 ? chain.length : at) - 1];
};

/** isInsideAny returns whether one of the groups holds the key at any depth. */
export const isInsideAny = (
  key: string,
  groups: ReadonlySet<string>,
  parentOf: Map<string, string>,
): boolean => ancestorsOf(key, parentOf).some((g) => groups.has(g));

// Selected keys resolve to their outermost group (or themselves when ungrouped):
// grouping nests whole groups, and no symbol ever gains two parents.
const resolveOutermost = (
  selected: readonly string[],
  nodes: readonly schematic.Node[],
  parentOf: Map<string, string>,
): schematic.Node[] => {
  const nodeByKey = new Map(nodes.map((n) => [n.key, n]));
  const keys = new Set<string>();
  for (const key of selected) if (nodeByKey.has(key)) keys.add(rootOf(parentOf, key));
  return [...keys].map((k) => nodeByKey.get(k)).filter((n) => n != null);
};

/** canGroup returns whether the selection resolves to two or more outermost symbols. */
export const canGroup = (
  selected: readonly string[],
  nodes: readonly schematic.Node[],
  parentOf: Map<string, string>,
): boolean => resolveOutermost(selected, nodes, parentOf).length >= 2;

export interface CreateParams {
  selected: readonly string[];
  nodes: readonly schematic.Node[];
}

export interface CreateResult {
  actions: schematic.Action[];
  /** selection lists the keys to select: the new group first, then its members. */
  selection: string[];
}

/**
 * createActions builds the one-batch group action: a setNode inserting a group, and a
 * parent set on each outermost group (or ungrouped symbol) the selection resolves to.
 * The box sizes itself from its members at render time. Returns null when fewer than
 * two resolve.
 */
export const createActions = ({
  selected,
  nodes,
}: CreateParams): CreateResult | null => {
  const parentOf = buildParentOf(nodes);
  const memberNodes = resolveOutermost(selected, nodes, parentOf);
  if (memberNodes.length < 2) return null;
  let minX = Infinity;
  let minY = Infinity;
  for (const node of memberNodes) {
    minX = Math.min(minX, node.position.x);
    minY = Math.min(minY, node.position.y);
  }
  const key = uuid.create();
  const members = memberNodes.map((n) => n.key);
  const config = createConfig();
  const node = {
    key,
    position: cornerOf(config, { x: minX, y: minY }),
    zIndex: -1,
    config,
  };
  return {
    actions: [
      schematic.setNode({ node }),
      ...members.map((m) =>
        schematic.set({ path: ["nodes", m, "parent"], value: key }),
      ),
    ],
    selection: [key, ...withMembers(members, parentOf)],
  };
};

const collectMembers = (
  key: string,
  children: Map<string, string[]>,
  out: Set<string>,
): void => {
  for (const c of children.get(key) ?? []) {
    out.add(c);
    collectMembers(c, children, out);
  }
};

/**
 * withMembers returns the keys plus every selected group's members, recursively.
 */
export const withMembers = (
  keys: readonly string[],
  parentOf: Map<string, string>,
): string[] => {
  const children = childrenOf(parentOf);
  const out = new Set(keys);
  for (const key of keys) collectMembers(key, children, out);
  return [...out];
};

/**
 * fanOutMoves applies a moved group's delta to every symbol inside it. Keys
 * already moved in the batch are skipped. Zero deltas still fan out, so every
 * drag frame targets the same keys and coalesces into one undo step.
 */
export const fanOutMoves = (
  current: schematic.Schematic,
  actions: schematic.Action[],
): schematic.Action[] => {
  const moved = new Set<string>();
  for (const a of actions)
    if (a.type === "set_node_position") moved.add(a.setNodePosition.key);
  if (moved.size === 0) return actions;
  const { nodes } = current;
  const nodeByKey = new Map(nodes.map((n) => [n.key, n]));
  const children = childrenOf(buildParentOf(nodes));
  const out = [...actions];
  for (const action of actions) {
    if (action.type !== "set_node_position") continue;
    const { key, position } = action.setNodePosition;
    const prev = nodeByKey.get(key);
    if (prev == null || !isConfig(prev.config)) continue;
    const dx = position.x - prev.position.x;
    const dy = position.y - prev.position.y;
    const members = new Set<string>();
    collectMembers(key, children, members);
    for (const m of members) {
      if (moved.has(m)) continue;
      const node = nodeByKey.get(m);
      if (node == null) continue;
      moved.add(m);
      out.push(
        schematic.setNodePosition({
          key: m,
          position: { x: node.position.x + dx, y: node.position.y + dy },
        }),
      );
    }
  }
  return out;
};

/** Line is what grouping reads of a line: its key and the nodes it joins. */
export interface Line {
  key: string;
  source: { node: string };
  target: { node: string };
}

/** holdersOf returns the groups that hold both ends of a line, innermost first. */
export const holdersOf = (
  { source, target }: Pick<Line, "source" | "target">,
  parentOf: ReadonlyMap<string, string>,
): string[] => {
  const above = new Set(ancestorsOf(source.node, parentOf));
  return ancestorsOf(target.node, parentOf).filter((g) => above.has(g));
};

/** ownerOf returns the innermost group that holds a line, or null when none does. */
export const ownerOf = (
  line: Line,
  parentOf: ReadonlyMap<string, string>,
): string | null => holdersOf(line, parentOf)[0] ?? null;

// The keys of the lines that a group among the keys holds.
const coveredLines = (
  keys: Iterable<string>,
  parentOf: Map<string, string>,
  lines: readonly Line[],
): Set<string> => {
  const groups = new Set(keys);
  const covered = new Set<string>();
  if (groups.size === 0 || parentOf.size === 0) return covered;
  for (const line of lines)
    if (holdersOf(line, parentOf).some((g) => groups.has(g))) covered.add(line.key);
  return covered;
};

/** withLines returns the keys and the lines that a group among them holds. */
export const withLines = (
  keys: readonly string[],
  parentOf: Map<string, string>,
  lines: readonly Line[],
): string[] => unique.unique([...keys, ...coveredLines(keys, parentOf, lines)]);

/**
 * straightenableOf returns the lines that straightening a selection acts on: the
 * selected lines, and the lines with an end in the selection, except those inside one
 * selected group. Keys that a lock holds in place count as outside the selection.
 */
export const straightenableOf = <L extends Line>(
  keys: readonly string[],
  lines: readonly L[],
  parentOf: Map<string, string>,
  pinned: ReadonlySet<string>,
): L[] => {
  const free = new Set(keys.filter((k) => !pinned.has(k)));
  const roots = new Set([...free].map((k) => rootOf(parentOf, k)));
  return lines.filter((l) => {
    if (free.has(l.key)) return true;
    const source = rootOf(parentOf, l.source.node);
    const target = rootOf(parentOf, l.target.node);
    return source !== target && (roots.has(source) || roots.has(target));
  });
};

/**
 * unitsOf returns the selected items that act alone: each node whose group is not
 * selected, and each line that no selected group holds.
 */
export const unitsOf = (
  selected: readonly string[],
  parentOf: Map<string, string>,
  lines: readonly Line[],
): string[] => {
  const set = new Set(selected);
  const lineKeys = new Set(lines.map((l) => l.key));
  const covered = coveredLines(selected, parentOf, lines);
  return selected.filter((k) => {
    if (lineKeys.has(k)) return !covered.has(k);
    const parent = parentOf.get(k);
    return parent == null || !set.has(parent);
  });
};

/**
 * wholeOf returns the key of the one plain group that the keys select as a whole, or
 * null when they select anything else.
 */
export const wholeOf = (
  selected: readonly string[],
  { nodes, edges }: Pick<schematic.Schematic, "nodes" | "edges">,
): string | null => {
  const units = unitsOf(selected, buildParentOf(nodes), edges);
  if (units.length !== 1) return null;
  return isPlain(nodes.find((n) => n.key === units[0])?.config) ? units[0] : null;
};

/**
 * pinnedOf returns the keys of the pinned items. An item is pinned when a lock holds it
 * in place: a locked node, a node inside a locked group, or a line that a locked group
 * holds. Locked is the stored field of a node, and pinned is what its lock holds.
 */
export const pinnedOf = (
  nodes: readonly schematic.Node[],
  lines: readonly Line[],
): Set<string> => {
  const locked = lockedOf(nodes);
  if (locked.size === 0) return locked;
  const parentOf = buildParentOf(nodes);
  const pinned = new Set(locked);
  for (const n of nodes) if (isInsideAny(n.key, locked, parentOf)) pinned.add(n.key);
  for (const k of coveredLines(locked, parentOf, lines)) pinned.add(k);
  return pinned;
};

/**
 * removeActions returns the actions that remove the nodes and lines among the keys, but
 * for what a lock holds in place.
 */
export const removeActions = (
  { nodes, edges }: Pick<schematic.Schematic, "nodes" | "edges">,
  keys: readonly string[],
): schematic.Action[] => {
  const pinned = pinnedOf(nodes, edges);
  const removed = new Set(keys.filter((key) => !pinned.has(key)));
  return [
    ...nodes
      .filter((n) => removed.has(n.key))
      .map(({ key }) => schematic.removeNode({ key })),
    ...edges
      .filter((e) => removed.has(e.key))
      .map(({ key }) => schematic.removeEdge({ key })),
  ];
};

/** pinNodes marks each pinned node as neither draggable nor selectable. */
export const pinNodes = (
  nodes: schematic.Node[],
  pinned: ReadonlySet<string>,
): Diagram.Node[] => {
  if (pinned.size === 0) return nodes;
  return nodes.map((n) =>
    pinned.has(n.key) ? { ...n, draggable: false, selectable: false } : n,
  );
};

/** pinLines marks each pinned line as not selectable. */
export const pinLines = (
  edges: schematic.Edge[],
  pinned: ReadonlySet<string>,
): Diagram.Edge[] => {
  if (pinned.size === 0) return edges;
  return edges.map((e) => (pinned.has(e.key) ? { ...e, selectable: false } : e));
};

/**
 * drillIn returns the member and, for a nested group, its members. Null when the key is
 * in no group or a containing group is locked.
 */
export const drillIn = (
  key: string,
  parentOf: Map<string, string>,
  locked: ReadonlySet<string>,
): string[] | null => {
  if (!parentOf.has(key) || isInsideAny(key, locked, parentOf)) return null;
  return withMembers([key], parentOf);
};

/**
 * lockHolderOf returns the item whose lock holds the key in place: the outermost locked
 * group around it, or else the key.
 */
export const lockHolderOf = (
  key: string,
  parentOf: Map<string, string>,
  locked: ReadonlySet<string>,
): string => ancestorsOf(key, parentOf).findLast((g) => locked.has(g)) ?? key;

/** lockedOf returns the keys of the locked nodes. */
export const lockedOf = (nodes: readonly schematic.Node[]): Set<string> =>
  new Set(nodes.filter((n) => n.locked).map((n) => n.key));

/** unseenOf returns the keys of the groups that draw nothing of their own. */
export const unseenOf = (nodes: readonly schematic.Node[]): Set<string> =>
  new Set(
    nodes
      .filter(({ config, name }) => {
        const { isConfig, isContainer, isSeen } = Node.GroupBox;
        return isConfig(config) && !isContainer(config) && !isSeen(config, name);
      })
      .map((n) => n.key),
  );

// The symbols and groups among the keys that act alone. Only nodes take a lock.
const lockUnitsOf = (
  keys: readonly string[],
  parentOf: Map<string, string>,
  lines: readonly Line[],
): string[] => {
  const lineKeys = new Set(lines.map((l) => l.key));
  return unitsOf(keys, parentOf, lines).filter((k) => !lineKeys.has(k));
};

export interface IsLockedParams {
  keys: readonly string[];
  parentOf: Map<string, string>;
  lines: readonly Line[];
  pinned: ReadonlySet<string>;
}

/**
 * isLocked returns whether the keys hold a symbol or group that acts alone, and each of
 * them is pinned.
 */
export const isLocked = ({
  keys,
  parentOf,
  lines,
  pinned,
}: IsLockedParams): boolean => {
  const units = lockUnitsOf(keys, parentOf, lines);
  return units.length > 0 && units.every((k) => pinned.has(k));
};

export interface LockActionsParams {
  nodes: readonly schematic.Node[];
  lines: readonly Line[];
  keys: readonly string[];
  /**
   * locked is the lock to set. Without it, the actions lock the keys, or unlock them
   * when {@link isLocked} holds for them.
   */
  locked?: boolean;
}

/**
 * lockActions returns the actions that set the lock of each symbol and group among the
 * keys that acts alone. A node that already has the lock takes no action.
 */
export const lockActions = ({
  nodes,
  lines,
  keys,
  locked,
}: LockActionsParams): schematic.Action[] => {
  const parentOf = buildParentOf(nodes);
  const value =
    locked ?? !isLocked({ keys, parentOf, lines, pinned: pinnedOf(nodes, lines) });
  const byKey = new Map(nodes.map((n) => [n.key, n]));
  return lockUnitsOf(keys, parentOf, lines).flatMap((key) => {
    const node = byKey.get(key);
    if (node == null || node.locked === value) return [];
    return [schematic.set({ path: ["nodes", key, "locked"], value })];
  });
};

/** unlockActions returns the actions that unlock every locked node. */
export const unlockActions = (nodes: readonly schematic.Node[]): schematic.Action[] =>
  nodes
    .filter((n) => n.locked)
    .map((n) => schematic.set({ path: ["nodes", n.key, "locked"], value: false }));

/** isInside returns whether the group holds the key at any depth. */
export const isInside = (
  key: string,
  group: string,
  parentOf: Map<string, string>,
): boolean => ancestorsOf(key, parentOf).includes(group);

/**
 * focusOf returns the focus while the selection is inside it, or null once the
 * selection leaves it or takes its box.
 */
export const focusOf = (
  focus: string | null,
  selected: readonly string[],
  parentOf: Map<string, string>,
): string | null =>
  focus != null &&
  !selected.includes(focus) &&
  selected.some((k) => isInside(k, focus, parentOf))
    ? focus
    : null;

/**
 * closure resolves each key to its outermost group and includes its members. Inside a
 * focus group, a key that the focus holds resolves to the item of the focus that holds
 * it instead.
 */
export const closure = (
  keys: readonly string[],
  parentOf: Map<string, string>,
  focus: string | null = null,
): string[] =>
  withMembers(unique.unique(keys.map((k) => itemOf(k, focus, parentOf))), parentOf);

export interface RetargetParams {
  moves: Diagram.Move[];
  nodes: readonly schematic.Node[];
  parentOf: Map<string, string>;
  selected: ReadonlySet<string>;
  /** focus is the group that a person is inside, if any. */
  focus: string | null;
}

/**
 * retargetMoves moves what a dragged member belongs to in place of the member: the
 * outermost selected group around it, or else its outermost group below the focus. A
 * symbol moves alone only when the focus holds it directly, and a selected junction
 * always moves alone. Only a mounted agitator can move alone in a focused assembly.
 * A selected group counts as a group around itself. The move of a group that moves by
 * itself wins over the moves of its members.
 */
export const retargetMoves = ({
  moves,
  nodes,
  parentOf,
  selected,
  focus,
}: RetargetParams): Diagram.Move[] => {
  if (parentOf.size === 0) return moves;
  const groups = new Set(parentOf.values());
  const byKey = new Map(nodes.map((n) => [n.key, n]));
  const assembly = focus != null && isAssembly(byKey.get(focus)?.config) ? focus : null;
  const direct = new Set(moves.map((m) => m.key));
  const retargeted = new Set<string>();
  return moves.flatMap((move) => {
    if (!parentOf.has(move.key)) return [move];
    const above = ancestorsOf(move.key, parentOf);
    const end = focus == null ? -1 : above.indexOf(focus);
    const chain = [move.key, ...(end === -1 ? above : above.slice(0, end))];
    const member = byKey.get(move.key);
    if (
      assembly != null &&
      parentOf.get(move.key) === assembly &&
      !(
        member?.config.variant === "symbol" &&
        Node.definitionOf(member.config.spec)?.mounted === true
      )
    )
      chain.push(assembly);
    const junction = Node.isJunction(member?.config);
    const picked = chain.filter(
      (k, i) => selected.has(k) && (i > 0 || groups.has(k) || junction),
    );
    const target = picked.at(-1) ?? chain[chain.length - 1];
    if (target === move.key) return [move];
    if (direct.has(target) || retargeted.has(target)) return [];
    const from = member?.position;
    const base = byKey.get(target)?.position;
    if (from == null || base == null) return [];
    retargeted.add(target);
    return [{ key: target, position: xy.translate(base, xy.sub(move.position, from)) }];
  });
};

// The key of the node whose parent the action sets or removes, or null when the action
// changes no parent.
const reparentedOf = (action: schematic.Action): string | null => {
  if (action.type !== "set" && action.type !== "remove") return null;
  const path = patch.pathOf(action);
  return path.length === 3 && path[0] === "nodes" && path[2] === "parent"
    ? path[1]
    : null;
};

// Whether the action can change the config of a node that the document holds.
const reconfigures = (a: schematic.Action): boolean => {
  if (a.type === "set_node") return true;
  if (a.type !== "set" && a.type !== "remove") return false;
  const [root, , field] = patch.pathOf(a);
  return root === "nodes" && field === "config";
};

// The configs of the nodes once the batch applies. The frame of a drag changes none.
const configsAfter = (
  current: schematic.Schematic,
  actions: schematic.Action[],
): Map<string, schematic.NodeConfig> => {
  const { nodes } = actions.some(reconfigures)
    ? schematic.reduceAll(current, actions).next
    : current;
  return new Map(nodes.map((n) => [n.key, n.config]));
};

/**
 * refitBoxes moves each group box to the top left of its members after the batch moves
 * a member without its box, moves a node into or out of the group, or changes the
 * padding of the group. The box sizes itself from its members, so it then fits them on
 * all four sides. The boxes above it refit in turn, the innermost first. Every move of
 * a member refits its box, so each frame of a drag targets the same keys. A box that
 * the batch adds or removes does not refit. Neither does a container, since its wall
 * sets its size, nor a group with a layout, which {@link layOut} places.
 */
export const refitBoxes = (
  current: schematic.Schematic,
  actions: schematic.Action[],
): schematic.Action[] => {
  const moved = new Map<string, xy.XY>();
  const reparented = new Map<string, string | null>();
  const removed = new Set<string>();
  for (const a of actions) {
    if (a.type === "set_node_position")
      moved.set(a.setNodePosition.key, a.setNodePosition.position);
    else if (a.type === "remove_node") removed.add(a.removeNode.key);
    else if (a.type === "set_node") {
      const { key, parent, position } = a.setNode.node;
      if (parent != null) {
        moved.set(key, position);
        reparented.set(key, parent);
      }
    }
    const key = reparentedOf(a);
    if (key != null) reparented.set(key, a.type === "set" ? String(a.set.value) : null);
  }
  // A removed node leaves its group, and the members of a removed group move up to the
  // nearest group that stays.
  if (removed.size > 0) {
    const parentOf = buildParentOf(current.nodes);
    for (const { key, parent } of current.nodes) {
      if (parent == null) continue;
      if (removed.has(key)) reparented.set(key, null);
      else if (removed.has(parent) && !reparented.has(key))
        reparented.set(
          key,
          ancestorsOf(parent, parentOf).find((g) => !removed.has(g)) ?? null,
        );
    }
  }
  const configs = configsAfter(current, actions);
  const refitted = current.nodes.flatMap(({ key, config: prev }) => {
    const next = configs.get(key);
    if (next === prev || !isConfig(prev) || !isConfig(next)) return [];
    const same =
      isLaidOut(prev) === isLaidOut(next) &&
      deep.equal(paddingOf(prev), paddingOf(next));
    return same ? [] : [key];
  });
  if (moved.size === 0 && reparented.size === 0 && refitted.length === 0)
    return actions;
  const parentOf = buildParentOf(current.nodes);
  const nextParentOf = new Map(parentOf);
  for (const [key, parent] of reparented)
    if (parent == null) nextParentOf.delete(key);
    else nextParentOf.set(key, parent);
  if (nextParentOf.size === 0) return actions;
  const existing = new Set(current.nodes.map((n) => n.key));
  // Each box that a moved or regrouped node leaves or joins, and each box above it up
  // to one that the batch moves.
  const boxes = new Set<string>();
  // A container keeps its place and size, so it and the boxes above it stay.
  const climb = (start: string | undefined): void => {
    if (start == null) return;
    for (const g of [start, ...ancestorsOf(start, nextParentOf)]) {
      if (moved.has(g) || !existing.has(g) || isContainer(configs.get(g))) return;
      if (!removed.has(g) && !isLaidOut(configs.get(g))) boxes.add(g);
    }
  };
  for (const key of refitted) climb(key);
  for (const key of moved.keys()) climb(nextParentOf.get(key));
  for (const key of reparented.keys()) {
    climb(parentOf.get(key));
    climb(nextParentOf.get(key));
  }
  if (boxes.size === 0) return actions;
  const children = childrenOf(nextParentOf);
  const at = new Map(current.nodes.map((n) => [n.key, n.position]));
  for (const [key, position] of moved) at.set(key, position);
  const out = [...actions];
  for (const g of [...boxes].sort(
    (a, b) => depthOf(b, nextParentOf) - depthOf(a, nextParentOf),
  )) {
    let minX = Infinity;
    let minY = Infinity;
    for (const m of children.get(g) ?? []) {
      const p = removed.has(m) ? undefined : at.get(m);
      if (p == null) continue;
      minX = Math.min(minX, p.x);
      minY = Math.min(minY, p.y);
    }
    const config = configs.get(g);
    if (!Number.isFinite(minX) || !isConfig(config)) continue;
    const position = cornerOf(config, { x: minX, y: minY });
    at.set(g, position);
    out.push(schematic.setNodePosition({ key: g, position }));
  }
  return out;
};

export interface SettleParams {
  nodes: readonly schematic.Node[];
  /** moved are the keys of the nodes that a drag or a drop put down. */
  moved: readonly string[];
  /** centerOf returns the center of a node as drawn, or null before it has a size. */
  centerOf: (key: string) => xy.XY | null;
  boxOf: BoxOf;
  /** held is true while a person still drags the nodes. A wall then takes no node yet,
   * but a group with a layout does, so that it makes room. */
  held?: boolean;
}

/** BoxOf returns the box that a node draws in, or null while the canvas draws none. */
export interface BoxOf {
  (key: string): box.Box | null;
}

// holds returns whether the point is in the box, its edges included.
const holds = (b: box.Box, { x, y }: xy.XY): boolean =>
  x >= box.left(b) && x <= box.right(b) && y >= box.top(b) && y <= box.bottom(b);

const NOWHERE: BoxOf = () => null;

/** takesParts returns whether a part that lands inside the group joins it: a container
 * and a group with a layout do, and the other groups never do. */
const takesParts = (config: schematic.NodeConfig | undefined): boolean =>
  isContainer(config) || isLaidOut(config);

/**
 * containerAt returns the key of the nearest group that takes parts where the point is:
 * a container whose wall holds the point, or a group with a layout that draws around
 * it. The nearest is the one inside the most groups, then the smallest. A group never
 * holds itself or a node inside it, so skip names the node that looks for a group. A
 * pinned group takes no node, as a locked one acts as the canvas.
 */
export const containerAt = (
  nodes: readonly schematic.Node[],
  at: xy.XY,
  boxOf: BoxOf,
  skip?: string,
): string | null => {
  const parentOf = buildParentOf(nodes);
  const locked = lockedOf(nodes);
  let best: { key: string; depth: number; area: number } | null = null;
  for (const { config, key, position } of nodes) {
    if (!takesParts(config) || key === skip) continue;
    if (skip != null && isInside(key, skip, parentOf)) continue;
    if (locked.has(key) || isInsideAny(key, locked, parentOf)) continue;
    const b = isContainer(config)
      ? box.construct(position, config.wall.dimensions)
      : boxOf(key);
    if (b == null || !holds(b, at)) continue;
    const depth = depthOf(key, parentOf);
    const area = box.area(b);
    if (
      best == null ||
      depth > best.depth ||
      (depth === best.depth && area < best.area)
    )
      best = { key, depth, area };
  }
  return best?.key ?? null;
};

// The action that sets the parent of the key, or takes it out of its parent.
const reparent = (key: string, parent: string | null): schematic.Action =>
  parent == null
    ? schematic.remove({ path: ["nodes", key], key: "parent" })
    : schematic.set({ path: ["nodes", key, "parent"], value: parent });

/**
 * settleActions returns the actions that put each moved node in the nearest container
 * or group with a layout that holds its center, and take it out of one that no longer
 * does. A member of any other group stays in its group, as a drag inside a group moves
 * its member within it, and so does a member that moved with its group. A tee joins no
 * layout, as it is part of its lines.
 */
export const settleActions = ({
  nodes,
  moved,
  centerOf,
  boxOf,
  held = false,
}: SettleParams): schematic.Action[] => {
  const byKey = new Map(nodes.map((n) => [n.key, n]));
  const configOf = (key: string | null): schematic.NodeConfig | undefined =>
    key == null ? undefined : byKey.get(key)?.config;
  const traveled = new Set(moved);
  return unique.unique(moved).flatMap((key) => {
    const node = byKey.get(key);
    if (node == null) return [];
    const parent = node.parent ?? null;
    if (parent != null && traveled.has(parent)) return [];
    if (parent != null && !takesParts(configOf(parent))) return [];
    const junction = Node.isJunction(node.config);
    const isPart = isLaidOut(configOf(parent));
    if (isPart && junction) return [];
    const center = centerOf(key);
    if (center == null) return [];
    const next = containerAt(nodes, center, junction ? NOWHERE : boxOf, key);
    if (next === parent) return [];
    if (held && !isPart && !isLaidOut(configOf(next))) return [];
    return [reparent(key, next)];
  });
};

export interface ConvertParams {
  nodes: readonly schematic.Node[];
  /** key is the key of the box or group box that becomes a container. */
  key: string;
  /** size is the size of the container, the size the box draws at now. */
  size: dimensions.Dimensions;
  /** centerOf returns the center of a node as drawn, or null before it has a size. */
  centerOf: (key: string) => xy.XY | null;
}

/** CONVERTED_KIND is the kind of wall that a box or a group takes when it converts. */
const CONVERTED_KIND: schematic.WallKind = "scope";

/**
 * convertActions returns the actions that make a box or a group box a container of the
 * size it draws at now, in place. A box becomes a group box and keeps its name. A group
 * keeps its members. The container takes in each node beside it whose center its wall
 * holds, as a drop inside it would. Returns null for any other node.
 */
export const convertActions = ({
  nodes,
  key,
  size,
  centerOf,
}: ConvertParams): schematic.Action[] | null => {
  const node = nodes.find((n) => n.key === key);
  if (node == null) return null;
  const { config } = node;
  const wall: schematic.Wall = {
    kind: CONVERTED_KIND,
    outline: { type: "builtin", name: Node.GroupBox.KIND_OUTLINES[CONVERTED_KIND] },
    dimensions: size,
  };
  let converted: schematic.Action;
  if (isConfig(config)) {
    if (config.wall != null || config.assembly) return null;
    converted = schematic.set({ path: ["nodes", key, "config", "wall"], value: wall });
  } else if (config.variant === "box")
    converted = schematic.setNode({
      node: {
        ...node,
        zIndex: -1,
        config: createConfig({ wall }),
      },
    });
  else return null;
  const parent = node.parent ?? null;
  const adopted = nodes.filter((n) => {
    if (n.key === key || (n.parent ?? null) !== parent) return false;
    const center = centerOf(n.key);
    const walled = box.construct(node.position, size);
    return center != null && holds(walled, center);
  });
  return [converted, ...adopted.map((n) => reparent(n.key, key))];
};

/** canUngroup returns whether the selection includes a group. */
export const canUngroup = (
  selected: readonly string[],
  configs: Record<string, schematic.ElementConfig>,
): boolean => selected.some((key) => isConfig(configs[key]));

export interface UngroupResult {
  actions: schematic.Action[];
  /** freed lists the removed groups' members, nested contents included. */
  freed: string[];
}

/**
 * ungroupActions builds the one-batch ungroup action: removes the selected groups and
 * the immediate parents of selected members. Removing a group moves its members into
 * its own parent. Returns null when the selection touches no group.
 */
export const ungroupActions = (
  selected: readonly string[],
  nodes: readonly schematic.Node[],
): UngroupResult | null => {
  const parentOf = buildParentOf(nodes);
  const groups = new Set(nodes.filter((n) => isConfig(n.config)).map((n) => n.key));
  const targets = new Set<string>();
  for (const key of selected)
    if (groups.has(key)) targets.add(key);
    else {
      const parent = parentOf.get(key);
      if (parent != null) targets.add(parent);
    }
  if (targets.size === 0) return null;
  // A selected group's nested groups are selected too; ungroup only the outermost.
  const outermost = [...targets].filter((key) => !isInsideAny(key, targets, parentOf));
  const children = childrenOf(parentOf);
  const freed = outermost.flatMap((key) => children.get(key) ?? []);
  return {
    actions: outermost.map((key) => schematic.removeNode({ key })),
    freed: withMembers(freed, parentOf),
  };
};

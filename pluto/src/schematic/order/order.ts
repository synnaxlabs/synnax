// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { box } from "@synnaxlabs/x";

import type { ElementConfig } from "@/schematic/element";
import { Group } from "@/schematic/group";
import { Node } from "@/schematic/node";

/** The four order commands: to the front or back, or one step forward or backward. */
export type Step = "front" | "forward" | "backward" | "back";

const MIN = -32768;
const MAX = 32767;

// The space between the values that an order change writes, so that the next change
// near them writes only the items it moves.
const GAP = 16;

/**
 * The lines draw between the symbols under them and the symbols over them. LINES_LAYER
 * marks their place in a stack of symbols.
 */
export const LINES_LAYER = null;

/** Layer is a place in a stack of symbols: the key of a symbol, or LINES_LAYER. */
export type Layer = string | null;

// Items that draw at one value. A null value is not placed yet.
interface Level {
  keys: string[];
  value: number | null;
}

// The exclusive ends of a range of values. A null end is open: values step away from
// the item next to it, up to the int16 limits.
interface Band {
  low: number | null;
  high: number | null;
}

// Symbols over the lines draw at 0 and above. Symbols under the lines draw at -2 and
// below, under the group boxes at -1.
const OVER: Band = { low: -1, high: null };
const UNDER: Band = { low: null, high: -1 };
const RANKS: Band = { low: null, high: null };

const series = (first: number, step: number, n: number): number[] =>
  Array.from({ length: n }, (_, i) => first + step * i);

const spread = (lo: number, hi: number, n: number): number[] | null => {
  if (hi - lo - 1 < n) return null;
  return Array.from(
    { length: n },
    (_, i) => lo + Math.floor(((i + 1) * (hi - lo)) / (n + 1)),
  );
};

// fit returns n rising values between lo and hi, or null when there is no room.
const fit = (lo: number | null, hi: number | null, n: number): number[] | null => {
  if (lo != null && hi != null) return spread(lo, hi, n);
  if (lo != null)
    return lo + GAP * n <= MAX ? series(lo + GAP, GAP, n) : spread(lo, MAX + 1, n);
  if (hi != null)
    return hi - GAP * n >= MIN ? series(hi - GAP * n, GAP, n) : spread(MIN - 1, hi, n);
  return series(-GAP * Math.floor(n / 2), GAP, n);
};

const room = (lo: number | null, hi: number | null, n: number): number =>
  lo == null || hi == null ? Infinity : hi - lo - 1 - n;

// settle gives each unplaced level a value between its neighbors. Where the neighbors
// leave no room, it takes in the nearest neighbors until there is room, and places them
// again. It returns the new value of each key whose value changes.
const settle = (
  levels: Level[],
  band: Band,
  current: ReadonlyMap<string, number>,
): Map<string, number> => {
  const values = levels.map((l) => l.value);
  const lowOf = (l: number): number | null => (l > 0 ? values[l - 1] : band.low);
  const highOf = (r: number): number | null =>
    r < values.length - 1 ? values[r + 1] : band.high;
  for (let start = 0; start < values.length; start++) {
    if (values[start] != null) continue;
    let l = start;
    let r = start;
    for (;;) {
      while (r < values.length - 1 && values[r + 1] == null) r++;
      const placed = fit(lowOf(l), highOf(r), r - l + 1);
      if (placed != null) {
        placed.forEach((v, i) => (values[l + i] = v));
        break;
      }
      const n = r - l + 2;
      const left = l > 0 ? room(lowOf(l - 1), highOf(r), n) : -Infinity;
      const right =
        r < values.length - 1 ? room(lowOf(l), highOf(r + 1), n) : -Infinity;
      if (left === -Infinity && right === -Infinity)
        throw new Error("[schematic] - no room to order the items");
      if (left > right || (left === right && band.low == null)) l--;
      else r++;
    }
    start = r;
  }
  const out = new Map<string, number>();
  levels.forEach(({ keys }, i) => {
    const value = values[i];
    if (value == null) return;
    for (const key of keys) if (current.get(key) !== value) out.set(key, value);
  });
  return out;
};

/**
 * @returns whether an order change moves the symbol or line that owns the config. Group
 * boxes keep their level under every symbol, and a junction draws with its lines.
 */
export const appliesTo = (config: ElementConfig): boolean =>
  !Node.isConfig(config) ||
  (config.variant !== Node.GroupBox.VARIANT && !Node.isJunction(config));

const isStacked = (n: schematic.Node): boolean => appliesTo(n.config);

/**
 * @returns the keys of the symbols from the bottom up, with LINES_LAYER between the
 * symbols under the lines and the symbols over them. Symbols at one level keep the
 * order of the nodes, as they draw. Group boxes and junctions are not in the stack.
 */
export const stackOf = (nodes: readonly schematic.Node[]): Layer[] => {
  const sorted = nodes
    .map((n, i) => ({ n, i }))
    .filter(({ n }) => isStacked(n))
    .sort((a, b) => a.n.zIndex - b.n.zIndex || a.i - b.i)
    .map(({ n }) => n);
  return [
    ...sorted.filter((n) => n.zIndex < 0).map((n) => n.key),
    LINES_LAYER,
    ...sorted.filter((n) => n.zIndex >= 0).map((n) => n.key),
  ];
};

// levelsOf joins neighbors that keep one value, so a tie stays a tie.
const levelsOf = (
  keys: string[],
  current: ReadonlyMap<string, number>,
  moved: ReadonlySet<string>,
): Level[] => {
  const levels: Level[] = [];
  for (const key of keys) {
    const value = moved.has(key) ? null : (current.get(key) ?? 0);
    const prev = levels.at(-1);
    if (value != null && prev?.value === value) prev.keys.push(key);
    else levels.push({ keys: [key], value });
  }
  return levels;
};

const symbolsOf = (layers: Layer[]): string[] => layers.filter((k) => k != null);

// settleStack places the moved symbols of a stack in the band each lands in.
const settleStack = (
  stack: Layer[],
  current: ReadonlyMap<string, number>,
  moved: ReadonlySet<string>,
): Map<string, number> => {
  const at = stack.indexOf(LINES_LAYER);
  const under = levelsOf(symbolsOf(stack.slice(0, at)), current, moved);
  const over = levelsOf(symbolsOf(stack.slice(at + 1)), current, moved);
  return new Map([...settle(under, UNDER, current), ...settle(over, OVER, current)]);
};

// unitOf returns the symbols that a one-step move passes with the key: the key's group
// directly inside scope, or its outermost group when the key is outside scope.
const unitOf = (
  key: string,
  parentOf: Map<string, string>,
  scope: string | null,
): string[] => {
  let top = key;
  for (let p = parentOf.get(key); p != null && p !== scope; p = parentOf.get(p))
    top = p;
  return Group.withMembers([top], parentOf);
};

interface StepPastParams {
  stack: Layer[];
  block: string[];
  rest: Layer[];
  selected: ReadonlySet<string>;
  parentOf: Map<string, string>;
  rectOf: (key: string) => box.Box;
  up: boolean;
}

// stepPast moves the block past the next symbol, group, or the lines that it overlaps.
const stepPast = ({
  stack,
  block,
  rest,
  selected,
  parentOf,
  rectOf,
  up,
}: StepPastParams): Layer[] => {
  const rects = block.map(rectOf);
  const overlaps = (k: Layer): boolean => {
    if (k == null) return true;
    const r = rectOf(k);
    return rects.some((m) => box.area(box.intersection(m, r)) > 0);
  };
  const top = [...selected].find((k) => !selected.has(parentOf.get(k) ?? ""));
  const scope = top == null ? null : (parentOf.get(top) ?? null);
  const index = new Map(stack.map((k, i) => [k, i]));
  const moving = new Set(block);
  const ends = block.map((k) => index.get(k) ?? 0);
  const step = up ? 1 : -1;
  for (let i = up ? Math.max(...ends) + 1 : Math.min(...ends) - 1; ; i += step) {
    if (i < 0 || i >= stack.length) return stack;
    const k = stack[i];
    if (k != null && moving.has(k)) continue;
    const unit: Layer[] =
      k == null
        ? [LINES_LAYER]
        : unitOf(k, parentOf, scope).filter((u) => index.has(u) && !moving.has(u));
    if (!unit.some(overlaps)) continue;
    const at = unit.map((u) => index.get(u) ?? 0);
    const anchor = stack[up ? Math.max(...at) : Math.min(...at)];
    const j = rest.indexOf(anchor) + (up ? 1 : 0);
    return [...rest.slice(0, j), ...block, ...rest.slice(j)];
  }
};

const symbolActions = (
  nodes: readonly schematic.Node[],
  keys: readonly string[],
  step: Step,
  rectOf: (key: string) => box.Box,
  pinned: ReadonlySet<string>,
): schematic.Action[] => {
  const nodeKeys = new Set(nodes.map((n) => n.key));
  const parentOf = Group.buildParentOf(nodes);
  const withMembers = Group.withMembers(
    keys.filter((k) => nodeKeys.has(k)),
    parentOf,
  );
  const selected = new Set(withMembers.filter((k) => !pinned.has(k)));
  const stack = stackOf(nodes);
  const block = symbolsOf(stack).filter((k) => selected.has(k));
  if (block.length === 0) return [];
  const moving = new Set(block);
  const rest = stack.filter((k) => k == null || !moving.has(k));
  let next: Layer[];
  if (step === "front") next = [...rest, ...block];
  else if (step === "back") next = [...block, ...rest];
  else
    next = stepPast({
      stack,
      block,
      rest,
      selected,
      parentOf,
      rectOf,
      up: step === "forward",
    });
  if (next.every((k, i) => k === stack[i])) return [];
  return restack({ nodes, stack: next, moved: moving });
};

export interface RestackParams {
  nodes: readonly schematic.Node[];
  /** stack is the new order of the symbols from the bottom up, with LINES_LAYER. */
  stack: Layer[];
  /** moved holds the symbols that change their place in the stack. */
  moved: ReadonlySet<string>;
}

/**
 * Places the moved symbols where the stack puts them, over the lines or under them.
 * @returns the actions that write z_index on the moved symbols, and on the neighbors
 * that leave no room between them.
 */
export const restack = ({ nodes, stack, moved }: RestackParams): schematic.Action[] => {
  const current = new Map(nodes.map((n) => [n.key, n.zIndex]));
  return [...settleStack(stack, current, moved)].map(([key, value]) =>
    schematic.set({ path: ["nodes", key, "zIndex"], value }),
  );
};

const lineActions = (
  edges: readonly schematic.Edge[],
  keys: readonly string[],
  step: Step,
  pinned: ReadonlySet<string>,
): schematic.Action[] => {
  const selected = new Set(keys.filter((k) => !pinned.has(k)));
  const moving = edges.filter((e) => selected.has(e.key));
  const others = edges.filter((e) => !selected.has(e.key));
  if (moving.length === 0 || others.length === 0) return [];
  const ranks = [...new Set(others.map((e) => e.zIndex))].sort((a, b) => a - b);
  const below = (rank: number): number => ranks.filter((r) => r < rank).length;
  // A slot is a space between ranks: slot s sits over ranks[s - 1] and under ranks[s].
  // A one-step move passes the next rank, and a tie counts as the next rank.
  const slotOf = (rank: number): number => {
    switch (step) {
      case "front":
        return ranks.length;
      case "back":
        return 0;
      case "forward":
        return Math.min(below(rank) + 1, ranks.length);
      case "backward":
        return Math.max(ranks.filter((r) => r <= rank).length - 1, 0);
    }
  };
  const levels: Level[] = [];
  for (let s = 0; s <= ranks.length; s++) {
    // Selected lines keep their order, and selected lines of one rank stay tied.
    const tied = new Map<number, string[]>();
    moving
      .filter((e) => slotOf(e.zIndex) === s)
      .sort((a, b) => a.zIndex - b.zIndex)
      .forEach((e) => tied.set(e.zIndex, [...(tied.get(e.zIndex) ?? []), e.key]));
    for (const [rank, tiedKeys] of tied) {
      const stays = !ranks.includes(rank) && below(rank) === s;
      levels.push({ keys: tiedKeys, value: stays ? rank : null });
    }
    if (s < ranks.length)
      levels.push({
        keys: others.filter((e) => e.zIndex === ranks[s]).map((e) => e.key),
        value: ranks[s],
      });
  }
  const current = new Map(edges.map((e) => [e.key, e.zIndex]));
  return [...settle(levels, RANKS, current)].map(([key, value]) =>
    schematic.set({ path: ["edges", key, "zIndex"], value }),
  );
};

export interface ActionsParams {
  /** doc is the schematic as it is now. */
  doc: schematic.Schematic;
  /** keys is the selection: symbols, groups, and lines. */
  keys: readonly string[];
  step: Step;
  /** rectOf returns the box a node draws in, for the overlap of a one-step move. */
  rectOf: (key: string) => box.Box;
}

/**
 * Orders the selection. A symbol goes to the front, to the back under the lines, or one
 * step past the next symbol, group, or the lines that it overlaps. A group moves as one
 * unit. A line goes over or under every other line, or one step past the next rank.
 * What a lock holds does not move: a locked symbol, and the symbols and lines of a
 * locked group.
 * @returns the actions that write z_index on the items that move, and on the neighbors
 * that leave no room between them. No actions when nothing moves.
 */
export const actions = ({
  doc,
  keys,
  step,
  rectOf,
}: ActionsParams): schematic.Action[] => {
  const pinned = Group.pinnedOf(doc.nodes, doc.edges);
  return [
    ...symbolActions(doc.nodes, keys, step, rectOf, pinned),
    ...lineActions(doc.edges, keys, step, pinned),
  ];
};

// kindOf returns the level that a symbol of the node's kind lands at: vessels and
// shapes under valves, instruments, and displays.
const kindOf = (node: schematic.Node): number =>
  Node.resolveSpec(node.config.variant).zIndex;

/**
 * Lands each symbol that the actions add over the lines, on top of the symbols of its
 * kind and of lower kinds. Group boxes and junctions keep their level. Run it on each
 * dispatch, so new, pasted, and duplicated symbols land on top.
 * @returns the actions, with z_index set on each added symbol and on the neighbors that
 * leave no room for it.
 */
export const stackNew = (
  current: schematic.Schematic,
  actions: schematic.Action[],
): schematic.Action[] => {
  if (!actions.some((a) => a.type === "set_node")) return actions;
  const existing = new Set(current.nodes.map((n) => n.key));
  const added = new Map<string, schematic.Node>();
  for (const a of actions)
    if (
      a.type === "set_node" &&
      !existing.has(a.setNode.node.key) &&
      !added.has(a.setNode.node.key) &&
      isStacked(a.setNode.node)
    )
      added.set(a.setNode.node.key, a.setNode.node);
  if (added.size === 0) return actions;
  const stack = stackOf(current.nodes);
  const kinds = new Map(
    current.nodes.map((n) => [n.key, isStacked(n) ? kindOf(n) : 0]),
  );
  const lines = stack.indexOf(LINES_LAYER);
  // Added symbols keep the order they had, as in a paste.
  const sorted = [...added.values()].sort((a, b) => a.zIndex - b.zIndex);
  for (const node of sorted) {
    const kind = kindOf(node);
    let at = lines + 1;
    for (let j = stack.length - 1; j > lines; j--) {
      const k = stack[j];
      if (k != null && (kinds.get(k) ?? 0) <= kind) {
        at = j + 1;
        break;
      }
    }
    stack.splice(at, 0, node.key);
    kinds.set(node.key, kind);
  }
  // The jacket sits immediately behind its vessel, even on a tank already in the
  // drawing. Let settleStack make space if the vessel has no free level below it.
  const jackets = sorted.filter(
    (n) =>
      n.parent != null &&
      n.config.variant === "tank" &&
      n.config.jacketCoverage != null,
  );
  if (jackets.length > 0) {
    const { next } = schematic.reduceAll(current, actions);
    const assemblies = new Set(
      next.nodes
        .filter((n) => n.config.variant === "group_box" && n.config.assembly)
        .map((n) => n.key),
    );
    for (const jacket of jackets) {
      if (!assemblies.has(jacket.parent!)) continue;
      const host = next.nodes.find(
        (n) =>
          n.parent === jacket.parent &&
          n.config.variant === "tank" &&
          n.config.jacketCoverage == null,
      );
      if (host == null || !stack.includes(host.key)) continue;
      stack.splice(stack.indexOf(jacket.key), 1);
      stack.splice(stack.indexOf(host.key), 0, jacket.key);
    }
  }
  const values = new Map(current.nodes.map((n) => [n.key, n.zIndex]));
  const placed = settleStack(stack, values, new Set(added.keys()));
  const replaced = new Set<string>();
  const out = actions.map((a) => {
    if (a.type !== "set_node") return a;
    const { node } = a.setNode;
    const zIndex = placed.get(node.key);
    if (zIndex == null) return a;
    replaced.add(node.key);
    return schematic.setNode({ node: { ...node, zIndex } });
  });
  for (const [key, value] of placed)
    if (!replaced.has(key))
      out.push(schematic.set({ path: ["nodes", key, "zIndex"], value }));
  return out;
};

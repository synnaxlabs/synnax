// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import type { Status } from "@synnaxlabs/lyra/status";
import { box, type direction, location, math, type xy } from "@synnaxlabs/x";

import type { ElementConfig } from "@/schematic/element";
import { Group } from "@/schematic/group";
import { Mirror } from "@/schematic/mirror";
import { Node } from "@/schematic/node";
import { Order } from "@/schematic/order";
import { Diagram } from "@/vis/diagram";

/** What the arrange commands can act on in a selection. */
export interface Targets {
  /** The selected symbols and groups that can move: those in no group or lock. */
  movable: string[];
  /** The selected symbols and groups in no group that a lock holds in place. */
  anchors: string[];
  /** Whether Align applies: an item can move, and a second can move or is an anchor. */
  alignable: boolean;
  /** Whether a selected symbol has an orientation to rotate. */
  rotatable: boolean;
  /** Whether a selected symbol can flip. */
  flippable: boolean;
  /** Whether a selected symbol or line can move up or down in the order. */
  orderable: boolean;
}

/**
 * @param configs - the configs of the selection.
 * @param pinned - the keys of the items that a lock holds in place.
 * @returns what the arrange commands can act on in the selection.
 */
export const targetsOf = (
  keys: readonly string[],
  configs: ReadonlyMap<string, ElementConfig>,
  parentOf: ReadonlyMap<string, string>,
  pinned: ReadonlySet<string>,
): Targets => {
  const outer = keys.filter((k) => {
    const cfg = configs.get(k);
    return cfg != null && Node.isConfig(cfg) && !parentOf.has(k);
  });
  const movable = outer.filter((k) => !pinned.has(k));
  // A locked item never moves, but other items can align to it.
  const anchors = outer.filter((k) => pinned.has(k));
  // Grouped members turn in place, so they rotate when they cannot move alone.
  const free = [...configs].flatMap(([k, cfg]) => (pinned.has(k) ? [] : [cfg]));
  return {
    movable,
    anchors,
    alignable: movable.length >= 2 || (movable.length === 1 && anchors.length > 0),
    rotatable: free.some(
      (cfg) => Node.isConfig(cfg) && "orientation" in cfg && cfg.orientation != null,
    ),
    flippable: free.some(Mirror.appliesTo),
    orderable: free.some(Order.appliesTo),
  };
};

/** The gap that the items share along each direction, or null where they share none. */
export type Gaps = Record<direction.Direction, number | null>;

export const NO_GAPS: Gaps = { x: null, y: null };

interface Operations {
  alignTo: (loc: location.Outer) => schematic.Action[];
  alignAlong: (dir: direction.Direction) => schematic.Action[];
  distribute: (dir: direction.Direction) => schematic.Action[];
  rotateEach: (dir: direction.Angular) => schematic.Action[];
  rotateTogether: (dir: direction.Angular) => schematic.Action[];
  /** Turns the selection together when two or more items can move, else each item. */
  rotate: (dir: direction.Angular) => schematic.Action[];
}

const COMMANDS = {
  alignLeft: (op) => op.alignTo("left"),
  alignCenter: (op) => op.alignAlong("y"),
  alignRight: (op) => op.alignTo("right"),
  alignTop: (op) => op.alignTo("top"),
  alignMiddle: (op) => op.alignAlong("x"),
  alignBottom: (op) => op.alignTo("bottom"),
  spaceAcross: (op) => op.distribute("x"),
  spaceDown: (op) => op.distribute("y"),
  rotateRight: (op) => op.rotate("clockwise"),
  rotateLeft: (op) => op.rotate("counterclockwise"),
  rotateEachRight: (op) => op.rotateEach("clockwise"),
  rotateEachLeft: (op) => op.rotateEach("counterclockwise"),
  rotateTogetherRight: (op) => op.rotateTogether("clockwise"),
  rotateTogetherLeft: (op) => op.rotateTogether("counterclockwise"),
} as const satisfies Record<string, (op: Operations) => schematic.Action[]>;

/** A command that moves or turns the symbols of a selection. */
export type Command = keyof typeof COMMANDS;

/** One step of a drag that changes every gap. */
export interface Spread {
  /** The gap that the step sets. */
  gap: number;
  actions: schematic.Action[];
}

/** A selection to arrange. Each operation returns the actions that carry it out. */
export interface Selection {
  run: (command: Command) => schematic.Action[];
  /** Places the items that can move with the gap between neighbors, from the anchor. */
  setGap: (dir: direction.Direction, gap: number) => schematic.Action[];
  /**
   * Starts a drag that changes every gap, from `from` or from the average gap.
   * @returns a function that changes the gaps by its argument.
   */
  beginSpread: (dir: direction.Direction, from?: number) => (change: number) => Spread;
  /**
   * Measures each item once.
   * @returns the gap that the items share along each direction, null where the gaps
   * differ by more than one grid step, and null along both when there are fewer than
   * two items or when one is not drawn.
   */
  sharedGaps: () => Gaps;
}

export interface SelectParams {
  doc: schematic.Schematic;
  keys: readonly string[];
  /** The node that the person points at, which stays still, if selected. */
  pointed?: string | null;
  /**
   * @returns how the canvas draws a node at the position. With labels, the box spans
   * the labels of the node too, which can lift its top above the position.
   * @throws {Error} if the canvas does not draw the node.
   */
  layoutOf: (key: string, position: xy.XY, labels: boolean) => Diagram.NodeLayout;
  /** Takes the error of a node that the canvas does not draw. The rest still move. */
  handleError: Status.ErrorHandler;
}

/** @returns the selection of the keys in the schematic, to arrange. */
export const select = ({
  doc,
  keys,
  pointed,
  layoutOf,
  handleError,
}: SelectParams): Selection => {
  const nodes = new Map(doc.nodes.map((n) => [n.key, n]));
  const configs = new Map(
    keys.flatMap((k) => {
      const node = nodes.get(k);
      return node == null ? [] : [[k, node.config] as const];
    }),
  );
  const parentOf = Group.buildParentOf(doc.nodes);
  const pinned = Group.pinnedOf(doc.nodes, doc.edges);
  // Grouped symbols never move alone: boxes align, the dispatch fans out to members.
  const { movable, anchors } = targetsOf(keys, configs, parentOf, pinned);

  // The anchor stays still: the item that the person points at, else a locked item. A
  // free item anchors only when another free item can align to it.
  const root = pointed == null ? null : Group.rootOf(parentOf, pointed);
  const canAnchor =
    root != null &&
    (anchors.includes(root) || (movable.includes(root) && movable.length > 1));
  const anchor = canAnchor ? root : anchors.at(0);

  const layoutAt = (key: string, labels: boolean): Diagram.NodeLayout | null => {
    const node = nodes.get(key);
    return node == null ? null : layoutOf(key, node.position, labels);
  };
  const measure = (from: string[], labels: boolean): Diagram.NodeLayout[] =>
    from.flatMap((key) => {
      try {
        return layoutAt(key, labels) ?? [];
      } catch (e) {
        handleError(e, `Failed to ${labels ? "space" : "align"} symbols`);
        return [];
      }
    });

  const place = (layouts: Diagram.NodeLayout[]): schematic.Action[] =>
    layouts
      .filter(({ key }) => movable.includes(key))
      .map(({ key, box: b }) =>
        schematic.setNodePosition({ key, position: box.topLeft(b) }),
      );

  // Moves the layouts as they draw with their labels, then puts each symbol back where
  // its label lifted it from.
  const space = (
    layouts: Diagram.NodeLayout[],
    move: (layouts: Diagram.NodeLayout[]) => void,
  ): schematic.Action[] => {
    const next = layouts.map((l) => l.clone());
    move([...next]);
    for (const [i, { key, box: b }] of layouts.entries()) {
      const lift = (nodes.get(key)?.position.y ?? 0) - box.top(b);
      next[i].box = box.translate(next[i].box, "y", lift);
    }
    return place(next);
  };

  const align = (move: (layouts: Diagram.NodeLayout[]) => void): schematic.Action[] => {
    // Align measures a locked anchor too, so that the others align to it.
    const aligned =
      anchor == null || movable.includes(anchor) ? movable : [...movable, anchor];
    const layouts = measure(aligned, false);
    const at = layouts.find((l) => l.key === anchor)?.box;
    move(layouts);
    if (anchor != null && at != null)
      Diagram.keepStill(layouts, anchor, box.topLeft(at));
    return place(layouts);
  };

  // A turn moves a symbol, so it skips what a lock holds.
  const rotateEach = (dir: direction.Angular): schematic.Action[] =>
    [...configs].flatMap(([key, base]) => {
      if (pinned.has(key) || !("orientation" in base) || base.orientation == null)
        return [];
      const orientation = location.rotate(base.orientation, dir);
      return schematic.setChanged({ key, base, next: { ...base, orientation } });
    });
  const rotateTogether = (dir: direction.Angular): schematic.Action[] => [
    ...place(Diagram.rotateNodesAroundCenter(measure(movable, false), dir)),
    ...rotateEach(dir),
  ];

  const operations: Operations = {
    alignTo: (loc) => align((ls) => Diagram.alignNodesToLocation(ls, loc)),
    alignAlong: (dir) => align((ls) => Diagram.alignNodesAlongDirection(ls, dir)),
    distribute: (dir) =>
      space(measure(movable, true), (ls) =>
        Diagram.distributeNodes(ls, dir, Diagram.snap.GRID),
      ),
    rotateEach,
    rotateTogether,
    rotate: movable.length >= 2 ? rotateTogether : rotateEach,
  };

  return {
    run: (command) => COMMANDS[command](operations),
    setGap: (dir, gap) =>
      space(measure(movable, true), (ls) => Diagram.stackNodes(ls, dir, gap, anchor)),
    beginSpread: (dir, from) => {
      const layouts = measure(movable, true);
      const gaps = Diagram.gapsOf(layouts, dir);
      const base = from ?? (gaps.length === 0 ? 0 : math.sum(gaps) / gaps.length);
      return (change) => ({
        gap: base + change,
        actions: space(layouts, (ls) =>
          Diagram.stackNodes(ls, dir, Diagram.spreadGaps(gaps, base, change), anchor),
        ),
      });
    },
    sharedGaps: () => {
      if (movable.length < 2) return NO_GAPS;
      let layouts: Diagram.NodeLayout[];
      // A symbol that is not drawn has no size, so the selection has no gap to show.
      try {
        layouts = movable.flatMap((key) => layoutAt(key, true) ?? []);
      } catch {
        return NO_GAPS;
      }
      return { x: Diagram.sharedGap(layouts, "x"), y: Diagram.sharedGap(layouts, "y") };
    },
  };
};

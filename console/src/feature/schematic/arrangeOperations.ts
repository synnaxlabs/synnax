// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { query, schematic } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { Diagram, Schematic, Synnax } from "@synnaxlabs/pluto";
import { box, type direction, location, math, xy } from "@synnaxlabs/x";

import { lineEndOf, spacingLayoutOf } from "@/feature/schematic/arrangeGeometry";
import { Session } from "@/session";

/** @returns the configs without the items that a lock holds in place. */
const removePinned = (
  configs: Map<string, Schematic.ElementConfig>,
  pinned: ReadonlySet<string>,
): Map<string, Schematic.ElementConfig> => {
  if (pinned.size === 0) return configs;
  const m = new Map(configs);
  pinned.forEach((k) => m.delete(k));
  return m;
};

/** What the arrange commands can act on in a selection. */
export interface Arrangeable {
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
export const arrangeableOf = (
  keys: string[],
  configs: Map<string, Schematic.ElementConfig>,
  parentOf: Map<string, string>,
  pinned: ReadonlySet<string>,
): Arrangeable => {
  const outer = keys.filter((k) => {
    const cfg = configs.get(k);
    return cfg != null && Schematic.Node.isConfig(cfg) && !parentOf.has(k);
  });
  const movable = outer.filter((k) => !pinned.has(k));
  // A locked item never moves, but other items can align to it.
  const anchors = outer.filter((k) => pinned.has(k));
  const alignable = movable.length >= 2 || (movable.length === 1 && anchors.length > 0);
  // Grouped members turn in place, so they rotate when they cannot move alone.
  const rotatable = [...removePinned(configs, pinned).values()].some(
    (cfg) =>
      Schematic.Node.isConfig(cfg) && "orientation" in cfg && cfg.orientation != null,
  );
  // Order changes and flips skip what a lock holds.
  const free = [...removePinned(configs, pinned).values()];
  const flippable = free.some(Schematic.Mirror.appliesTo);
  const orderable = free.some(Schematic.Order.appliesTo);
  return { movable, anchors, alignable, rotatable, flippable, orderable };
};

/** The gap that the items share along each direction, or null where they share none. */
export type Gaps = Record<direction.Direction, number | null>;

const NO_GAPS: Gaps = { x: null, y: null };

/** The arrange operations on one selection. */
export interface Operations {
  alignTo: (loc: location.Outer) => void;
  alignAlong: (dir: direction.Direction) => void;
  distribute: (dir: direction.Direction) => void;
  rotateEach: (dir: direction.Angular) => void;
  rotateTogether: (dir: direction.Angular) => void;
  /** Turns the selection together when two or more items can move, else each item. */
  rotate: (dir: direction.Angular) => void;
  /** Places the items that can move with the gap between neighbors, from the anchor. */
  setGap: (dir: direction.Direction, gap: number) => void;
  /**
   * Starts a drag that changes every gap, from `from` or from the average gap.
   * @returns a function that changes the gaps by its argument and returns the gap.
   */
  beginSpread: (dir: direction.Direction, from?: number) => (change: number) => number;
  /**
   * Measures each item once.
   * @returns the gap that the items share along each direction, null where the gaps
   * differ by more than one grid step, and null along both when there are fewer than
   * two items or when one is not drawn.
   */
  sharedGaps: () => Gaps;
  /** Moves symbols so that the lines in or leaving the selection run straight. */
  straighten: () => void;
}

interface OperationsParams {
  doc: schematic.Schematic;
  configs: Record<string, Schematic.ElementConfig>;
  keys: string[];
  /** The node that the person points at, which stays still, if selected. */
  pointed?: string | null;
  zoom: number;
  dispatch: (actions: schematic.Action[]) => void;
  handleError: Status.ErrorHandler;
}

const createOperations = ({
  doc,
  configs,
  keys,
  pointed,
  zoom,
  dispatch,
  handleError,
}: OperationsParams): Operations => {
  const nodesByKey = new Map(doc.nodes.map((n) => [n.key, n]));
  const parentOf = Schematic.Group.buildParentOf(doc.nodes);
  const selected = new Map<string, Schematic.ElementConfig>();
  keys.forEach((k) => {
    const cfg = configs[k];
    if (cfg != null) selected.set(k, cfg);
  });
  const pinned = Schematic.Group.pinnedOf(doc.nodes, doc.edges);
  // A turn moves a symbol, so it skips what a lock holds.
  const turnable = removePinned(selected, pinned);
  // Grouped symbols never move alone: boxes align, the dispatch fans out to members.
  const { movable, anchors } = arrangeableOf(keys, selected, parentOf, pinned);

  // The anchor stays still: the item that the person points at, else a locked item. A
  // free item anchors only when another free item can align to it.
  const pointedRoot =
    pointed == null ? null : Schematic.Group.rootOf(parentOf, pointed);
  const anchor =
    pointedRoot != null &&
    (anchors.includes(pointedRoot) ||
      (movable.includes(pointedRoot) && movable.length > 1))
      ? pointedRoot
      : anchors.at(0);
  // Align measures a locked anchor too, so that the others align to it.
  const aligned =
    anchor == null || movable.includes(anchor) ? movable : [...movable, anchor];

  const getLayoutsForAlignment = (from: string[]): Diagram.NodeLayout[] =>
    from
      .map((nodeKey) => {
        const node = nodesByKey.get(nodeKey);
        if (node == null) return null;
        try {
          return Diagram.measureNode(nodeKey, node.position, zoom);
        } catch (e) {
          handleError(e, "Failed to align symbols");
        }
        return null;
      })
      .filter((el) => el !== null);

  const getLayoutsForDistribution = (): {
    layouts: Diagram.NodeLayout[];
    adjustPosition: (key: string, pos: xy.XY) => xy.XY;
  } => {
    const topOffsets = new Map<string, number>();
    const layouts = movable
      .map((nodeKey) => {
        const node = nodesByKey.get(nodeKey);
        if (node == null) return null;
        try {
          const { layout, lift } = spacingLayoutOf(nodeKey, node.position, zoom);
          topOffsets.set(nodeKey, lift);
          return layout;
        } catch (e) {
          handleError(e, "Failed to space symbols");
        }
        return null;
      })
      .filter((el) => el !== null);

    const adjustPosition = (key: string, pos: xy.XY): xy.XY => {
      const topOffset = topOffsets.get(key) ?? 0;
      return xy.translate(pos, { x: 0, y: topOffset });
    };
    return { layouts, adjustPosition };
  };

  const nodePositionActions = (layouts: Diagram.NodeLayout[]): schematic.Action[] =>
    layouts
      .filter((n) => movable.includes(n.key))
      .map((n) =>
        schematic.setNodePosition({ key: n.key, position: box.topLeft(n.box) }),
      );

  const applyNodePositions = (layouts: Diagram.NodeLayout[]): void => {
    const actions = nodePositionActions(layouts);
    if (actions.length > 0) dispatch(actions);
  };

  const rotateOrientationActions = (dir: direction.Angular): schematic.Action[] => {
    const updates: schematic.SetChangedArgs[] = [];
    turnable.forEach((base, key) => {
      if (!("orientation" in base) || base.orientation == null) return;
      const orientation = location.rotate(base.orientation, dir);
      updates.push({ key, base, next: { ...base, orientation } });
    });
    return updates.flatMap(schematic.setChanged);
  };

  const rotateEach = (dir: direction.Angular): void => {
    const actions = rotateOrientationActions(dir);
    if (actions.length > 0) dispatch(actions);
  };

  const rotateTogether = (dir: direction.Angular): void => {
    const actions = [
      ...nodePositionActions(
        Diagram.rotateNodesAroundCenter(getLayoutsForAlignment(movable), dir),
      ),
      ...rotateOrientationActions(dir),
    ];
    if (actions.length > 0) dispatch(actions);
  };

  const alignWith = (align: (layouts: Diagram.NodeLayout[]) => void): void => {
    const layouts = getLayoutsForAlignment(aligned);
    const at = layouts.find((l) => l.key === anchor)?.box;
    align(layouts);
    if (anchor != null && at != null)
      Diagram.keepStill(layouts, anchor, box.topLeft(at));
    applyNodePositions(layouts);
  };

  // Puts the symbol back where its label lifted it from.
  const placeSpaced = (
    layouts: Diagram.NodeLayout[],
    adjustPosition: (key: string, pos: xy.XY) => xy.XY,
  ): void =>
    applyNodePositions(
      layouts.map(
        (n) =>
          new Diagram.NodeLayout(
            n.key,
            box.construct(adjustPosition(n.key, box.topLeft(n.box)), box.dims(n.box)),
            n.handles,
          ),
      ),
    );

  const beginSpread = (
    dir: direction.Direction,
    from?: number,
  ): ((change: number) => number) => {
    const { layouts, adjustPosition } = getLayoutsForDistribution();
    const gaps = Diagram.gapsOf(layouts, dir);
    const base = from ?? (gaps.length === 0 ? 0 : math.sum(gaps) / gaps.length);
    return (change) => {
      const next = layouts.map((l) => l.clone());
      Diagram.stackNodes(next, dir, Diagram.spreadGaps(gaps, base, change), anchor);
      placeSpaced(next, adjustPosition);
      return base + change;
    };
  };

  const sharedGaps = (): Gaps => {
    if (movable.length < 2) return NO_GAPS;
    const layouts: Diagram.NodeLayout[] = [];
    for (const key of movable) {
      const node = nodesByKey.get(key);
      if (node == null) return NO_GAPS;
      // A symbol that is not drawn has no size, so the selection has no gap to show.
      try {
        layouts.push(spacingLayoutOf(key, node.position, zoom).layout);
      } catch {
        return NO_GAPS;
      }
    }
    return { x: Diagram.sharedGap(layouts, "x"), y: Diagram.sharedGap(layouts, "y") };
  };

  const straighten = (): void => {
    const roots = new Set(
      keys
        .filter((k) => !pinned.has(k))
        .map((k) => Schematic.Group.rootOf(parentOf, k)),
    );
    const degree = new Map<string, number>();
    doc.edges.forEach((e) =>
      [e.source.node, e.target.node].forEach((n) => {
        const root = Schematic.Group.rootOf(parentOf, n);
        degree.set(root, (degree.get(root) ?? 0) + 1);
      }),
    );
    const endOf = (end: schematic.Handle): Diagram.LineEnd | null => {
      const node = nodesByKey.get(end.node);
      if (node == null) return null;
      const mover = Schematic.Group.rootOf(parentOf, end.node);
      return lineEndOf(end, mover, node.position, zoom);
    };
    const straightenable = Schematic.Group.straightenableOf(
      keys,
      doc.edges,
      parentOf,
      pinned,
    );
    const lines: Diagram.StraightenLinesParams["lines"] = [];
    try {
      for (const e of straightenable) {
        const source = endOf(e.source);
        const target = endOf(e.target);
        if (source != null && target != null) lines.push({ source, target });
      }
    } catch (e) {
      handleError(e, "Failed to straighten lines");
      return;
    }
    const moves = Diagram.straightenLines({
      lines,
      selected: roots,
      fixed: pinned,
      degree,
    });
    const actions = [...moves].flatMap(([key, shift]) => {
      const node = nodesByKey.get(key);
      if (node == null) return [];
      return schematic.setNodePosition({
        key,
        position: xy.translate(node.position, shift),
      });
    });
    if (actions.length > 0) dispatch(actions);
  };

  return {
    alignTo: (loc) => alignWith((ls) => Diagram.alignNodesToLocation(ls, loc)),
    alignAlong: (dir) => alignWith((ls) => Diagram.alignNodesAlongDirection(ls, dir)),
    distribute: (dir) => {
      const { layouts, adjustPosition } = getLayoutsForDistribution();
      placeSpaced(
        Diagram.distributeNodes(layouts, dir, Diagram.snap.GRID),
        adjustPosition,
      );
    },
    rotateEach,
    rotateTogether,
    rotate: (dir) => (movable.length >= 2 ? rotateTogether(dir) : rotateEach(dir)),
    setGap: (dir, gap) => {
      const { layouts, adjustPosition } = getLayoutsForDistribution();
      placeSpaced(Diagram.stackNodes(layouts, dir, gap, anchor), adjustPosition);
    },
    beginSpread,
    sharedGaps,
    straighten,
  };
};

/**
 * @returns a function that builds the arrange operations on the given keys of the
 * schematic in scope, or null while the schematic is not loaded. It reads the
 * schematic when it runs, so its caller does not re-render when the schematic changes.
 * The pointed node stays still when it is in the selection.
 */
export const useOperations = (): ((
  keys: string[],
  pointed?: string | null,
) => Operations | null) => {
  const client = Synnax.use();
  const key = Schematic.useKey();
  const dispatch = Schematic.useSingleDispatch();
  const getViewport = Session.Schematic.useGetViewport();
  const handleError = Status.useErrorHandler();
  return (keys, pointed) => {
    if (client == null) return null;
    const doc = client.schematics.watch(key).getCached();
    if (!query.isLive(doc)) return null;
    return createOperations({
      doc,
      configs: client.schematics.configsOf(doc),
      keys,
      pointed,
      zoom: getViewport({ key }).zoom,
      dispatch,
      handleError,
    });
  };
};

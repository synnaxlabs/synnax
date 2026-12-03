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
import type { Triggers } from "@synnaxlabs/lyra/triggers";
import { Diagram, Schematic, Synnax } from "@synnaxlabs/pluto";
import { box, type dimensions, type direction, location, xy } from "@synnaxlabs/x";

import { Session } from "@/session";

/** A command that moves or turns the symbols of a selection. */
export type Command =
  | "alignLeft"
  | "alignCenter"
  | "alignRight"
  | "alignTop"
  | "alignMiddle"
  | "alignBottom"
  | "spaceAcross"
  | "spaceDown"
  | "rotateRight"
  | "rotateLeft"
  | "rotateEachRight"
  | "rotateEachLeft"
  | "rotateTogetherRight"
  | "rotateTogetherLeft";

/** A command that moves a selection up or down in the order things draw in. */
type OrderCommand = "bringToFront" | "bringForward" | "sendBackward" | "sendToBack";

/** A command that flips a selection. */
type FlipCommand = "flipHorizontal" | "flipVertical";

/** A command that the canvas runs: an arrange command, an order change, or a flip. */
export type CanvasCommand = Command | OrderCommand | FlipCommand;

/** The keys of the arrange commands. The canvas binds them, and the menu shows them. */
export const TRIGGERS = {
  rotateRight: ["R"],
  rotateLeft: ["Shift", "R"],
  alignLeft: ["Alt", "A"],
  alignCenter: ["Alt", "H"],
  alignRight: ["Alt", "D"],
  alignTop: ["Alt", "W"],
  alignMiddle: ["Alt", "V"],
  alignBottom: ["Alt", "S"],
  spaceAcross: ["Alt", "Shift", "H"],
  spaceDown: ["Alt", "Shift", "V"],
  flipHorizontal: ["Shift", "H"],
  flipVertical: ["Shift", "V"],
  bringToFront: ["BracketRight"],
  bringForward: ["Alt", "BracketRight"],
  sendBackward: ["Alt", "BracketLeft"],
  sendToBack: ["BracketLeft"],
} satisfies Partial<Record<CanvasCommand, Triggers.Trigger>>;

/** @returns the configs without the members of locked groups. */
export const removeShielded = (
  configs: Map<string, Schematic.ElementConfig>,
  parentOf: Map<string, string>,
  locked: ReadonlySet<string>,
): Map<string, Schematic.ElementConfig> => {
  const shielded = Schematic.Group.shielded([...configs.keys()], parentOf, locked);
  if (shielded.size === 0) return configs;
  const m = new Map(configs);
  shielded.forEach((k) => m.delete(k));
  return m;
};

/** What the arrange commands can act on in a selection. */
export interface Arrangeable {
  /** The selected symbols and groups that can move: those in no group. */
  movable: string[];
  /** Whether a selected symbol has an orientation to rotate. */
  rotatable: boolean;
  /** Whether a selected symbol can flip. */
  flippable: boolean;
  /** Whether a selected symbol or line can move up or down in the order. */
  orderable: boolean;
}

/**
 * @param configs - the configs of the selection.
 * @param locked - the keys of the locked nodes.
 * @returns what the arrange commands can act on in the selection.
 */
export const arrangeableOf = (
  keys: string[],
  configs: Map<string, Schematic.ElementConfig>,
  parentOf: Map<string, string>,
  locked: ReadonlySet<string>,
): Arrangeable => {
  const movable = keys.filter((k) => {
    const cfg = configs.get(k);
    return cfg != null && Schematic.Node.isConfig(cfg) && !parentOf.has(k);
  });
  // Grouped members turn in place, so they rotate when they cannot move alone.
  const rotatable = [...removeShielded(configs, parentOf, locked).values()].some(
    (cfg) =>
      Schematic.Node.isConfig(cfg) && "orientation" in cfg && cfg.orientation != null,
  );
  // Order changes and flips skip a locked symbol.
  const free = [...removeShielded(configs, parentOf, locked)]
    .filter(([k]) => !locked.has(k))
    .map(([, cfg]) => cfg);
  const flippable = free.some(Schematic.Mirror.appliesTo);
  const orderable = free.some(Schematic.Order.appliesTo);
  return { movable, rotatable, flippable, orderable };
};

interface Operations {
  alignTo: (loc: location.Outer) => void;
  alignAlong: (dir: direction.Direction) => void;
  distribute: (dir: direction.Direction) => void;
  rotateEach: (dir: direction.Angular) => void;
  rotateTogether: (dir: direction.Angular) => void;
  /** Turns the selection together when two or more items can move, else each item. */
  rotate: (dir: direction.Angular) => void;
}

const COMMANDS: Record<Command, (op: Operations) => void> = {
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
};

const handleLayouts = (
  nodeEl: Element,
  nodeElBox: box.Box,
  zoom: number,
): Diagram.HandleLayout[] => {
  const handleEls = nodeEl.getElementsByClassName("react-flow__handle");
  return Array.from(handleEls).map((el) => {
    const pos = box.center(box.construct(el));
    const dist = xy.scale(xy.sub(pos, box.topLeft(nodeElBox)), 1 / zoom);
    const match = el.className.match(/react-flow__handle-(\w+)/);
    if (match == null) throw new Error("Cannot find the handle orientation.");
    const orientation = location.outerZ.parse(match[1]);
    return new Diagram.HandleLayout(dist, orientation);
  });
};

interface OperationsParams {
  doc: schematic.Schematic;
  configs: Record<string, Schematic.ElementConfig>;
  keys: string[];
  zoom: number;
  dispatch: (actions: schematic.Action[]) => void;
  handleError: Status.ErrorHandler;
}

const createOperations = ({
  doc,
  configs,
  keys,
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
  const locked = Schematic.Group.lockedOf(doc.nodes);
  const editableByKey = removeShielded(selected, parentOf, locked);
  // Grouped symbols never move alone: boxes align, the dispatch fans out to members.
  const { movable } = arrangeableOf(keys, selected, parentOf, locked);

  const getLayoutsForAlignment = (): Diagram.NodeLayout[] =>
    movable
      .map((nodeKey) => {
        const node = nodesByKey.get(nodeKey);
        if (node == null) return null;
        try {
          const nodeEl = Diagram.selectNode(nodeKey);
          const nodeElBox = box.construct(nodeEl);
          const rect = nodeEl.getBoundingClientRect();
          const actualDims: dimensions.Dimensions = {
            width: rect.width / zoom,
            height: rect.height / zoom,
          };
          const nodeBox = box.construct(node.position, actualDims);
          return new Diagram.NodeLayout(
            nodeKey,
            nodeBox,
            handleLayouts(nodeEl, nodeElBox, zoom),
          );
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
          const nodeEl = Diagram.selectNode(nodeKey);
          const nodeElBox = box.construct(nodeEl);
          const rect = nodeEl.getBoundingClientRect();

          const gridItems = nodeEl.querySelectorAll(".pluto-grid__item");
          let minTop = rect.top;
          let maxBottom = rect.bottom;
          gridItems.forEach((item) => {
            const itemRect = item.getBoundingClientRect();
            minTop = Math.min(minTop, itemRect.top);
            maxBottom = Math.max(maxBottom, itemRect.bottom);
          });

          const actualDims = {
            width: rect.width / zoom,
            height: (maxBottom - minTop) / zoom,
          };

          const topExtension = (rect.top - minTop) / zoom;
          topOffsets.set(nodeKey, topExtension);
          const adjustedPosition = xy.translate(node.position, {
            x: 0,
            y: -topExtension,
          });

          const nodeBox = box.construct(adjustedPosition, actualDims);
          return new Diagram.NodeLayout(
            nodeKey,
            nodeBox,
            handleLayouts(nodeEl, nodeElBox, zoom),
          );
        } catch (e) {
          handleError(e, "Failed to distribute symbols");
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
    layouts.map((n) =>
      schematic.setNodePosition({ key: n.key, position: box.topLeft(n.box) }),
    );

  const applyNodePositions = (layouts: Diagram.NodeLayout[]): void => {
    const actions = nodePositionActions(layouts);
    if (actions.length > 0) dispatch(actions);
  };

  const rotateOrientationActions = (dir: direction.Angular): schematic.Action[] => {
    const updates: schematic.SetChangedArgs[] = [];
    editableByKey.forEach((base, key) => {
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
        Diagram.rotateNodesAroundCenter(getLayoutsForAlignment(), dir),
      ),
      ...rotateOrientationActions(dir),
    ];
    if (actions.length > 0) dispatch(actions);
  };

  return {
    alignTo: (loc) =>
      applyNodePositions(Diagram.alignNodesToLocation(getLayoutsForAlignment(), loc)),
    alignAlong: (dir) =>
      applyNodePositions(
        Diagram.alignNodesAlongDirection(getLayoutsForAlignment(), dir),
      ),
    distribute: (dir) => {
      const { layouts, adjustPosition } = getLayoutsForDistribution();
      const distributed = Diagram.distributeNodes(layouts, dir);
      applyNodePositions(
        distributed.map(
          (n) =>
            new Diagram.NodeLayout(
              n.key,
              box.construct(adjustPosition(n.key, box.topLeft(n.box)), box.dims(n.box)),
              n.handles,
            ),
        ),
      );
    },
    rotateEach,
    rotateTogether,
    rotate: (dir) => (movable.length >= 2 ? rotateTogether(dir) : rotateEach(dir)),
  };
};

/**
 * @returns a function that runs an arrange command on the given keys of the schematic
 * in scope. It reads the schematic when it runs, so its caller does not re-render when
 * the schematic changes.
 */
export const useArrange = (): ((command: Command, keys: string[]) => void) => {
  const client = Synnax.use();
  const key = Schematic.useKey();
  const dispatch = Schematic.useSingleDispatch();
  const getViewport = Session.Schematic.useGetViewport();
  const handleError = Status.useErrorHandler();
  return (command, keys) => {
    if (client == null) return;
    const doc = client.schematics.watch(key).getCached();
    if (!query.isLive(doc)) return;
    COMMANDS[command](
      createOperations({
        doc,
        configs: client.schematics.configsOf(doc),
        keys,
        zoom: getViewport({ key }).zoom,
        dispatch,
        handleError,
      }),
    );
  };
};

const ORDER_STEPS: Record<OrderCommand, Schematic.Order.Step> = {
  bringToFront: "front",
  bringForward: "forward",
  sendBackward: "backward",
  sendToBack: "back",
};

const FLIP_DIRECTIONS: Record<FlipCommand, direction.Direction> = {
  flipHorizontal: "x",
  flipVertical: "y",
};

const isOrder = (command: CanvasCommand): command is OrderCommand =>
  command in ORDER_STEPS;

const isFlip = (command: CanvasCommand): command is FlipCommand =>
  command in FLIP_DIRECTIONS;

/**
 * @returns a function that runs a canvas command on the given keys of the schematic in
 * scope. Render inside the schematic, since an order change and a flip read where the
 * symbols draw.
 */
export const useCanvasArrange = (): ((
  command: CanvasCommand,
  keys: string[],
) => void) => {
  const arrange = useArrange();
  const order = Schematic.useOrder();
  const flip = Schematic.useFlip();
  return (command, keys) => {
    if (isOrder(command)) order(keys, ORDER_STEPS[command]);
    else if (isFlip(command)) flip(keys, FLIP_DIRECTIONS[command]);
    else arrange(command, keys);
  };
};

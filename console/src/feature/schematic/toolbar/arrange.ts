// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { Diagram, Schematic } from "@synnaxlabs/pluto";
import { box, type dimensions, type direction, location, xy } from "@synnaxlabs/x";

import { Session } from "@/session";

/** @returns the configs without the members of locked groups. */
export const removeShielded = (
  configs: Map<string, Schematic.ElementConfig>,
  parentOf: Map<string, string>,
): Map<string, Schematic.ElementConfig> => {
  const shielded = Schematic.Group.shielded(
    [...configs.keys()],
    parentOf,
    Object.fromEntries(configs),
  );
  if (shielded.size === 0) return configs;
  const m = new Map(configs);
  shielded.forEach((k) => m.delete(k));
  return m;
};

export interface Arrange {
  /** The selected symbols and groups that can move: those in no group. */
  movable: string[];
  /** Whether a selected symbol has an orientation to rotate. */
  rotatable: boolean;
  handleAlignToLocation: (loc: location.Outer) => void;
  handleAlignAlongDirection: (dir: direction.Direction) => void;
  handleDistribute: (dir: direction.Direction) => void;
  /** Turns each symbol in place. */
  handleRotateIndividual: (dir: direction.Angular) => void;
  /** Turns the selection as a whole around its center. */
  handleRotateGroup: (dir: direction.Angular) => void;
  /** Turns the selection as a whole when two or more items can move, else in place. */
  handleRotate: (dir: direction.Angular) => void;
}

/**
 * The arrange actions on the keys of a schematic selection, shared by the Properties
 * tab, the canvas menu, and the canvas keys.
 */
export const useArrange = (keys: string[]): Arrange => {
  const schematicKey = Schematic.useKey();
  const handleError = Status.useErrorHandler();
  const configByKey = Schematic.useConfigs({ keys });
  const selectedNodes = Schematic.useNodes({ keys });
  const dispatch = Schematic.useSingleDispatch();
  const getViewport = Session.Schematic.useGetViewport();
  const parentOf = Schematic.useParentOf();
  const nodesByKey = new Map(selectedNodes.map((n) => [n.key, n]));
  // Grouped symbols never move alone: boxes align, the dispatch fans out to members.
  const movable = keys.filter((k) => nodesByKey.has(k) && !parentOf.has(k));
  // The selection closure includes group configs, so shielding sees locked flags.
  const editableByKey = removeShielded(configByKey, parentOf);
  // Grouped members turn in place, so they rotate when they cannot move alone.
  const rotatable = [...editableByKey.values()].some(
    (cfg) =>
      Schematic.Node.isConfig(cfg) && "orientation" in cfg && cfg.orientation != null,
  );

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

  const getZoom = () => getViewport({ key: schematicKey }).zoom;

  const getLayoutsForAlignment = () => {
    const zoom = getZoom();
    return movable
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
  };

  const getLayoutsForDistribution = (): {
    layouts: Diagram.NodeLayout[];
    adjustPosition: (key: string, pos: xy.XY) => xy.XY;
  } => {
    const zoom = getViewport({ key: schematicKey }).zoom;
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

  const handleAlignToLocation = (loc: location.Outer): void => {
    applyNodePositions(Diagram.alignNodesToLocation(getLayoutsForAlignment(), loc));
  };

  const handleAlignAlongDirection = (dir: direction.Direction): void => {
    applyNodePositions(Diagram.alignNodesAlongDirection(getLayoutsForAlignment(), dir));
  };

  const handleDistribute = (dir: direction.Direction): void => {
    const { layouts, adjustPosition } = getLayoutsForDistribution();
    const distributed = Diagram.distributeNodes(layouts, dir);
    const adjusted = distributed.map((n) => {
      const pos = adjustPosition(n.key, box.topLeft(n.box));
      return new Diagram.NodeLayout(
        n.key,
        box.construct(pos, box.dims(n.box)),
        n.handles,
      );
    });
    applyNodePositions(adjusted);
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

  const handleRotateIndividual = (dir: direction.Angular): void => {
    const actions = rotateOrientationActions(dir);
    if (actions.length > 0) dispatch(actions);
  };

  const handleRotateGroup = (dir: direction.Angular): void => {
    const actions = [
      ...nodePositionActions(
        Diagram.rotateNodesAroundCenter(getLayoutsForAlignment(), dir),
      ),
      ...rotateOrientationActions(dir),
    ];
    if (actions.length > 0) dispatch(actions);
  };

  const handleRotate = (dir: direction.Angular): void =>
    movable.length >= 2 ? handleRotateGroup(dir) : handleRotateIndividual(dir);

  return {
    movable,
    rotatable,
    handleAlignToLocation,
    handleAlignAlongDirection,
    handleDistribute,
    handleRotateIndividual,
    handleRotateGroup,
    handleRotate,
  };
};

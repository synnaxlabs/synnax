// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { context } from "@synnaxlabs/lyra/context";
import { Store } from "@synnaxlabs/lyra/store";
import { type EdgeProps, type NodeProps, useNodesStore } from "@xyflow/react";
import { memo, type ReactElement } from "react";

import { CSS } from "@/css";
import { Edge } from "@/schematic/edge";
import { Group } from "@/schematic/group";
import { useHighlighted } from "@/schematic/highlight";
import { Keepout } from "@/schematic/keepout";
import { Lens } from "@/schematic/lens";
import { Node } from "@/schematic/node";
import { Tee } from "@/schematic/TeeGrips";
import { useElement } from "@/schematic/useElement";

// handlesKeyOf names what places a node's handles: its symbol, its turn, and its flip.
const handlesKeyOf = (config: Node.Config | undefined): string | null => {
  if (config == null) return null;
  const orientation = "orientation" in config ? config.orientation : "";
  const mirrored = "mirrored" in config && config.mirrored;
  return `${Node.symbolKey(config)}:${orientation}:${mirrored}`;
};

const { Parents } = Node.GroupBox;

const Focus = Store.createPresence("Schematic.Focus");

/** FocusContext holds the group that a person is inside, after a double-click on one of
 * its members. */
export const FocusContext = Focus.Context;

// Whether several items are selected. No item then shows its edit controls, until a
// click keeps one item.
const [MultiContext, useMultiContext] = context.create<boolean>({
  defaultValue: false,
  displayName: "Schematic.MultiContext",
});

export { MultiContext };

// Whether one of the groups is selected. A selected item that a selected group holds
// leaves its outline and edit controls to the group.
const useAnySelected = (groups: readonly string[], selected: boolean): boolean =>
  useNodesStore(
    (s) => selected && groups.some((g) => s.nodeLookup.get(g)?.selected === true),
  );

const NodeRenderer = ({
  id: nodeKey,
  positionAbsoluteX: x,
  positionAbsoluteY: y,
  selected = false,
  draggable = true,
}: NodeProps): ReactElement | null => {
  const { config, ...element } = useElement<Node.Config>("nodes", nodeKey);
  const parent = Parents.useEntry(nodeKey);
  const covered = useAnySelected(parent == null ? [] : [parent], selected);
  const focused = Focus.useIsPresent(nodeKey);
  const highlighted = useHighlighted(nodeKey);
  const faded = Lens.useFaded(nodeKey);
  const hover = Lens.useHover();
  const multi = useMultiContext() && selected;
  Node.Handle.useRefresh(nodeKey, handlesKeyOf(config));
  Keepout.useIconRoom(nodeKey, config == null ? undefined : Node.iconRoomOf(config));
  // React flow takes time to unmount, so the config can be temporarily undefined.
  if (config == null) return null;
  let content: ReactElement;
  if (Node.isJunction(config))
    content = (
      <>
        <Node.Junction config={config} />
        <Tee nodeKey={nodeKey} />
      </>
    );
  else {
    // Most symbols take no position, so a move draws them again only when they do.
    const Spec = Node.resolveSpec(config.variant);
    content = (
      <Spec.Node
        {...element}
        config={config}
        position={Spec.needsPosition === true ? { x, y } : undefined}
        nodeKey={nodeKey}
        selected={selected && !covered}
        draggable={draggable}
      />
    );
  }
  // The marks style the node of React Flow around this element, which shows nothing.
  return (
    <div
      className={CSS.cls(
        CSS.BE("schematic", "node"),
        covered && CSS.BEM("schematic", "node", "covered"),
        focused && CSS.BEM("schematic", "node", "focused"),
        highlighted && CSS.BEM("schematic", "node", "highlighted"),
        faded && CSS.BEM("schematic", "node", "faded"),
      )}
      onPointerEnter={() => hover(nodeKey)}
      onPointerLeave={() => hover(null)}
    >
      <Node.Grid.ControlsContext value={!multi}>{content}</Node.Grid.ControlsContext>
    </div>
  );
};

/** NODE_TYPES draws each symbol of the schematic. */
export const NODE_TYPES = { custom: memo(NodeRenderer) };

const EdgeRenderer = ({
  id: edgeKey,
  source,
  target,
  selected = false,
}: EdgeProps): ReactElement | null => {
  const { config, onConfigChange, ...name } = useElement<Edge.Config>("edges", edgeKey);
  const line = { source: { node: source }, target: { node: target } };
  const holders = Parents.useSelect((parentOf) =>
    Group.holdersOf(line, parentOf).join(),
  );
  // A line that a selected group holds keeps its selected stroke, but no grips.
  const covered = useAnySelected(holders.split(","), selected);
  const highlighted = useHighlighted(edgeKey);
  const multi = useMultiContext() && selected;
  // React flow takes time to unmount, so the config can be temporarily undefined.
  if (config == null) return null;
  const Spec = Edge.resolveSpec(config.variant);
  return (
    <Spec.Edge
      {...name}
      edgeKey={edgeKey}
      sourceNode={source}
      targetNode={target}
      config={config}
      onChange={onConfigChange}
      selected={selected && !covered}
      grips={!multi}
      highlighted={highlighted}
    />
  );
};

// A line draws from the layout of the lines, not from where React Flow puts its ends,
// so a move of its symbols alone draws it once.
const drawsSame = (a: EdgeProps, b: EdgeProps): boolean =>
  a.id === b.id &&
  a.source === b.source &&
  a.target === b.target &&
  a.selected === b.selected;

/** EDGE_TYPES draws the grips and the labels of each line of the schematic. */
export const EDGE_TYPES = { default: memo(EdgeRenderer, drawsSame) };

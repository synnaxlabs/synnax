// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/Schematic.css";

import { schematic } from "@synnaxlabs/client";
import type { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Haul } from "@synnaxlabs/lyra/haul";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import type { Triggers } from "@synnaxlabs/lyra/triggers";
import { box, TimeSpan, xy } from "@synnaxlabs/x";
import { type IsValidConnection, useReactFlow } from "@xyflow/react";
import { type MouseEvent, type ReactElement, useRef, useState } from "react";

import { CSS } from "@/css";
import { useClipboard } from "@/schematic/clipboard";
import { Diagram } from "@/schematic/Diagram";
import { Edge } from "@/schematic/edge";
import { useAddNode } from "@/schematic/editor";
import { Gesture } from "@/schematic/gesture";
import { Group } from "@/schematic/group";
import { canDropHaulItem, filterHaulItems } from "@/schematic/haul";
import { Node } from "@/schematic/node";
import { free } from "@/schematic/port";
import {
  useAllConfigs,
  useAllEdges,
  useAllNodes,
  useGroup,
  useParentOf,
  useRedo,
  useSingleDispatch,
  useUndo,
  useUngroup,
} from "@/schematic/queries";
import { useKey } from "@/schematic/Suspended";
import { Tooltip } from "@/schematic/tooltip";
import { Diagram as BaseDiagram } from "@/vis/diagram";
import { Staleness } from "@/vis/staleness";

export interface SchematicProps extends Omit<
  BaseDiagram.DiagramProps,
  | "dragHandleSelector"
  | "nodes"
  | "edges"
  | "onNodesChange"
  | "onEdgesChange"
  | "onChange"
> {
  enableTriggers?: Triggers.Condition;
  extraMenuItems?: Component.RenderProp<Menu.ContextMenuMenuProps>;
  /** Rendered as a centered overlay when the schematic has no nodes. */
  emptyContent?: ReactElement;
  /** Hides the tooltip that shows a symbol's configuration on hover. */
  tooltipsDisabled?: boolean;
}
interface Hovered {
  nodeKey: string;
  anchor: HTMLElement;
}

/** Corner is the corner of a line that a person opened the menu on. */
interface Corner {
  edge: string;
  index: number;
}

/** Pointed is the line a person opened the menu on, and where. */
interface Pointed {
  edge: string;
  /** client is where the person pressed, on the screen. */
  client: xy.XY;
  /** copy is the drawn copy of the line's label they pressed, if any. */
  copy: number | null;
}

/** Placement is where the copies of a line's label sit. */
interface Placement {
  key: string;
  positions: schematic.EdgeLabelPosition[];
}

interface LineItemsProps {
  corner: Corner | null;
  onToggleCorner: (bends: xy.XY[]) => void;
  routable: boolean;
  onRoute: () => void;
  pointed: Pointed | null;
  positionsOf: (edge: string) => schematic.EdgeLabelPosition[] | undefined;
  onPlaceLabels: (placements: Placement[]) => void;
}

/** LineItems reshape lines. They read laid out lines, so they render in the diagram. */
const LineItems = ({
  corner,
  onToggleCorner,
  routable,
  onRoute,
  pointed,
  positionsOf,
  onPlaceLabels,
}: LineItemsProps): ReactElement | null => {
  const flow = useReactFlow();
  const lines = Edge.Lines.useStore("Schematic.LineItems");
  const line = Edge.Lines.useLine(corner?.edge ?? "");
  const target = Edge.Lines.useLine(pointed?.edge ?? "");
  const toggled =
    corner == null || line == null
      ? null
      : Edge.Pen.toggleCorner(
          line.points,
          corner.index,
          Edge.Route.DEFAULT_OPTIONS.stub,
        );
  const positions = target == null ? undefined : positionsOf(target.key);
  const copy = pointed?.copy == null ? undefined : target?.labels[pointed.copy];
  const addable =
    target?.labelGroup != null && positions != null && pointed?.copy == null;
  const removable = copy != null && copy.index >= 0 && copy.copies > 1;
  const handleAdd = (): void => {
    if (target == null || pointed == null || positions == null) return;
    const at = flow.screenToFlowPosition(pointed.client);
    const added = {
      along: Edge.Lines.alongOf(target.points, at),
      below: Edge.Lines.belowOf(target.points, at),
    };
    if (positions.length > 0) {
      onPlaceLabels([{ key: target.key, positions: [...positions, added] }]);
      return;
    }
    // The copy the layout placed stays where it is.
    const placed = lines
      .get()
      .flatMap((l) =>
        l.labels
          .filter((c) => c.group === target.labelGroup && c.index < 0)
          .map((c) => ({ key: l.key, position: { along: c.along, below: c.below } })),
      )
      .at(0);
    if (placed == null) onPlaceLabels([{ key: target.key, positions: [added] }]);
    else if (placed.key === target.key)
      onPlaceLabels([{ key: target.key, positions: [placed.position, added] }]);
    else
      onPlaceLabels([
        { key: placed.key, positions: [placed.position] },
        { key: target.key, positions: [added] },
      ]);
  };
  const handleRemove = (): void => {
    if (target == null || copy == null || positions == null) return;
    onPlaceLabels([
      { key: target.key, positions: positions.filter((_, i) => i !== copy.index) },
    ]);
  };
  if (toggled == null && !routable && !addable && !removable) return null;
  return (
    <>
      <Menu.Divider />
      {addable && (
        <Menu.Item itemKey="addLabel" onClick={handleAdd}>
          <Icon.Add />
          Add label here
        </Menu.Item>
      )}
      {removable && (
        <Menu.Item itemKey="removeLabel" onClick={handleRemove}>
          <Icon.Delete />
          Remove label
        </Menu.Item>
      )}
      {toggled != null && (
        <Menu.Item
          itemKey="corner"
          onClick={() => onToggleCorner(toggled.points.slice(1, -1))}
        >
          <Icon.Angle />
          {toggled.cut ? "Make corner 45°" : "Make corner square"}
        </Menu.Item>
      )}
      {routable && (
        <Menu.Item itemKey="route" onClick={onRoute}>
          <Icon.Auto />
          Route automatically
        </Menu.Item>
      )}
    </>
  );
};

const AUTO_RENDER_INTERVAL = TimeSpan.seconds(1).milliseconds;
const DELETE_TRIGGER: Triggers.Trigger = ["Backspace"];
const DRAG_HANDLE_SELECTOR = `.${Node.Grid.DRAG_HANDLE_CLASS}`;
const CONTROL_STATE_SELECTOR = `.${Node.Control.STATE_CLASS}`;
const STALE_BADGE_SELECTOR = `.${Staleness.BADGE_CLASS}`;
const NODE_SELECTOR = ".react-flow__node";
const EDGE_SELECTOR = ".react-flow__edge";
const PANE_SELECTOR = ".react-flow__pane";

export const Schematic = ({
  className,
  viewport,
  onDoubleClick,
  onNodeDoubleClick,
  onSelectionChange,
  selected,
  enableTriggers,
  extraMenuItems,
  editable,
  emptyContent,
  tooltipsDisabled = false,
  children,
  ...props
}: SchematicProps): ReactElement => {
  const key = useKey();
  const nodes = useAllNodes();
  const nodesRef = useSyncedRef(nodes);
  const edges = useAllEdges();
  const edgesRef = useSyncedRef(edges);
  const configs = useAllConfigs();
  const configsRef = useSyncedRef(configs);
  const selectedRef = useSyncedRef(selected);
  const parentOf = useParentOf();
  const parentOfRef = useSyncedRef(parentOf);
  const lockedNodes = Group.lockMembers(nodes, parentOf, configs);
  const dispatch = useSingleDispatch();
  const handleNodesChange = (changes: BaseDiagram.NodeChange[]) =>
    dispatch(Gesture.nodeChangesToActions(changes));

  const handleEdgesChange = (changes: BaseDiagram.EdgeChange[]) =>
    dispatch(Gesture.edgeChangesToActions(changes));

  const isValidConnection: IsValidConnection = (c) =>
    free(edgesRef.current, c.source, { node: c.target, param: c.targetHandle ?? "" }) &&
    free(edgesRef.current, c.target, { node: c.source, param: c.sourceHandle ?? "" });

  const handleDelete = ({ nodes, edges }: BaseDiagram.SelectionKeys) =>
    dispatch([
      ...nodes.map((key) => schematic.removeNode({ key })),
      ...edges.map((key) => schematic.removeEdge({ key })),
    ]);

  const handleAddNode = useAddNode();
  const ref = useRef<HTMLDivElement>(null);
  const viewportRef = useSyncedRef(viewport);
  const calculateCursorPosition = (cursor: xy.Crude) => {
    if (ref.current == null) return xy.ZERO;
    return BaseDiagram.calculateCursorPosition(
      box.construct(ref.current),
      cursor,
      viewportRef.current,
    );
  };

  const handleDrop = ({ items, event }: Haul.OnDropProps): Haul.Item[] => {
    const valid = filterHaulItems(items);
    if (event == null) return valid;
    const position = xy.truncate(calculateCursorPosition(event), 0);
    valid.forEach(({ data }) => handleAddNode({ ...data, position }));
    return valid;
  };

  const dropProps = Haul.useDrop({
    type: "Schematic",
    key,
    canDrop: canDropHaulItem,
    onDrop: handleDrop,
  });

  const handleClearSelection = () => onSelectionChange?.([]);
  const handleSelectAll = () => {
    onSelectionChange?.([
      ...nodesRef.current.map((n) => n.key),
      ...edgesRef.current.map((e) => e.key),
    ]);
  };
  const { undo, canUndo } = useUndo();
  const { redo, canRedo } = useRedo();

  const { onCopy, onCut, onPaste, copy, cut, paste } = useClipboard({
    selected,
    onCut: onSelectionChange,
    onPaste: onSelectionChange,
    container: ref,
  });

  const group = useGroup();
  const ungroup = useUngroup();
  const handleGroup = () => {
    const selection = group(selectedRef.current ?? []);
    if (selection != null) onSelectionChange?.(selection);
  };
  const handleUngroup = () => {
    const freed = ungroup(selectedRef.current ?? []);
    if (freed != null) onSelectionChange?.(freed);
  };

  const canGroup = Group.canGroup(selected ?? [], nodes, parentOf);
  const canUngroup = Group.canUngroup(selected ?? [], configs);

  // Clicking a member selects its whole group; delete, copy, and cut then cover it.
  const handleSelectionChange = (keys: string[]) =>
    onSelectionChange?.(Group.closure(keys, parentOfRef.current));

  // Double-clicking a grouped member drills in, selecting only that member.
  const handleNodeDoubleClick: NonNullable<
    BaseDiagram.DiagramProps["onNodeDoubleClick"]
  > = (e, node) => {
    if (editable) {
      const drilled = Group.drillIn(node.id, parentOfRef.current, configsRef.current);
      if (drilled != null) onSelectionChange?.(drilled);
    }
    onNodeDoubleClick?.(e, node);
  };

  const [hovered, setHovered] = useState<Hovered | null>(null);
  // The control chip is inside the node, so moves over it close the tooltip instead.
  // The stale badge beside the chip keeps the tooltip, which tells its sample age.
  const handleNodeMouseMove: NonNullable<
    BaseDiagram.DiagramProps["onNodeMouseMove"]
  > = (e, node) => {
    const { target, currentTarget: anchor } = e;
    // Moves over a dialog of the node reach it, though the dialog portals out of it.
    const inside = target instanceof Element && anchor.contains(target);
    const overControl =
      inside &&
      target.closest(CONTROL_STATE_SELECTOR) != null &&
      target.closest(STALE_BADGE_SELECTOR) == null;
    setHovered((prev) => {
      if (!inside || overControl || !(anchor instanceof HTMLElement)) return null;
      if (prev?.nodeKey === node.id) return prev;
      return { nodeKey: node.id, anchor };
    });
  };
  const clearHovered = () => setHovered(null);
  const [hiders, setHiders] = useState(0);
  const hideTooltip: Tooltip.Hide = () => {
    setHiders((n) => n + 1);
    return () => setHiders((n) => n - 1);
  };
  const hoveredConfig = hovered == null ? undefined : configs[hovered.nodeKey];

  BaseDiagram.useTriggers({
    onSelectAll: handleSelectAll,
    onClearSelection: handleClearSelection,
    onUndo: undo,
    onRedo: redo,
    onGroup: handleGroup,
    onUngroup: handleUngroup,
    enabled: enableTriggers,
    editable,
  });

  // The menu deletes the selection as the delete key does.
  const handleDeleteSelected = () => {
    const keys = new Set(selectedRef.current);
    handleDelete({
      nodes: nodesRef.current.filter((n) => keys.has(n.key)).map((n) => n.key),
      edges: edgesRef.current.filter((e) => keys.has(e.key)).map((e) => e.key),
    });
    onSelectionChange?.([]);
  };

  const contextMenu = Menu.useContextMenu();
  const [corner, setCorner] = useState<Corner | null>(null);
  const [pointed, setPointed] = useState<Pointed | null>(null);
  // The menu acts on what the person clicked: a node or line outside the selection
  // replaces it, and the empty canvas clears it.
  const handleContextMenu = (e: MouseEvent): void => {
    const target = e.target instanceof Element ? e.target : null;
    const key = target
      ?.closest(`${EDGE_SELECTOR}, ${NODE_SELECTOR}`)
      ?.getAttribute("data-id");
    const index = target
      ?.closest(`[${Edge.Segmented.CORNER_ATTRIBUTE}]`)
      ?.getAttribute(Edge.Segmented.CORNER_ATTRIBUTE);
    setCorner(
      key != null && index != null ? { edge: key, index: Number(index) } : null,
    );
    const edge = target?.closest(EDGE_SELECTOR)?.getAttribute("data-id");
    const copy = target
      ?.closest(`[${Edge.Segmented.LABEL_ATTRIBUTE}]`)
      ?.getAttribute(Edge.Segmented.LABEL_ATTRIBUTE);
    setPointed(
      edge == null
        ? null
        : {
            edge,
            client: { x: e.clientX, y: e.clientY },
            copy: copy == null ? null : Number(copy),
          },
    );
    if (editable && target != null) {
      const current = selectedRef.current ?? [];
      if (key != null) {
        if (!current.includes(key)) handleSelectionChange([key]);
      } else if (target.closest(PANE_SELECTOR) != null && current.length > 0)
        handleClearSelection();
    }
    contextMenu.open(e);
  };
  const hasSelection = (selected?.length ?? 0) > 0;

  const drawn = (selected ?? []).flatMap((key) => {
    const config = configs[key];
    if (config == null || !("bends" in config)) return [];
    const { bends, segments } = config;
    return bends.length > 0 || segments.length > 0 ? [{ key, config }] : [];
  });
  const handleRoute = () =>
    dispatch(
      drawn.flatMap(({ key, config }) =>
        schematic.setChanged({
          key,
          base: config,
          next: { ...config, bends: [], segments: [] },
        }),
      ),
    );
  const handleToggleCorner = (bends: xy.XY[]): void => {
    const config = corner == null ? undefined : configs[corner.edge];
    if (corner == null || config == null || !("bends" in config)) return;
    dispatch(
      schematic.setChanged({
        key: corner.edge,
        base: config,
        next: { ...config, bends, segments: [] },
      }),
    );
  };
  const positionsOf = (edge: string): schematic.EdgeLabelPosition[] | undefined => {
    const config = configs[edge];
    return config != null && "bends" in config ? config.label.positions : undefined;
  };
  const handlePlaceLabels = (placements: Placement[]): void =>
    dispatch(
      placements.flatMap(({ key, positions }) => {
        const config = configs[key];
        if (config == null || !("bends" in config)) return [];
        return schematic.setChanged({
          key,
          base: config,
          next: { ...config, label: { ...config.label, positions } },
        });
      }),
    );
  const renderMenu: Component.RenderProp<Menu.ContextMenuMenuProps> = (menuProps) => (
    <Menu.Menu gap="small">
      {editable && (
        <>
          <BaseDiagram.Menu.ClipboardItems
            cut={cut}
            copy={copy}
            paste={paste}
            hasSelection={hasSelection}
          />
          <LineItems
            corner={corner}
            onToggleCorner={handleToggleCorner}
            routable={drawn.length > 0}
            onRoute={handleRoute}
            pointed={pointed}
            positionsOf={positionsOf}
            onPlaceLabels={handlePlaceLabels}
          />
          {(canGroup || canUngroup) && (
            <>
              <Menu.Divider />
              <BaseDiagram.Menu.GroupItems
                group={handleGroup}
                ungroup={handleUngroup}
                canGroup={canGroup}
                canUngroup={canUngroup}
              />
            </>
          )}
          <Menu.Divider />
          <Menu.UndoRedoItems
            undo={undo}
            redo={redo}
            canUndo={canUndo}
            canRedo={canRedo}
          />
          {hasSelection && (
            <>
              <Menu.Divider />
              <Menu.Item
                itemKey="delete"
                onClick={handleDeleteSelected}
                triggerIndicator={DELETE_TRIGGER}
              >
                <Icon.Delete />
                Delete
              </Menu.Item>
            </>
          )}
          {extraMenuItems != null && <Menu.Divider />}
        </>
      )}
      {extraMenuItems?.(menuProps)}
    </Menu.Menu>
  );

  return (
    <Tooltip.HideProvider value={hideTooltip}>
      <Diagram
        ref={ref}
        className={CSS.cls(CSS.B("schematic"), className)}
        dragHandleSelector={DRAG_HANDLE_SELECTOR}
        autoRenderInterval={AUTO_RENDER_INTERVAL}
        onNodesChange={handleNodesChange}
        onEdgesChange={handleEdgesChange}
        viewport={viewport}
        onSelectionChange={handleSelectionChange}
        edgesReconnectable={false}
        isValidConnection={isValidConnection}
        onDelete={handleDelete}
        editable={editable}
        onDoubleClick={onDoubleClick}
        onNodeDoubleClick={handleNodeDoubleClick}
        onNodeMouseMove={handleNodeMouseMove}
        onNodeMouseLeave={clearHovered}
        onNodeDragStart={clearHovered}
        onContextMenu={handleContextMenu}
        onCopy={onCopy}
        onCut={onCut}
        onPaste={onPaste}
        nodes={lockedNodes}
        edges={edges}
        selected={selected}
        {...dropProps}
        {...props}
      >
        {children}
        {!editable &&
          !tooltipsDisabled &&
          hiders === 0 &&
          hovered != null &&
          !contextMenu.visible &&
          hoveredConfig != null &&
          Node.isConfig(hoveredConfig) && (
            <Tooltip.Panel
              key={hovered.nodeKey}
              anchor={hovered.anchor}
              config={hoveredConfig}
            />
          )}
        {nodes.length === 0 && emptyContent != null && (
          <Flex.Box center className={CSS.BE("schematic", "empty")}>
            {emptyContent}
          </Flex.Box>
        )}
        <Menu.ContextMenu {...contextMenu} menu={renderMenu} />
      </Diagram>
    </Tooltip.HideProvider>
  );
};

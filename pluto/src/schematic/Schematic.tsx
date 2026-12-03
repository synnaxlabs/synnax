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
import { Flex } from "@synnaxlabs/lyra/flex";
import { Haul } from "@synnaxlabs/lyra/haul";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Menu as LyraMenu } from "@synnaxlabs/lyra/menu";
import type { Triggers } from "@synnaxlabs/lyra/triggers";
import { box, TimeSpan, xy } from "@synnaxlabs/x";
import type { IsValidConnection } from "@xyflow/react";
import { type MouseEvent, type ReactElement, useRef, useState } from "react";

import { Channel } from "@/channel";
import { CSS } from "@/css";
import { useClipboard } from "@/schematic/clipboard";
import { Diagram } from "@/schematic/Diagram";
import { Edge } from "@/schematic/edge";
import { useAddNode } from "@/schematic/editor";
import { Gesture } from "@/schematic/gesture";
import { Group } from "@/schematic/group";
import { canDropHaulItem, filterHaulItems } from "@/schematic/haul";
import { Keys } from "@/schematic/Keys";
import type { Menu } from "@/schematic/menu";
import { Context } from "@/schematic/menu/context";
import { targetOf } from "@/schematic/menu/target";
import { Node } from "@/schematic/node";
import { Placer, type PlacerHandle } from "@/schematic/Placer";
import { port } from "@/schematic/port";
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
import { Select } from "@/schematic/select";
import { useKey } from "@/schematic/Suspended";
import { Tooltip } from "@/schematic/tooltip";
import { useConvert } from "@/schematic/useConvert";
import { useDropChannels } from "@/schematic/useDropChannels";
import { useDuplicate } from "@/schematic/useDuplicate";
import { Diagram as BaseDiagram } from "@/vis/diagram";
import { Staleness } from "@/vis/staleness";

/** SelectionOptions tell how a selection came about. */
export interface SelectionOptions {
  /** Whether the selection is a node that the canvas landed after an add. */
  placed?: boolean;
}

export interface SchematicProps extends Omit<
  BaseDiagram.DiagramProps,
  | "dragHandleSelector"
  | "nodes"
  | "edges"
  | "onNodesChange"
  | "onEdgesChange"
  | "onChange"
  | "onSelectionChange"
  | "onNodeDragStop"
> {
  onSelectionChange?: (selected: string[], options?: SelectionOptions) => void;
  enableTriggers?: Triggers.Condition;
  /**
   * The items of the context menu, built from the parts in `Schematic.Menu` and the
   * caller's own. Each part reads what the menu acts on from
   * `Schematic.Menu.useContext`. With no menu, a right click opens nothing.
   */
  menu?: ReactElement;
  /** Rendered as a centered overlay when the schematic has no nodes. */
  emptyContent?: ReactElement;
  /** Hides the tooltip that shows a symbol's configuration on hover. */
  tooltipsDisabled?: boolean;
}
interface Hovered {
  nodeKey: string;
  anchor: HTMLElement;
}

/** What the open menu acts on, set when it opens. */
interface Opened {
  target: Menu.Target;
  keys: string[];
  pointed: Menu.Pointed | null;
}

/** Convert puts tees at the shared connection points of a schematic a person edits. */
const Convert = (): null => {
  useConvert();
  return null;
};

const AUTO_RENDER_INTERVAL = TimeSpan.seconds(1).milliseconds;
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
  menu,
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
  const lockedNodes = Group.lockMembers(nodes, parentOf);
  const dispatch = useSingleDispatch();
  const handleNodesChange = (changes: BaseDiagram.NodeChange[]) =>
    dispatch(Gesture.nodeChangesToActions(changes));

  const handleEdgesChange = (changes: BaseDiagram.EdgeChange[]) =>
    dispatch(Gesture.edgeChangesToActions(changes));

  const isValidConnection: IsValidConnection = (c) =>
    port.free(edgesRef.current, c.source, {
      node: c.target,
      param: c.targetHandle ?? "",
    }) &&
    port.free(edgesRef.current, c.target, {
      node: c.source,
      param: c.sourceHandle ?? "",
    });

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
  // An add from outside the canvas gives it the focus, so its keys act on the add.
  const focusCanvas = () => {
    const el = ref.current;
    if (el == null || el.contains(document.activeElement)) return;
    el.focus({ preventScroll: true });
  };

  const dropChannels = useDropChannels({ onSelectionChange });
  const handleDrop = ({ items, event }: Haul.OnDropProps): Haul.Item[] => {
    const valid = filterHaulItems(items);
    const channels = Channel.filterHaulItems(items);
    if (event == null) return [...valid, ...channels];
    const position = xy.truncate(calculateCursorPosition(event), 0);
    valid.forEach(({ data }) => handleAddNode({ ...data, position }));
    if (channels.length > 0) {
      const target =
        event.target instanceof Element
          ? event.target.closest(NODE_SELECTOR)?.getAttribute("data-id")
          : null;
      dropChannels(
        channels.map((c) => c.key),
        position,
        target ?? undefined,
      );
    }
    focusCanvas();
    return [...valid, ...channels];
  };

  // In view mode, a drop could rebind the channel of a symbol that runs hardware.
  const dropProps = Haul.useDrop({
    type: "Schematic",
    key,
    canDrop: (props) =>
      editable && (canDropHaulItem(props) || Channel.canDropHaulItem(props)),
    onDrop: handleDrop,
  });

  const handleClearSelection = () => onSelectionChange?.([]);
  const handleSelectAll = () => {
    onSelectionChange?.([
      ...nodesRef.current.map((n) => n.key),
      ...edgesRef.current.map((e) => e.key),
    ]);
  };
  const { undo } = useUndo();
  const { redo } = useRedo();

  const clipboard = useClipboard({
    selected,
    onCut: onSelectionChange,
    onPaste: onSelectionChange,
    container: ref,
  });
  const { onCopy, onCut, onPaste, copy, cut, paste } = clipboard;

  const placerRef = useRef<PlacerHandle>(null);
  const handlePlace = (key: string) => {
    onSelectionChange?.([key], { placed: true });
    focusCanvas();
  };
  const duplicating = useDuplicate({
    selected: selectedRef,
    copy: clipboard.duplicate,
    besideOf: (keys) => placerRef.current?.besideOf(keys) ?? null,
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

  // Clicking a member selects its whole group; delete, copy, and cut then cover it.
  const handleSelectionChange = (keys: string[]) =>
    onSelectionChange?.(Group.closure(keys, parentOfRef.current));

  // Double-clicking a grouped member drills in, selecting only that member.
  const handleNodeDoubleClick: NonNullable<
    BaseDiagram.DiagramProps["onNodeDoubleClick"]
  > = (e, node) => {
    if (editable) {
      const drilled = Group.drillIn(
        node.id,
        parentOfRef.current,
        Group.lockedOf(nodesRef.current),
      );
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
  const handleNodeDragStart: NonNullable<
    BaseDiagram.DiagramProps["onNodeDragStart"]
  > = (e, _node, dragged) => {
    clearHovered();
    duplicating.onDragStart(e, dragged);
  };
  const [hiders, setHiders] = useState(0);
  const hideTooltip: Tooltip.Hide = () => {
    setHiders((n) => n + 1);
    return () => setHiders((n) => n - 1);
  };
  const hoveredConfig = hovered == null ? undefined : configs[hovered.nodeKey];

  const handleSelectKind = () =>
    onSelectionChange?.(
      Select.sameKind({
        nodes: nodesRef.current,
        edges: edgesRef.current,
        selected: selectedRef.current ?? [],
      }),
    );

  // The menu deletes the selection as the delete key does.
  const handleDeleteSelected = () => {
    const keys = new Set(selectedRef.current);
    handleDelete({
      nodes: nodesRef.current.filter((n) => keys.has(n.key)).map((n) => n.key),
      edges: edgesRef.current.filter((e) => keys.has(e.key)).map((e) => e.key),
    });
    onSelectionChange?.([]);
  };

  const contextMenu = LyraMenu.useContextMenu();
  const [opened, setOpened] = useState<Opened | null>(null);
  const targetOfSelection = (keys: string[]): Menu.Target =>
    targetOf({
      selected: keys,
      configs: configsRef.current,
      parentOf: parentOfRef.current,
    });

  // The menu acts on what the person clicked: a node or line outside the selection
  // replaces it, and the empty canvas clears it. In view mode, it acts on the symbol
  // under the pointer.
  const handleContextMenu = (e: MouseEvent): void => {
    const target = e.target instanceof Element ? e.target : null;
    const key = target
      ?.closest(`${EDGE_SELECTOR}, ${NODE_SELECTOR}`)
      ?.getAttribute("data-id");
    const edge = target?.closest(EDGE_SELECTOR)?.getAttribute("data-id");
    const corner = target
      ?.closest(`[${Edge.Segmented.CORNER_ATTRIBUTE}]`)
      ?.getAttribute(Edge.Segmented.CORNER_ATTRIBUTE);
    const copy = target
      ?.closest(`[${Edge.Segmented.LABEL_ATTRIBUTE}]`)
      ?.getAttribute(Edge.Segmented.LABEL_ATTRIBUTE);
    const pointed =
      edge == null
        ? null
        : {
            edge,
            client: { x: e.clientX, y: e.clientY },
            corner: corner == null ? null : Number(corner),
            copy: copy == null ? null : Number(copy),
          };
    if (!editable) {
      const config = key == null ? undefined : configsRef.current[key];
      const symbol =
        key != null &&
        config != null &&
        Node.isConfig(config) &&
        config.variant !== Node.GroupBox.VARIANT;
      setOpened({
        target: symbol ? "symbol" : "canvas",
        keys: symbol ? [key] : [],
        pointed: null,
      });
    } else {
      const current = selectedRef.current ?? [];
      let keys = current;
      if (key != null && !current.includes(key))
        keys = Group.closure([key], parentOfRef.current);
      else if (key == null && target?.closest(PANE_SELECTOR) != null) keys = [];
      if (keys !== current && (keys.length > 0 || current.length > 0))
        onSelectionChange?.(keys);
      setOpened({ target: targetOfSelection(keys), keys, pointed });
    }
    if (menu != null) contextMenu.open(e);
  };

  const handleOpenMenu = (keys: string[], at: xy.XY) => {
    setOpened({ target: targetOfSelection(keys), keys, pointed: null });
    contextMenu.open(at);
  };

  const menuContext: Menu.ContextValue = {
    editable,
    target: opened?.target ?? "canvas",
    keys: opened?.keys ?? [],
    pointed: opened?.pointed ?? null,
    select: (keys) => onSelectionChange?.(keys),
    selectAll: handleSelectAll,
    selectKind: handleSelectKind,
    cut,
    copy,
    paste,
    duplicate: duplicating.duplicate,
    group: handleGroup,
    ungroup: handleUngroup,
    remove: handleDeleteSelected,
  };

  const renderMenu = (): ReactElement => (
    <LyraMenu.Menu gap="small">
      <Context value={menuContext}>{menu}</Context>
    </LyraMenu.Menu>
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
        onNodeDragStart={handleNodeDragStart}
        onNodeDragStop={duplicating.onDragStop}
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
        <Placer ref={placerRef} onLand={handlePlace} />
        <Keys
          onSelectAll={handleSelectAll}
          onDuplicate={duplicating.duplicate}
          onSelectKind={handleSelectKind}
          onClearSelection={handleClearSelection}
          onUndo={undo}
          onRedo={redo}
          onGroup={handleGroup}
          onUngroup={handleUngroup}
          enabled={enableTriggers}
          editable={editable}
          menuKeys={editable ? (selected ?? []) : []}
          onOpenMenu={menu == null ? undefined : handleOpenMenu}
        />
        {children}
        {editable && <Convert />}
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
        <LyraMenu.ContextMenu {...contextMenu} menu={renderMenu} />
      </Diagram>
    </Tooltip.HideProvider>
  );
};

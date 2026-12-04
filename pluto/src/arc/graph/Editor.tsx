// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/arc/graph/Editor.css";

import type { Component } from "@synnaxlabs/lyra/component";
import { Haul } from "@synnaxlabs/lyra/haul";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Menu } from "@synnaxlabs/lyra/menu";
import type { Triggers } from "@synnaxlabs/lyra/triggers";
import { box, id, xy } from "@synnaxlabs/x";
import { type ReactElement, useRef } from "react";

import { Clipboard } from "@/arc/graph/clipboard";
import { Diagram } from "@/arc/graph/Diagram";
import { gesture } from "@/arc/graph/gesture";
import { canDropHaulItem, filterHaulItems } from "@/arc/haul";
import {
  useAddNode,
  useAllEdges,
  useAllNodes,
  useRedo,
  useSingleDispatch,
  useUndo,
} from "@/arc/queries";
import { Scope } from "@/arc/scope";
import { useKey } from "@/arc/Suspended";
import { CSS } from "@/css";
import { Diagram as BaseDiagram } from "@/vis/diagram";

const FIT_VIEW_OPTIONS: BaseDiagram.FitViewOptions = {
  minZoom: 0.5,
  maxZoom: 0.9,
  padding: "4.5%",
};

const SNAP_GRID: xy.Couple = [2, 2];

export interface EditorProps extends Omit<
  BaseDiagram.DiagramProps,
  "nodes" | "edges" | "onNodesChange" | "onEdgesChange" | "onChange"
> {
  enableTriggers?: Triggers.Condition;
  extraMenuItems?: Component.RenderProp<Menu.ContextMenuMenuProps>;
}

export const Editor = ({
  viewport,
  className,
  selected,
  editable,
  onSelectionChange,
  enableTriggers,
  extraMenuItems,
  children,
  ...props
}: EditorProps): ReactElement => {
  const key = useKey();
  const nodes = useAllNodes();
  const nodesRef = useSyncedRef(nodes);
  const edges = useAllEdges();
  const edgesRef = useSyncedRef(edges);
  const dispatch = useSingleDispatch();

  const handleNodesChange = (changes: BaseDiagram.NodeChange[]) =>
    dispatch(gesture.nodeChangesToActions(changes));
  const handleEdgesChange = (changes: BaseDiagram.EdgeChange[]) =>
    dispatch(gesture.edgeChangesToActions(changes));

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
    valid.forEach(({ key: type }) =>
      handleAddNode({ key: id.create(), type, position }),
    );
    return valid;
  };

  const dropProps = Haul.useDrop({
    type: "arc",
    key,
    canDrop: canDropHaulItem,
    onDrop: handleDrop,
  });

  const handleClearSelection = () => onSelectionChange?.([]);
  const handleSelectAll = () =>
    onSelectionChange?.([
      ...nodesRef.current.map((n) => n.key),
      ...edgesRef.current.map((e) => e.key),
    ]);
  const { undo, canUndo } = useUndo();
  const { redo, canRedo } = useRedo();

  const { onCopy, onCut, onPaste, copy, cut, paste } = Clipboard.use({
    key,
    selected,
    onCut: onSelectionChange,
    onPaste: onSelectionChange,
    container: ref,
  });

  BaseDiagram.useTriggers({
    onSelectAll: handleSelectAll,
    onClearSelection: handleClearSelection,
    onUndo: undo,
    onRedo: redo,
    enabled: enableTriggers,
    editable,
  });

  const contextMenu = Menu.useContextMenu();
  const renderMenu: Component.RenderProp<Menu.ContextMenuMenuProps> = (menuProps) => (
    <Menu.Menu gap="small">
      {editable && (
        <>
          <BaseDiagram.Menu.ClipboardItems
            cut={cut}
            copy={copy}
            paste={paste}
            hasSelection={(selected?.length ?? 0) > 0}
          />
          <Menu.Divider />
          <Menu.UndoRedoItems
            undo={undo}
            redo={redo}
            canUndo={canUndo}
            canRedo={canRedo}
          />
          {extraMenuItems != null && <Menu.Divider />}
        </>
      )}
      {extraMenuItems?.(menuProps)}
    </Menu.Menu>
  );

  return (
    <Scope.Provider value={key}>
      <Diagram
        ref={ref}
        className={CSS.cls(className, CSS.B("arc"))}
        fitViewOptions={FIT_VIEW_OPTIONS}
        minZoom={FIT_VIEW_OPTIONS.minZoom}
        maxZoom={FIT_VIEW_OPTIONS.maxZoom}
        snapGrid={SNAP_GRID}
        snapToGrid
        onNodesChange={handleNodesChange}
        onEdgesChange={handleEdgesChange}
        viewport={viewport}
        onSelectionChange={onSelectionChange}
        editable={editable}
        onContextMenu={contextMenu.open}
        onCopy={onCopy}
        onCut={onCut}
        onPaste={onPaste}
        nodes={nodes}
        edges={edges}
        selected={selected}
        {...dropProps}
        {...props}
      >
        {children}
        <Menu.ContextMenu {...contextMenu} menu={renderMenu} />
      </Diagram>
    </Scope.Provider>
  );
};

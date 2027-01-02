// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/Schematic.css";

import { schematic } from "@synnaxlabs/client";
import { context } from "@synnaxlabs/lyra/context";
import { Flex } from "@synnaxlabs/lyra/flex";
import type { IsValidConnection } from "@xyflow/react";
import { type PropsWithChildren, type ReactElement, useRef } from "react";

import { CSS } from "@/css";
import { Commands } from "@/schematic/Commands";
import { Convert } from "@/schematic/Convert";
import { Copy } from "@/schematic/copy";
import { DimensionGrips } from "@/schematic/DimensionGrips";
import { DragScope } from "@/schematic/DragScope";
import { Edge } from "@/schematic/edge";
import { Group } from "@/schematic/group";
import { HighlightProvider } from "@/schematic/highlight";
import { HoverTooltip } from "@/schematic/HoverTooltip";
import { Lens } from "@/schematic/lens";
import { LineHover } from "@/schematic/LineHover";
import { LinesProvider, type LinesProviderProps } from "@/schematic/LinesProvider";
import { useLock } from "@/schematic/lock";
import { Menu } from "@/schematic/menu";
import { Node } from "@/schematic/node";
import { PipeIndicators } from "@/schematic/PipeIndicators";
import { Placement } from "@/schematic/placement";
import { port } from "@/schematic/port";
import {
  useAllEdges,
  useAllNodes,
  useEdit,
  useGroup,
  useLocked,
  useParentOf,
  usePinned,
  useRead,
  useReadConfig,
  useRedo,
  useSeen,
  useSingleDispatch,
  useUndo,
  useUngroup,
  useWholeGroup,
} from "@/schematic/queries";
import { Relayout } from "@/schematic/Relayout";
import {
  EDGE_TYPES,
  FocusContext,
  MultiContext,
  NODE_TYPES,
} from "@/schematic/renderers";
import { Select } from "@/schematic/select";
import { Spacing } from "@/schematic/spacing";
import { Tooltip } from "@/schematic/tooltip";
import { useDrag } from "@/schematic/useDrag";
import { useDrop } from "@/schematic/useDrop";
import { useHits } from "@/schematic/useHits";
import { useMeasured } from "@/schematic/useMeasured";
import { Diagram } from "@/vis/diagram";
import { Problem } from "@/vis/problem";

/** SelectionOptions tell how a selection came about. */
export interface SelectionOptions {
  /** Whether the selection is a node that the canvas landed after an add. */
  placed?: boolean;
}

export interface SchematicProps extends Pick<
  Diagram.DiagramProps,
  | "className"
  | "children"
  | "visible"
  | "selected"
  | "editable"
  | "onEditableChange"
  | "viewportMode"
  | "onViewportModeChange"
  | "gestures"
  | "snap"
  | "onSnapChange"
  | "onDoubleClick"
  | "onNodeClick"
  | "onNodeDoubleClick"
> {
  onSelectionChange?: (selected: string[], options?: SelectionOptions) => void;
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
  /**
   * What stays bright while the schematic is not edited: everything, what is active, or
   * what a person controls. Defaults to everything.
   */
  lens?: Lens.Key;
}

const [SelectContext, useSelectContext] = context.create<(keys: string[]) => string[]>({
  displayName: "Schematic.SelectContext",
  providerName: "Schematic.Schematic",
});

/**
 * @returns a function that selects the keys and the lines that their groups hold, as a
 * selection on the canvas does, and returns the keys it selects. Call it from a child
 * of the schematic.
 */
export const useSelect = (): ((keys: string[]) => string[]) =>
  useSelectContext("Schematic.useSelect");

const DRAG_HANDLE = `.${Node.Grid.DRAG_HANDLE_CLASS}`;

const Canvas = ({
  className,
  onNodeDoubleClick,
  onSelectionChange,
  selected,
  menu: items,
  editable,
  emptyContent,
  tooltipsDisabled = false,
  lens = "all",
  children,
  ...props
}: SchematicProps): ReactElement => {
  const read = useRead();
  const readConfig = useReadConfig();
  const nodes = useAllNodes();
  const edges = useAllEdges();
  const pinned = usePinned();
  const dispatch = useSingleDispatch();
  const edit = useEdit();
  const { undo } = useUndo();
  const { redo } = useRedo();
  const ref = useRef<HTMLDivElement>(null);
  const hits = useHits();
  const { portsOf, sizeOf, boxOf, besideOf } = useMeasured();
  const selection = Select.useSelection({ selected, onChange: onSelectionChange });
  const { style, filter } = Lens.useFilter();

  // An add from outside the canvas gives it the focus, so its keys act on the add.
  const focusCanvas = (): void => {
    const el = ref.current;
    if (el == null || el.contains(document.activeElement)) return;
    el.focus({ preventScroll: true });
  };
  const dropProps = useDrop({
    editable,
    hits,
    boxOf,
    onSelectionChange,
    onDrop: focusCanvas,
  });
  const handlePlace = (key: string): void => {
    const parentOf = Group.buildParentOf(read()?.nodes ?? []);
    onSelectionChange?.(Group.withMembers([key], parentOf), { placed: true });
    focusCanvas();
  };

  const handleConnect = (edge: Diagram.Edge): void =>
    dispatch(
      schematic.addEdge({
        edge: { ...edge, config: Edge.REGISTRY.pipe.defaultConfig() },
      }),
    );
  const isValidConnection: IsValidConnection = (c) => {
    const lines = read()?.edges ?? [];
    const target = { node: c.target, param: c.targetHandle ?? "" };
    const source = { node: c.source, param: c.sourceHandle ?? "" };
    return (
      port.free(lines, c.source, target, portsOf(c.target)) &&
      port.free(lines, c.target, source, portsOf(c.source))
    );
  };

  // A copy lands outside the group that a person is inside.
  const onSelect = (keys: string[]): void => void selection.select(keys, null);
  const { onCopy, onCut, onPaste, copy, cut, paste } = Copy.useClipboard({
    selected: selection.ref,
    onSelect,
    sizeOf,
    boxOf,
    container: ref,
  });
  const { duplicate, held, ...dragProps } = useDrag({
    selection,
    onSelect,
    sizeOf,
    boxOf,
    besideOf,
  });

  const groupItems = useGroup();
  const group = (): void => {
    const keys = groupItems(selection.ref.current);
    if (keys != null) selection.select(keys, null);
  };
  const ungroupItems = useUngroup();
  const ungroup = (): void => {
    const keys = ungroupItems(selection.ref.current);
    if (keys != null) selection.select(keys, null);
  };
  const handleDelete = (keys: string[]): void =>
    void edit((s) => Group.removeActions(s, keys));
  // The menu deletes the selection as the delete key does.
  const remove = (): void => {
    handleDelete(selection.ref.current);
    selection.select([]);
  };
  const lock = useLock();

  const { menu, open, onContextMenu } = Menu.useMenu({
    editable,
    items,
    selection,
    hits,
    edits: { cut, copy, paste, duplicate, group, ungroup, remove },
  });

  const handleNodeDoubleClick: Diagram.DiagramProps["onNodeDoubleClick"] = (
    e,
    node,
  ) => {
    if (editable) selection.enter(node.id);
    onNodeDoubleClick?.(e, node);
  };

  const multi = editable && selection.several;
  const wholeGroup = useWholeGroup({ keys: selection.keys }) != null;
  return (
    <FocusContext value={selection.focus ?? undefined}>
      <MultiContext value={multi}>
        <Node.GroupBox.Held.Context value={held}>
          <Diagram.Diagram
            ref={ref}
            nodeTypes={NODE_TYPES}
            edgeTypes={EDGE_TYPES}
            className={CSS.cls(
              CSS.B("schematic"),
              CSS.BE("symbol", "container"),
              multi && CSS.BM("schematic", "multi"),
              wholeGroup && CSS.BM("schematic", "whole-group"),
              className,
            )}
            style={style}
            dragHandle={DRAG_HANDLE}
            onConnect={handleConnect}
            onSelectionChange={selection.press}
            elevateNodesOnSelect={false}
            isValidConnection={isValidConnection}
            onDelete={handleDelete}
            editable={editable}
            onNodeDoubleClick={handleNodeDoubleClick}
            onContextMenu={onContextMenu}
            pointedNode={(client, hit) =>
              editable ? hits.pointedAt(client, hit) : null
            }
            isJunction={(key) => Node.isJunction(readConfig(key))}
            onCopy={onCopy}
            onCut={onCut}
            onPaste={onPaste}
            nodes={editable ? Group.pinNodes(nodes, pinned) : nodes}
            edges={editable ? Group.pinLines(edges, pinned) : edges}
            selected={selection.keys}
            {...dragProps}
            {...dropProps}
            {...props}
          >
            <Placement.Placer onLand={handlePlace} boxOf={boxOf} />
            {editable && <Relayout />}
            <Commands
              onSelectAll={selection.all}
              onDuplicate={duplicate}
              onSelectKind={selection.kind}
              onClearSelection={selection.keys.length > 0 ? selection.leave : undefined}
              onUndo={undo}
              onRedo={redo}
              onGroup={group}
              onUngroup={ungroup}
              onToggleLock={() => lock.toggle(selection.ref.current)}
              editable={editable}
              menuKeys={editable ? selection.keys : []}
              onOpenMenu={items == null ? undefined : (keys, at) => open({ keys, at })}
            />
            {editable && <DimensionGrips selected={selection.keys} />}
            {editable && <Spacing.SpacingBars selected={selection.keys} />}
            {editable && <Select.Clicks selection={selection} />}
            <SelectContext value={selection.select}>
              <Menu.OpenContext value={open}>{children}</Menu.OpenContext>
            </SelectContext>
            {editable && <Convert />}
            {filter}
            {!editable && lens !== "all" && <LineHover />}
            <PipeIndicators explained={!editable && !tooltipsDisabled} />
            {!editable && !tooltipsDisabled && <HoverTooltip />}
            {nodes.length === 0 && emptyContent != null && (
              <Flex.Box center className={CSS.BE("schematic", "empty")}>
                {emptyContent}
              </Flex.Box>
            )}
            {menu}
          </Diagram.Diagram>
        </Node.GroupBox.Held.Context>
      </MultiContext>
    </FocusContext>
  );
};

interface ProviderProps
  extends
    PropsWithChildren,
    Pick<LinesProviderProps, "snap">,
    Pick<Problem.ProviderProps, "visible" | "editable"> {}

/** Provider holds what the symbols and the lines of the schematic read. */
const Provider = ({
  snap,
  visible,
  editable,
  children,
}: ProviderProps): ReactElement => {
  const parentOf = useParentOf();
  const locked = useLocked();
  const lock = useLock();
  const seen = useSeen();
  return (
    <Node.GroupBox.Parents.Context value={parentOf}>
      <Node.GroupBox.Locked.Context
        value={[...locked]}
        onItem={(key) => lock.set([String(key)], !locked.has(String(key)))}
      >
        <Node.GroupBox.Seen.Context value={seen}>
          <HighlightProvider>
            <DragScope>
              <Problem.Provider visible={visible} editable={editable}>
                <Lens.Focus />
                <LinesProvider snap={snap}>
                  <Node.Grid.DropScope>
                    <Tooltip.Provider>{children}</Tooltip.Provider>
                  </Node.Grid.DropScope>
                </LinesProvider>
              </Problem.Provider>
            </DragScope>
          </HighlightProvider>
        </Node.GroupBox.Seen.Context>
      </Node.GroupBox.Locked.Context>
    </Node.GroupBox.Parents.Context>
  );
};

/** Schematic draws the schematic in scope, for a person to operate or to edit. */
export const Schematic = (props: SchematicProps): ReactElement => {
  const { editable, visible, lens = "all", snap } = props;
  return (
    <Lens.Provider lens={editable ? "all" : lens}>
      <Diagram.Provider>
        <Provider snap={snap} visible={visible} editable={editable}>
          <Canvas {...props} />
        </Provider>
      </Diagram.Provider>
    </Lens.Provider>
  );
};

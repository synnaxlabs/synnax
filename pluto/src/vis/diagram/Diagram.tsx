// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/vis/diagram/Diagram.css";
import "@xyflow/react/dist/base.css";

import type { Component } from "@synnaxlabs/lyra/component";
import {
  useCombinedRefs,
  useDebouncedCallback,
  useSyncedRef,
} from "@synnaxlabs/lyra/hooks";
import { useMemoCompare } from "@synnaxlabs/lyra/memo";
import { Theming } from "@synnaxlabs/lyra/theming";
import { Triggers } from "@synnaxlabs/lyra/triggers";
import { blockActivation, isInputOrContentEditable } from "@synnaxlabs/lyra/util";
import { box, type dimensions, TimeSpan, xy } from "@synnaxlabs/x";
import {
  type Connection as RFConnection,
  type ConnectionLineComponentProps as RFConnectionLineProps,
  ConnectionMode,
  type Edge as RFEdge,
  type EdgeChange as RFEdgeChange,
  type EdgeChangeset,
  type EdgeProps as RFEdgeProps,
  type IsValidConnection,
  type Node as RFNode,
  type NodeChange as RFNodeChange,
  type NodeChangeset,
  type NodeProps as RFNodeProps,
  type ProOptions,
  ReactFlow,
  type ReactFlowProps,
  ReactFlowProvider,
  SelectionMode,
  useConnection,
  type Viewport as RFViewport,
} from "@xyflow/react";
import {
  type ClipboardEvent as ReactClipboardEvent,
  type ComponentPropsWithRef,
  type FC,
  Fragment,
  type KeyboardEvent,
  memo,
  type MouseEvent as ReactMouseEvent,
  type PropsWithChildren,
  type ReactElement,
  useEffect,
  useRef,
  useState,
} from "react";
import type { z } from "zod";

import { Aether } from "@/aether";
import { CSS } from "@/css";
import { Viewport as BaseViewport } from "@/viewport";
import { Canvas } from "@/vis/canvas";
import { diagram } from "@/vis/diagram/aether";
import type { SelectionKeys } from "@/vis/diagram/clipboard";
import { Context } from "@/vis/diagram/Context";
import {
  calculateCursorPosition,
  internalNodeBox,
  partitionNodeChanges,
} from "@/vis/diagram/util";
import { View } from "@/vis/diagram/view";

const sameNode = (a: RFNode, b: RFNode): boolean =>
  a.id === b.id &&
  a.type === b.type &&
  a.zIndex === b.zIndex &&
  a.position.x === b.position.x &&
  a.position.y === b.position.y &&
  a.selected === b.selected &&
  a.draggable === b.draggable &&
  a.data === b.data &&
  a.dragHandle === b.dragHandle &&
  a.measured?.width === b.measured?.width &&
  a.measured?.height === b.measured?.height;

const sameEdge = (a: RFEdge, b: RFEdge): boolean =>
  a.id === b.id &&
  a.source === b.source &&
  a.target === b.target &&
  a.sourceHandle === b.sourceHandle &&
  a.targetHandle === b.targetHandle &&
  a.selected === b.selected &&
  a.markerEnd === b.markerEnd;

/** Kept holds the React Flow node and edge objects of the last render, by key. */
interface Kept {
  nodes: Map<string, RFNode>;
  edges: Map<string, RFEdge>;
}

const createKept = (): Kept => ({ nodes: new Map(), edges: new Map() });

/** keep returns next with each item that equals the kept one of its key swapped for the
 * kept one, then keeps the result. React Flow draws an item again only when its object
 * changes, so a drag draws only what moved. */
const keep = <T extends { id: string }>(
  kept: Map<string, T>,
  next: T[],
  same: (a: T, b: T) => boolean,
): T[] => {
  const out = next.map((item) => {
    const prev = kept.get(item.id);
    return prev != null && same(prev, item) ? prev : item;
  });
  kept.clear();
  for (const item of out) kept.set(item.id, item);
  return out;
};

export interface NodeProps {
  nodeKey: string;
  position: xy.XY;
  selected: boolean;
  draggable: boolean;
}

export interface RendererConfig {
  /** Renders each node by key. */
  node: Component.RenderProp<NodeProps, ReactElement>;
  /** Renders each edge; falls back to React Flow's default edge when omitted. */
  edge?: Component.RenderProp<diagram.EdgeProps, ReactElement>;
  /** Renders the line shown while dragging a new connection. */
  connectionLine?: Component.RenderProp<diagram.ConnectionLineProps, ReactElement>;
  /** Wraps the diagram inside the React Flow store context, above all renderers. */
  Provider?: FC<PropsWithChildren>;
}

const isValidConnection: IsValidConnection = (): boolean => true;

const EDITABLE_PROPS: ReactFlowProps = {
  nodesDraggable: true,
  nodesConnectable: true,
  elementsSelectable: true,
  nodesFocusable: true,
  zoomOnDoubleClick: false,
  nodeDragThreshold: 5,
  reconnectRadius: 15,
  connectionRadius: 30,
};

// The canvas stays navigable outside edit mode: Shift+drag pans, scroll and pinch zoom,
// and selection is fully off so Shift can never start a rubber-band box.
const NOT_EDITABLE_PROPS: ReactFlowProps = {
  connectionRadius: 0,
  nodesDraggable: false,
  nodesConnectable: false,
  elementsSelectable: false,
  panOnDrag: false,
  panActivationKeyCode: "Shift",
  selectionOnDrag: false,
  selectionKeyCode: null,
  panOnScroll: false,
  zoomOnScroll: true,
  zoomOnDoubleClick: false,
  zoomOnPinch: true,
  edgesFocusable: false,
  edgesReconnectable: false,
  nodesFocusable: false,
  reconnectRadius: 0,
};

const PRO_OPTIONS: ProOptions = {
  hideAttribution: true,
};

// Holding one of these turns a click into a toggle of that element in the selection.
// Meta covers macOS, Control covers Windows and Linux, and Shift covers both.
const MULTI_SELECT_KEY_CODES = ["Meta", "Control", "Shift"];

// A modified click on a node or edge belongs to the selection, so only a click on the
// empty canvas resets the zoom.
const ELEMENT_SELECTOR = ".react-flow__node, .react-flow__edge";

export type ClipboardHandler = (
  this: void,
  e: ReactClipboardEvent<HTMLDivElement>,
  cursor: xy.XY,
) => void;

export interface DiagramProps
  extends
    Omit<ComponentPropsWithRef<"div">, "onError" | "onCopy" | "onCut" | "onPaste">,
    Pick<z.infer<typeof diagram.Diagram.stateZ>, "visible" | "autoRenderInterval">,
    Aether.ComponentProps,
    Pick<
      ReactFlowProps,
      | "minZoom"
      | "maxZoom"
      | "fitViewOptions"
      | "snapGrid"
      | "snapToGrid"
      | "onNodeClick"
      | "onNodeDoubleClick"
      | "onNodeMouseMove"
      | "onNodeMouseLeave"
      | "onNodeDragStart"
      | "edgesReconnectable"
      | "isValidConnection"
    > {
  edges: diagram.Edge[];
  nodes: diagram.Node[];
  onNodesChange: (changes: diagram.NodeChange[]) => void;
  onEdgesChange: (changes: diagram.EdgeChange[]) => void;
  selected?: string[];
  onSelectionChange?: (selected: string[]) => void;
  editable: boolean;
  onEditableChange: (v: boolean) => void;
  onViewportChange: (vp: diagram.Viewport) => void;
  viewport: diagram.Viewport;
  fitViewOnResize: boolean;
  setFitViewOnResize: (v: boolean) => void;
  viewportMode: BaseViewport.Mode;
  onViewportModeChange: (v: BaseViewport.Mode) => void;
  triggers?: BaseViewport.UseTriggers;
  dragHandleSelector?: string;
  /**
   * Called when a copy event fires on the diagram. The second argument is the
   * cursor position in diagram space at the moment of the copy, derived from
   * the most recent mousemove over the diagram.
   */
  onCopy?: ClipboardHandler;
  /**
   * Called when a cut event fires on the diagram. The second argument is the
   * cursor position in diagram space at the moment of the cut, derived from
   * the most recent mousemove over the diagram. Ignored when not editable.
   */
  onCut?: ClipboardHandler;
  /**
   * Called when a paste event fires on the diagram. The second argument is the
   * cursor position in diagram space at the moment of the paste, derived from
   * the most recent mousemove over the diagram. Ignored when not editable.
   */
  onPaste?: ClipboardHandler;
  /**
   * Called when a person deletes the selection, in place of a remove change for each
   * item. It lists the removed nodes and the selected edges, but not the edges joined
   * to a removed node, which go with that node. One delete is then one change.
   */
  onDelete?: (keys: SelectionKeys) => void;
}

const DELETE_KEY_CODES: Triggers.Trigger = ["Backspace", "Delete"];
const FIT_VIEW_DEBOUNCE = TimeSpan.milliseconds(50);

export const create = ({
  node: nodeRenderer,
  edge: edgeRenderer,
  connectionLine: connectionLineRenderer,
  Provider = Fragment,
}: RendererConfig): FC<DiagramProps> => {
  const NodeWrapper = memo(
    ({
      id,
      positionAbsoluteX: x,
      positionAbsoluteY: y,
      selected = false,
      draggable = true,
    }: RFNodeProps): ReactElement => {
      const position = { x, y };
      return nodeRenderer({ nodeKey: id, position, selected, draggable });
    },
  );
  NodeWrapper.displayName = "NodeWrapper";

  const nodeTypes = { custom: NodeWrapper };

  const EdgeWrapper = memo(
    ({
      id,
      sourceX,
      sourceY,
      sourcePosition,
      targetX,
      targetY,
      targetPosition,
      source,
      target,
      selected = false,
    }: RFEdgeProps): ReactElement => {
      const s = diagram.createEndpoint(sourceX, sourceY, sourcePosition);
      const t = diagram.createEndpoint(targetX, targetY, targetPosition);
      return edgeRenderer!({
        edgeKey: id,
        source: s,
        target: t,
        sourceNode: source,
        targetNode: target,
        selected,
      });
    },
  );
  EdgeWrapper.displayName = "EdgeWrapper";

  const edgeTypes = edgeRenderer != null ? { default: EdgeWrapper } : undefined;

  const ConnectionLine = (rf: RFConnectionLineProps): ReactElement =>
    connectionLineRenderer!({
      source: diagram.createEndpoint(rf.fromX, rf.fromY, rf.fromPosition),
      target: diagram.createEndpoint(rf.toX, rf.toY, rf.toPosition),
      sourceNode: rf.fromNode.id,
      sourceParam: rf.fromHandle.id ?? "",
      targetNode: rf.toNode?.id ?? null,
      targetParam: rf.toHandle?.id ?? null,
      sourceBox: internalNodeBox(rf.fromNode),
      targetBox: internalNodeBox(rf.toNode),
      status: rf.connectionStatus,
      style: rf.connectionLineStyle ?? {},
    });

  const defaultEdgeOptions = {
    type: edgeRenderer != null ? "default" : "smoothstep",
  };

  const Base = ({
    ref,
    aetherKey,
    onNodesChange,
    onEdgesChange,
    nodes,
    edges,
    selected,
    onSelectionChange,
    onEditableChange,
    editable,
    viewport,
    triggers: pTriggers,
    onViewportChange,
    fitViewOnResize,
    setFitViewOnResize,
    visible,
    fitViewOptions = diagram.FIT_VIEW_OPTIONS,
    className,
    dragHandleSelector,
    snapToGrid = false,
    viewportMode,
    onViewportModeChange,
    autoRenderInterval,
    onDoubleClick,
    onCopy,
    onCut,
    onPaste,
    onDelete,
    onMouseMove,
    onContextMenu,
    ...rest
  }: DiagramProps): ReactElement => {
    const { path, setState } = Aether.useLifecycle({
      aetherKey,
      type: diagram.Diagram.TYPE,
      schema: diagram.diagramStateZ,
      initialState: {
        position: viewport.position,
        region: box.ZERO,
        zoom: viewport.zoom,
        visible,
        autoRenderInterval,
      },
    });
    useEffect(
      () => setState((prev) => ({ ...prev, visible, autoRenderInterval })),
      [visible, autoRenderInterval],
    );

    const fitView = View.useFit();
    const debouncedFitView = useDebouncedCallback(
      (args: diagram.FitViewOptions) => fitView(args),
      FIT_VIEW_DEBOUNCE,
      [fitView],
    );

    // React Flow fits its view against the container it mounts into, so mounting
    // against an unsized one (a tab whose content is not currently hosted in the DOM)
    // would report a nonsense viewport to the caller.
    const [isSized, setIsSized] = useState(false);
    const resizeRef = Canvas.useRegion((region) => {
      setIsSized(!box.areaIsZero(region));
      if (fitViewOnResize) debouncedFitView(fitViewOptions);
      setState((prev) => ({ ...prev, region }));
    });

    View.useInitialFit(visible && isSized, fitViewOptions);

    const triggers = useMemoCompare(
      () => pTriggers ?? BaseViewport.DEFAULT_TRIGGERS.zoom,
      Triggers.compareModeConfigs,
      [pTriggers],
    );

    const triggerRef = useRef<HTMLDivElement>(null);
    const viewportRef = useRef<RFViewport | null>(null);
    const handleViewportChange = (vp: RFViewport): void => {
      // Set before the dedupe: a remounted React Flow reports an unchanged viewport
      // on a fresh element that has no variable yet.
      triggerRef.current?.style.setProperty(CSS.variable("diagram-zoom"), `${vp.zoom}`);
      const prev = viewportRef.current;
      if (prev != null && prev.x === vp.x && prev.y === vp.y && prev.zoom === vp.zoom)
        return;
      viewportRef.current = vp;
      if (isNaN(vp.x) || isNaN(vp.y) || isNaN(vp.zoom)) return;
      setState((prev) => ({ ...prev, position: vp, zoom: vp.zoom }));
      onViewportChange(diagram.translateViewportBackward(vp));
    };
    View.useOnChange(handleViewportChange);

    // A class on the diagram, unlike a :has() rule, restyles only the elements that
    // depend on it when a connection starts or ends.
    const connecting = useConnection((c) => c.inProgress);
    const selectedSet = new Set(selected);
    const selectedRef = useSyncedRef(selectedSet);

    const [kept] = useState(createKept);
    const rfEdges = keep(
      kept.edges,
      diagram.translateEdgesForward(edges, selectedSet),
      sameEdge,
    );
    const [measured, setMeasured] = useState<Record<string, dimensions.Dimensions>>({});
    const rfNodes = keep(
      kept.nodes,
      diagram
        .translateNodesForward(nodes, selectedSet, dragHandleSelector)
        .map((node) => ({ ...node, measured: measured[node.id] })),
      sameNode,
    );

    const processChanges = <
      RFChange extends RFEdgeChange | RFNodeChange,
      Change extends diagram.EdgeChange | diagram.NodeChange,
    >(
      rfChanges: Iterable<RFChange>,
      translate: (c: RFChange) => Change | null,
      onMutations: (changes: Change[]) => void,
    ): void => {
      const mutations: Change[] = [];
      let nextSelected: Set<string> | undefined;
      for (const change of rfChanges) {
        const translated = translate(change);
        if (translated == null) continue;
        if (translated.type === "select") {
          if (nextSelected === undefined) nextSelected = new Set(selectedRef.current);
          if (translated.selected) nextSelected.add(translated.key);
          else nextSelected.delete(translated.key);
          continue;
        }
        if (translated.type === "remove") {
          if (nextSelected === undefined) nextSelected = new Set(selectedRef.current);
          nextSelected.delete(translated.key);
        }
        mutations.push(translated);
      }
      if (nextSelected !== undefined) {
        selectedRef.current = nextSelected;
        onSelectionChange?.([...nextSelected]);
      }
      if (mutations.length > 0) onMutations(mutations);
    };

    const handleNodesChange = (changes: NodeChangeset) => {
      const { passthrough, sizes, removed } = partitionNodeChanges(changes);
      if (sizes.length > 0 || removed.length > 0)
        setMeasured((prev) => {
          const next = { ...prev };
          for (const [key, d] of sizes) next[key] = d;
          for (const key of removed) delete next[key];
          return next;
        });
      if (passthrough.length > 0)
        processChanges(passthrough, diagram.translateNodeChangeForward, onNodesChange);
    };

    const handleEdgesChange = (changes: EdgeChangeset) =>
      processChanges(changes, diagram.translateEdgeChangeForward, onEdgesChange);

    const handleBeforeDelete = async (removed: {
      nodes: RFNode[];
      edges: RFEdge[];
    }): Promise<boolean> => {
      if (onDelete == null) return true;
      onDelete({
        nodes: removed.nodes.map((n) => n.id),
        edges: removed.edges.filter((e) => e.selected === true).map((e) => e.id),
      });
      const gone = new Set([...removed.nodes, ...removed.edges].map((el) => el.id));
      const next = new Set([...selectedRef.current].filter((k) => !gone.has(k)));
      selectedRef.current = next;
      onSelectionChange?.([...next]);
      return false;
    };

    const handleConnect = (conn: RFConnection) =>
      onEdgesChange([{ type: "add", edge: diagram.createEdgeFromConnection(conn) }]);

    const handleReconnect = (oldEdge: RFEdge, conn: RFConnection) =>
      onEdgesChange([diagram.createReconnect(oldEdge.id, conn)]);

    const editableProps = editable ? EDITABLE_PROPS : NOT_EDITABLE_PROPS;
    const { dark } = Theming.use();

    Triggers.use({
      triggers: triggers.modes.zoomReset,
      callback: ({ stage, cursor, target }: Triggers.UseEvent) => {
        const reg = triggerRef.current;
        if (reg == null || stage !== "start" || !box.contains(reg, cursor)) return;
        if (target.closest(ELEMENT_SELECTOR) != null) return;
        fitView();
      },
    });

    const { select, pan, zoom } = triggers.modes;
    const selectTriggers = Triggers.purgeMouse(select)[0] ?? null;
    const panTriggers = Triggers.purgeMouse(pan)[0] ?? null;
    const zoomTriggers = Triggers.purgeMouse(zoom)[0] ?? null;
    const triggerProps: Partial<ReactFlowProps> = {
      selectionOnDrag: selectTriggers == null,
      panOnDrag: panTriggers == null,
      selectionKeyCode: selectTriggers,
      panActivationKeyCode: panTriggers,
      zoomActivationKeyCode: zoomTriggers,
    };

    const containerRefs = useCombinedRefs(ref, resizeRef);

    const ctxValue = {
      visible,
      editable,
      onEditableChange,
      fitViewOnResize,
      setFitViewOnResize,
      fitViewOptions,
      viewportMode,
      onViewportModeChange,
      triggers,
    };

    const defautlViewport = diagram.translateViewportForward(viewport);

    const viewportSyncRef = useSyncedRef(viewport);
    const cursorRef = useRef<xy.XY>(xy.ZERO);

    const handleMouseMove = (e: ReactMouseEvent<HTMLDivElement>): void => {
      cursorRef.current = xy.construct(e.nativeEvent);
      onMouseMove?.(e);
    };

    const cursorInDiagramSpace = (target: HTMLDivElement): xy.XY =>
      calculateCursorPosition(
        box.construct(target),
        cursorRef.current,
        viewportSyncRef.current,
      );

    const handleCopy = (e: ReactClipboardEvent<HTMLDivElement>): void => {
      onCopy?.(e, cursorInDiagramSpace(e.currentTarget));
    };

    const handleCut = (e: ReactClipboardEvent<HTMLDivElement>): void => {
      if (!editable) return;
      onCut?.(e, cursorInDiagramSpace(e.currentTarget));
    };

    const handlePaste = (e: ReactClipboardEvent<HTMLDivElement>): void => {
      if (!editable) return;
      onPaste?.(e, cursorInDiagramSpace(e.currentTarget));
    };

    // Space and Enter would click whichever control holds focus. Triggers and React
    // Flow ignore defaultPrevented, so shortcuts and selection still fire. A dialog
    // opened from a node portals out of this element, hence the contains check.
    const handleActivationKey = (e: KeyboardEvent<HTMLDivElement>): void => {
      if (!(e.target instanceof Node) || !e.currentTarget.contains(e.target)) return;
      if (isInputOrContentEditable(e)) return;
      blockActivation(e);
    };

    return (
      <div
        className={CSS.BE("diagram", "container")}
        ref={containerRefs}
        onDoubleClick={onDoubleClick}
        onCopy={handleCopy}
        onCut={handleCut}
        onPaste={handlePaste}
        onMouseMove={handleMouseMove}
        onContextMenu={onContextMenu}
        onKeyDownCapture={handleActivationKey}
        onKeyUpCapture={handleActivationKey}
        tabIndex={-1}
      >
        <Context value={ctxValue}>
          <Aether.Composite path={path}>
            {visible && isSized && (
              <ReactFlow
                {...triggerProps}
                className={CSS.cls(
                  className,
                  CSS.B("diagram"),
                  CSS.editable(editable),
                  connecting && CSS.BM("diagram", "connecting"),
                  CSS.BE("symbol", "container"),
                )}
                nodes={rfNodes}
                edges={rfEdges}
                nodeTypes={nodeTypes}
                edgeTypes={edgeTypes}
                ref={triggerRef}
                onNodesChange={handleNodesChange}
                onEdgesChange={handleEdgesChange}
                onBeforeDelete={handleBeforeDelete}
                onConnect={handleConnect}
                onReconnect={handleReconnect}
                connectionLineComponent={
                  connectionLineRenderer != null ? ConnectionLine : undefined
                }
                defaultViewport={defautlViewport}
                elevateEdgesOnSelect
                defaultEdgeOptions={defaultEdgeOptions}
                minZoom={fitViewOptions.minZoom}
                maxZoom={fitViewOptions.maxZoom}
                isValidConnection={isValidConnection}
                connectionMode={ConnectionMode.Loose}
                selectionMode={SelectionMode.Partial}
                multiSelectionKeyCode={MULTI_SELECT_KEY_CODES}
                proOptions={PRO_OPTIONS}
                deleteKeyCode={DELETE_KEY_CODES}
                snapToGrid={snapToGrid}
                forceColorMode={dark ? "dark" : "light"}
                {...rest}
                {...editableProps}
                nodesDraggable={editable}
              />
            )}
          </Aether.Composite>
        </Context>
      </div>
    );
  };

  const Diagram: FC<DiagramProps> = (props) => (
    <ReactFlowProvider>
      <Provider>
        <Base {...props} />
      </Provider>
    </ReactFlowProvider>
  );

  return Diagram;
};

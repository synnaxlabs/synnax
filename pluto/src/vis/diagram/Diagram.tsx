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
import { useMemoEach } from "@synnaxlabs/lyra/memo";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Theming } from "@synnaxlabs/lyra/theming";
import { blockActivation, isInputOrContentEditable } from "@synnaxlabs/lyra/util";
import { box, type dimensions, record, TimeSpan, xy } from "@synnaxlabs/x";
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
  useReactFlow,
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
  type PointerEvent as ReactPointerEvent,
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
import {
  DELETE_COMMAND,
  TOGGLE_SNAP_COMMAND,
  ZOOM_COMMANDS,
} from "@/vis/diagram/Commands";
import { Context } from "@/vis/diagram/Context";
import type { snap } from "@/vis/diagram/snap";
import { Guides, useSnap } from "@/vis/diagram/useSnap";
import {
  BOX_SELECTOR,
  calculateCursorPosition,
  internalNodeBox,
  ITEM_SELECTOR,
  itemUnder,
  partitionNodeChanges,
} from "@/vis/diagram/util";
import { View } from "@/vis/diagram/view";

const idOf = (item: { id: string }): string => item.id;

const itself = <T,>(item: T): T => item;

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

/**
 * The keys that turn a click into a toggle of that element in the selection. Command
 * (Control) is not one of these keys: held during a drag, it inverts snapping.
 */
export const MULTI_SELECT_KEYS: string[] = ["Shift"];

const KEY_CODES: Record<BaseViewport.Modifier, string[]> = {
  Shift: ["Shift"],
  Alt: ["Alt"],
  Mod: ["Meta", "Control"],
};

/**
 * @returns the React Flow key code of the first gesture of a mode that holds a key, or
 * null when a plain drag starts the mode.
 */
const keyCodeOf = (gestures: BaseViewport.Gesture[]): string[] | null => {
  const modifier = gestures.find((g) => g.modifier != null)?.modifier;
  return modifier == null ? null : KEY_CODES[modifier];
};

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
      | "onNodeDragStop"
      | "onSelectionDragStart"
      | "onSelectionDragStop"
      | "edgesReconnectable"
      | "isValidConnection"
      | "elevateNodesOnSelect"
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
  /**
   * The part of each side of the canvas, in pixels, that a panel over it covers. Every
   * fit frames the nodes in the rest of the canvas, or in the whole canvas along an
   * axis that the inset covers.
   */
  inset?: diagram.Inset;
  viewportMode: BaseViewport.Mode;
  onViewportModeChange: (v: BaseViewport.Mode) => void;
  gestures?: BaseViewport.Gestures;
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
   * Returns the node at the client point that React Flow does not report, such as one
   * that lets the pointer through, or null to keep hit, the node that took the pointer.
   */
  pointedNode?: (client: xy.XY, hit: string | null) => string | null;
  /**
   * Called when a person deletes the selection, in place of a remove change for each
   * item. It lists the removed nodes and the selected edges, but not the edges joined
   * to a removed node, which go with that node. One delete is then one change.
   */
  onDelete?: (keys: SelectionKeys) => void;
  /** How drags and arrow keys snap the nodes. Without it, nothing snaps. */
  snap?: snap.State;
  onSnapChange?: (state: snap.State) => void;
}

const FIT_VIEW_DEBOUNCE = TimeSpan.milliseconds(50);

const ZOOMS = record.keys(ZOOM_COMMANDS);

const NOOP = (): void => {};

// Handles keep their size on screen up to 100% and grow with the square root of the
// zoom above it, so they stay easy to see and hit when zoomed in.
const handleScale = (zoom: number): number =>
  zoom <= 1 ? 1 / zoom : 1 / Math.sqrt(zoom);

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
    gestures = BaseViewport.ZOOM_GESTURES,
    onViewportChange,
    fitViewOnResize,
    setFitViewOnResize,
    visible,
    fitViewOptions = diagram.FIT_VIEW_OPTIONS,
    inset,
    minZoom = diagram.MIN_ZOOM,
    maxZoom = diagram.MAX_ZOOM,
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
    pointedNode,
    onDelete,
    onMouseMove,
    onContextMenu,
    onNodeDragStart,
    onNodeMouseLeave,
    snap: snapState,
    onSnapChange = NOOP,
    children,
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

    const fitOptions = { ...fitViewOptions, inset };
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
      if (fitViewOnResize) debouncedFitView(fitOptions);
      setState((prev) => ({ ...prev, region }));
    });

    View.useInitialFit(visible && isSized, fitOptions);

    const flowRef = useRef<HTMLDivElement>(null);
    const viewportRef = useRef<RFViewport | null>(null);
    const handleViewportChange = (vp: RFViewport): void => {
      // Set before the dedupe: a remounted React Flow reports an unchanged viewport
      // on a fresh element that has no variable yet.
      const style = flowRef.current?.style;
      style?.setProperty(CSS.variable("diagram-zoom"), `${vp.zoom}`);
      style?.setProperty(
        CSS.variable("diagram-handle-scale"),
        `${handleScale(vp.zoom)}`,
      );
      const prev = viewportRef.current;
      if (prev != null && prev.x === vp.x && prev.y === vp.y && prev.zoom === vp.zoom)
        return;
      viewportRef.current = vp;
      if (isNaN(vp.x) || isNaN(vp.y) || isNaN(vp.zoom)) return;
      setState((prev) => ({ ...prev, position: vp, zoom: vp.zoom }));
      onViewportChange(diagram.translateViewportBackward(vp));
    };
    View.useOnChange(handleViewportChange);

    const selectedSet = new Set(selected);
    const selectedRef = useSyncedRef(selectedSet);

    // React Flow draws an item again only when its object changes, so a drag draws only
    // what moved.
    const rfEdges = useMemoEach(
      diagram.translateEdgesForward(edges, selectedSet),
      idOf,
      diagram.sameEdge,
      itself,
    );
    const [measured, setMeasured] = useState<Record<string, dimensions.Dimensions>>({});
    const rfNodes = useMemoEach(
      diagram
        .translateNodesForward(nodes, selectedSet, dragHandleSelector)
        .map((node) => ({ ...node, measured: measured[node.id] })),
      idOf,
      diagram.sameNode,
      itself,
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

    const snapping = useSnap({ state: snapState, nodes, edges });

    const handleNodeDragStart: typeof onNodeDragStart = (e, node, dragged) => {
      snapping.onDragStart(e, node);
      onNodeDragStart?.(e, node, dragged);
    };

    const hoveredNodeRef = useRef<string | null>(null);
    const cursorRef = useRef<xy.XY>(xy.ZERO);
    const handleNodeMouseEnter: ReactFlowProps["onNodeMouseEnter"] = (_, node) => {
      hoveredNodeRef.current = node.id;
    };
    const handleNodeMouseLeave: typeof onNodeMouseLeave = (e, node) => {
      if (hoveredNodeRef.current === node.id) hoveredNodeRef.current = null;
      onNodeMouseLeave?.(e, node);
    };

    const handleNodesChange = (changeset: NodeChangeset) => {
      const changes = snapping.apply(changeset);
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

    const handlePointerDownCapture = (e: ReactPointerEvent<HTMLDivElement>): void => {
      if (BaseViewport.modeOf(gestures, e.button, e) !== "zoomReset") return;
      // A modified click on a node or edge belongs to the selection, so only a click on
      // the empty canvas resets the zoom. In the box around a selection, the click acts
      // on what lies under the box.
      const target = e.target instanceof Element ? e.target : null;
      const item =
        target?.closest(BOX_SELECTOR) != null
          ? itemUnder({ x: e.clientX, y: e.clientY })
          : target?.closest(ITEM_SELECTOR);
      if (item != null) return;
      fitView(fitOptions);
    };

    const selectKeyCode = keyCodeOf(gestures.select);
    const panKeyCode = keyCodeOf(gestures.pan);
    const gestureProps: Partial<ReactFlowProps> = {
      selectionOnDrag: selectKeyCode == null,
      panOnDrag: panKeyCode == null,
      selectionKeyCode: selectKeyCode,
      panActivationKeyCode: panKeyCode,
      zoomActivationKeyCode: keyCodeOf(gestures.zoom),
    };

    const containerRef = useRef<HTMLDivElement>(null);
    const containerRefs = useCombinedRefs(ref, resizeRef, containerRef);
    // The focus is on the diagram when it is in the container, outside a text field.
    const handleHasFocus = (): boolean => {
      const container = containerRef.current;
      const active = document.activeElement;
      if (container == null || active == null || !container.contains(active))
        return false;
      return !isInputOrContentEditable({ target: active });
    };

    const applyZoom = View.useZoom(fitOptions);
    const { getNodes, getEdges, deleteElements } = useReactFlow();
    // Deletes as React Flow's own delete key would, so onDelete still decides.
    const handleDeleteSelection = (): void => {
      void deleteElements({
        nodes: getNodes().filter((n) => n.selected === true),
        edges: getEdges().filter((e) => e.selected === true),
      });
    };
    const handleToggleSnap = (): void => {
      if (snapState != null)
        onSnapChange({ ...snapState, disabled: !snapState.disabled });
    };

    const ctxValue = {
      visible,
      editable,
      onEditableChange,
      fitViewOnResize,
      setFitViewOnResize,
      fitViewOptions: fitOptions,
      viewportMode,
      onViewportModeChange,
      gestures,
      hasFocus: handleHasFocus,
      hoveredNode: () =>
        pointedNode?.(cursorRef.current, hoveredNodeRef.current) ??
        hoveredNodeRef.current,
      zoom: applyZoom,
      snap: snapState,
      onSnapChange,
    };

    const defautlViewport = diagram.translateViewportForward(viewport);

    const viewportSyncRef = useSyncedRef(viewport);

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

    // A text field in the diagram, such as a search field in a child panel, keeps its
    // own clipboard.
    const handleCopy = (e: ReactClipboardEvent<HTMLDivElement>): void => {
      if (isInputOrContentEditable(e)) return;
      onCopy?.(e, cursorInDiagramSpace(e.currentTarget));
    };

    const handleCut = (e: ReactClipboardEvent<HTMLDivElement>): void => {
      if (!editable || isInputOrContentEditable(e)) return;
      onCut?.(e, cursorInDiagramSpace(e.currentTarget));
    };

    const handlePaste = (e: ReactClipboardEvent<HTMLDivElement>): void => {
      if (!editable || isInputOrContentEditable(e)) return;
      onPaste?.(e, cursorInDiagramSpace(e.currentTarget));
    };

    // Space and Enter would click whichever control holds focus. Shortcuts and React
    // Flow ignore defaultPrevented, so they and the selection still fire. A dialog
    // opened from a node portals out of this element, hence the contains check.
    const handleActivationKey = (e: KeyboardEvent<HTMLDivElement>): void => {
      if (!(e.target instanceof Node) || !e.currentTarget.contains(e.target)) return;
      if (isInputOrContentEditable(e)) return;
      blockActivation(e);
    };

    const handleKeyDownCapture = (e: KeyboardEvent<HTMLDivElement>): void => {
      handleActivationKey(e);
      snapping.onKeyDownCapture(e);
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
        onKeyDownCapture={handleKeyDownCapture}
        onKeyDown={snapping.onKeyDown}
        onKeyUpCapture={handleActivationKey}
        tabIndex={-1}
      >
        <Context value={ctxValue}>
          <Shortcut.Area active keysActive={handleHasFocus}>
            {ZOOMS.map((command) => (
              <Shortcut.Handler
                key={command}
                command={ZOOM_COMMANDS[command]}
                onRun={() => applyZoom(command)}
              />
            ))}
            {editable && (
              <Shortcut.Handler
                command={DELETE_COMMAND}
                onRun={handleDeleteSelection}
              />
            )}
          </Shortcut.Area>
          {editable && snapState != null && (
            <Shortcut.Handler command={TOGGLE_SNAP_COMMAND} onRun={handleToggleSnap} />
          )}
          <Aether.Composite path={path}>
            {visible && isSized && (
              <ReactFlow
                {...gestureProps}
                className={CSS.cls(
                  className,
                  CSS.B("diagram"),
                  CSS.editable(editable),
                  CSS.BE("symbol", "container"),
                )}
                nodes={rfNodes}
                edges={rfEdges}
                nodeTypes={nodeTypes}
                edgeTypes={edgeTypes}
                ref={flowRef}
                onPointerDownCapture={handlePointerDownCapture}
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
                minZoom={minZoom}
                maxZoom={maxZoom}
                isValidConnection={isValidConnection}
                connectionMode={ConnectionMode.Loose}
                selectionMode={SelectionMode.Partial}
                multiSelectionKeyCode={MULTI_SELECT_KEYS}
                proOptions={PRO_OPTIONS}
                deleteKeyCode={null}
                snapToGrid={snapToGrid}
                forceColorMode={dark ? "dark" : "light"}
                {...rest}
                {...editableProps}
                nodesDraggable={editable}
                onNodeDragStart={handleNodeDragStart}
                onNodeMouseEnter={handleNodeMouseEnter}
                onNodeMouseLeave={handleNodeMouseLeave}
              >
                {children}
                <Guides guides={snapping.guides} />
              </ReactFlow>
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

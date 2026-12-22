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

const KEY_CODES: Record<BaseViewport.Modifier, string[]> = {
  Shift: ["Shift"],
  Alt: ["Alt"],
  Mod: ["Meta", "Control"],
};

// The key that pans a diagram that no one can edit, in each mode.
const NOT_EDITABLE_PAN_MODIFIER: BaseViewport.Modifier = "Shift";

// The canvas stays navigable outside edit mode: Shift+drag pans, scroll and pinch zoom,
// and selection is fully off so Shift can never start a rubber-band box.
const NOT_EDITABLE_PROPS: ReactFlowProps = {
  connectionRadius: 0,
  nodesDraggable: false,
  nodesConnectable: false,
  elementsSelectable: false,
  panOnDrag: false,
  panActivationKeyCode: KEY_CODES[NOT_EDITABLE_PAN_MODIFIER],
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

const MULTI_SELECT_MODIFIER: BaseViewport.Modifier = "Shift";

/**
 * The keys that turn a click into a toggle of that element in the selection. Command
 * (Control) is not one of these keys: held during a drag, it inverts snapping.
 */
export const MULTI_SELECT_KEYS: string[] = KEY_CODES[MULTI_SELECT_MODIFIER];

// React Flow starts a mode with a key held when a gesture of the mode holds one, and
// then ignores the other gestures of the mode.
const modifierOf = (
  gestures: BaseViewport.Gesture[],
): BaseViewport.Modifier | undefined =>
  gestures.find((g) => g.modifier != null)?.modifier;

/**
 * @returns the React Flow key code of the first gesture of a mode that holds a key, or
 * null when a plain drag starts the mode.
 */
const keyCodeOf = (gestures: BaseViewport.Gesture[]): string[] | null => {
  const modifier = modifierOf(gestures);
  return modifier == null ? null : KEY_CODES[modifier];
};

export interface DescribeGesturesParams {
  gestures: BaseViewport.Gestures;
  /** Whether a person can edit the diagram now. */
  editable: boolean;
}

const ZOOM_DESCRIPTION: BaseViewport.GestureDescription = {
  key: "zoom",
  name: "Zoom",
  bindings: [BaseViewport.scrollBindingOf()],
};

const LEFT: BaseViewport.Gesture = { button: "left" };
const MIDDLE: BaseViewport.Gesture = { button: "middle" };

/**
 * @returns the mouse gestures of a diagram with the gestures, as a person reads them.
 */
export const describeGestures = ({
  gestures,
  editable,
}: DescribeGesturesParams): BaseViewport.GestureDescription[] => {
  const fit: BaseViewport.GestureDescription = {
    key: "fit",
    name: "Fit to view",
    bindings: gestures.zoomReset.map(BaseViewport.bindingOf),
  };
  // A diagram that no one can edit selects nothing.
  if (!editable)
    return [
      {
        key: "pan",
        name: "Pan",
        bindings: [
          BaseViewport.dragBindingOf({ ...LEFT, modifier: NOT_EDITABLE_PAN_MODIFIER }),
        ],
      },
      ZOOM_DESCRIPTION,
      fit,
    ];
  const panModifier = modifierOf(gestures.pan);
  return [
    {
      key: "select",
      name: "Select an area",
      bindings: [
        BaseViewport.dragBindingOf({ ...LEFT, modifier: modifierOf(gestures.select) }),
      ],
    },
    {
      key: "multi",
      name: "Add to or remove from the selection",
      bindings: [BaseViewport.bindingOf({ ...LEFT, modifier: MULTI_SELECT_MODIFIER })],
    },
    {
      key: "pan",
      name: "Pan",
      // React Flow pans on a left or a middle drag when no key starts a pan.
      bindings:
        panModifier == null
          ? [BaseViewport.dragBindingOf(LEFT), BaseViewport.dragBindingOf(MIDDLE)]
          : [BaseViewport.dragBindingOf({ ...LEFT, modifier: panModifier })],
    },
    ZOOM_DESCRIPTION,
    fit,
  ];
};

export type ClipboardHandler = (
  this: void,
  e: ReactClipboardEvent<HTMLDivElement>,
  cursor: xy.XY,
) => void;

export interface DiagramProps
  extends
    Omit<ComponentPropsWithRef<"div">, "onError" | "onCopy" | "onCut" | "onPaste">,
    Pick<z.infer<typeof diagram.Diagram.stateZ>, "visible">,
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
  /** A junction lets partner snapping follow a straight connection through it. */
  isJunction?: (key: string) => boolean;
  onSnapChange?: (state: snap.State) => void;
}

const FIT_VIEW_DEBOUNCE = TimeSpan.milliseconds(50);

const ZOOMS = record.keys(ZOOM_COMMANDS);
// A held key steps these zooms again on each repeat, as a held arrow key scrolls.
const STEPPED_ZOOMS = new Set<View.ZoomCommand>(["in", "out"]);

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
    minZoom = diagram.MIN_ZOOM,
    maxZoom = diagram.MAX_ZOOM,
    className,
    dragHandleSelector,
    snapToGrid = false,
    viewportMode,
    onViewportModeChange,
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
    isJunction,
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
      },
    });
    useEffect(() => setState((prev) => ({ ...prev, visible })), [visible]);

    const fitView = View.useFit();
    const isFitStale = View.useIsFitStale();
    // Edit mode keeps the view, so opening a toolbar does not move the symbols.
    const fitIfStale = (): void => {
      if (!editable && isFitStale()) fitView(fitViewOptions);
    };
    const debouncedFitView = useDebouncedCallback(
      () => {
        if (fitViewOnResize) fitView(fitViewOptions);
        else fitIfStale();
      },
      FIT_VIEW_DEBOUNCE,
      [fitView, fitViewOnResize, fitViewOptions, fitIfStale],
    );
    // The pane can change size in edit mode, as when a toolbar opens and stays open.
    useEffect(fitIfStale, [editable]);

    // React Flow fits its view against the container it mounts into, so mounting
    // against an unsized one (a tab whose content is not currently hosted in the DOM)
    // would report a nonsense viewport to the caller.
    const [isSized, setIsSized] = useState(false);
    const resizeRef = Canvas.useRegion((region) => {
      setIsSized(!box.areaIsZero(region));
      debouncedFitView();
      setState((prev) => ({ ...prev, region }));
    });

    View.useInitialFit(visible && isSized, fitViewOptions);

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

    const snapping = useSnap({ state: snapState, nodes, edges, isJunction });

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

    const resizePositions = useRef(new Map<string, xy.XY>());
    const setResizePosition = (key: string, position: xy.XY | null): void => {
      if (position == null) resizePositions.current.delete(key);
      else resizePositions.current.set(key, position);
    };

    const handleNodesChange = (changeset: NodeChangeset) => {
      let changes = snapping.apply(changeset);
      // React Flow emits no position from the bottom right. A drawing inside a frame
      // can move it from any corner. Keep its position and let the observer measure
      // the final size, since React Flow gives the size of a different box.
      for (const [id, position] of resizePositions.current) {
        const size = changes.find(
          (c) => c.type === "dimensions" && c.id === id && c.resizing != null,
        );
        if (size?.type !== "dimensions") continue;
        changes = changes.filter(
          (c) => c !== size && !(c.type === "position" && c.id === id),
        );
        if (size.resizing) changes.push({ type: "position", id, position });
        else resizePositions.current.delete(id);
      }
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
      fitView(fitViewOptions);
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

    const [container, setContainer] = useState<HTMLDivElement | null>(null);
    const containerRefs = useCombinedRefs(ref, resizeRef, setContainer);
    // The focus is on the diagram when it is in the container, outside a text field.
    const handleHasFocus = (): boolean => {
      const active = document.activeElement;
      if (container == null || active == null || !container.contains(active))
        return false;
      return !isInputOrContentEditable({ target: active });
    };

    const applyZoom = View.useZoom(fitViewOptions);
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
      container,
      visible,
      editable,
      onEditableChange,
      fitViewOnResize,
      setFitViewOnResize,
      fitViewOptions,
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
      setResizePosition,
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
                repeat={STEPPED_ZOOMS.has(command)}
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
      <View.FitProvider>
        <Provider>
          <Base {...props} />
        </Provider>
      </View.FitProvider>
    </ReactFlowProvider>
  );

  return Diagram;
};

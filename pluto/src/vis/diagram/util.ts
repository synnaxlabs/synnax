// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, dimensions, location, scale, xy } from "@synnaxlabs/x";
import type {
  InternalNode,
  NodeChange as RFNodeChange,
  ViewportStore,
} from "@xyflow/react";

import type { diagram } from "@/vis/diagram/aether";
import type { snap } from "@/vis/diagram/snap";

export const selectNode = (key: string): HTMLDivElement => {
  const el = document.querySelector(`[data-id="${key}"]`);
  if (el == null) throw new Error(`[diagram] - cannot find node with key: ${key}`);
  return el as HTMLDivElement;
};

/** BOX_SELECTOR matches the box around a selection, which covers its items. */
export const BOX_SELECTOR = ".react-flow__nodesselection";

/** ITEM_SELECTOR matches the nodes and edges of a diagram. */
export const ITEM_SELECTOR = ".react-flow__node, .react-flow__edge";

/**
 * itemUnder returns the node or edge that a press at the point would reach if the box
 * around a selection did not cover it, or null.
 */
export const itemUnder = (client: xy.XY): Element | null =>
  document
    .elementsFromPoint(client.x, client.y)
    .find((el) => el.closest(BOX_SELECTOR) == null)
    ?.closest(ITEM_SELECTOR) ?? null;

const NODE_CONTENT_SELECTOR = ".react-flow__node, .react-flow__node *";
const SELECTED_CONTENT_SELECTOR =
  ".react-flow__node.selected, .react-flow__node.selected *, .react-flow__edge.selected path";

/**
 * @returns the screen bounds of every node under root and everything rendered inside
 * it, or null when no node is rendered. React Flow only measures a node's own box,
 * which misses content positioned outside it (a label). With selected, the bounds span
 * only the selected nodes and edges.
 */
export const selectNodesScreenBounds = (
  root: HTMLElement,
  selected: boolean = false,
): box.Box | null => {
  const selector = selected ? SELECTED_CONTENT_SELECTOR : NODE_CONTENT_SELECTOR;
  const rects = Array.from(root.querySelectorAll(selector), (el) =>
    el.getBoundingClientRect(),
  ).filter((r) => r.width !== 0 && r.height !== 0);
  return rects.length === 0 ? null : box.bound(rects);
};

/** @returns the viewport zoom held in React Flow's store. */
export const selectZoom = ({ transform }: ViewportStore): number => transform[2];

/**
 * @returns the box, in flow coordinates, occupied by the given react-flow internal
 * node. Returns box.ZERO when the node is null or has not been measured yet, which is
 * the case for the connection target while the user is dragging over empty space.
 */
export const internalNodeBox = (node: InternalNode | null): box.Box => {
  if (node == null) return box.ZERO;
  const { width, height } = node.measured;
  if (width == null || height == null) return box.ZERO;
  return box.construct(node.internals.positionAbsolute, { width, height });
};

/**
 * nodeAt returns the key of the topmost node that holds a point in flow coordinates,
 * among the nodes that keep accepts, or null when none does. A node holds a point
 * within its measured box.
 */
export const nodeAt = (
  nodes: Iterable<InternalNode>,
  point: xy.XY,
  keep: (key: string) => boolean,
): string | null => {
  let top: InternalNode | null = null;
  for (const node of nodes) {
    if (!keep(node.id)) continue;
    const b = internalNodeBox(node);
    if (box.areaIsZero(b) || !box.contains(b, point)) continue;
    if (top == null || node.internals.z >= top.internals.z) top = node;
  }
  return top?.id ?? null;
};

interface HandleGeometry {
  id?: string | null;
  position: string;
  x: number;
  y: number;
  width: number;
  height: number;
}

export interface NodeGeometry {
  positionAbsolute: xy.XY;
  handleBounds?: {
    source?: HandleGeometry[] | null;
    target?: HandleGeometry[] | null;
  } | null;
}

// The connection point of a handle at origin, matching React Flow's getHandlePosition:
// the point sits on the handle's edge for its side, not at its center.
const endpointOf = (
  origin: xy.XY,
  { x, y, width: w, height: h, position: orientation }: HandleGeometry,
): diagram.EdgeEndpoint | null => {
  if (!location.isOuter(orientation)) return null;
  const at = xy.translate(origin, { x, y });
  switch (orientation) {
    case "top":
      return { position: xy.translateX(at, w / 2), orientation };
    case "right":
      return { position: xy.translate(at, { x: w, y: h / 2 }), orientation };
    case "bottom":
      return { position: xy.translate(at, { x: w / 2, y: h }), orientation };
    default:
      return { position: xy.translateY(at, h / 2), orientation };
  }
};

const handlesOf = ({ handleBounds }: Pick<NodeGeometry, "handleBounds">) => [
  ...(handleBounds?.source ?? []),
  ...(handleBounds?.target ?? []),
];

/**
 * @returns the connection point and side of a node's handle, or null when the named
 * handle is absent. An empty handleKey uses the first handle.
 */
export const resolveEndpoint = (
  geometry: NodeGeometry,
  handleKey: string,
): diagram.EdgeEndpoint | null => {
  const handles = handlesOf(geometry);
  const handle = handleKey ? handles.find((h) => h.id === handleKey) : handles[0];
  return handle == null ? null : endpointOf(geometry.positionAbsolute, handle);
};

/** Port is a handle of a node: its key, and its connection point and side. */
export interface Port extends diagram.EdgeEndpoint {
  /** The key of the handle, or an empty string for a handle with no key. */
  param: string;
}

/** @returns the ports of a node. */
export const portsOf = (geometry: NodeGeometry): Port[] =>
  handlesOf(geometry).flatMap((h) => {
    const end = endpointOf(geometry.positionAbsolute, h);
    return end == null ? [] : [{ param: h.id ?? "", ...end }];
  });

/** @returns the handles of a node as a snap reads them, from its top left corner. */
export const snapHandlesOf = ({
  handleBounds,
}: Pick<NodeGeometry, "handleBounds">): snap.Handle[] =>
  portsOf({ positionAbsolute: xy.ZERO, handleBounds }).flatMap(
    ({ param, position, orientation }) =>
      param === "" ? [] : [{ id: param, offset: position, side: orientation }],
  );

export class HandleLayout {
  node_: NodeLayout | null = null;
  position: xy.XY;
  orientation: location.Outer;
  /** The key of the handle, when the layout was read from a drawn node. */
  param?: string;

  constructor(position: xy.XY, orientation: location.Outer, param?: string) {
    this.position = position;
    this.orientation = orientation;
    this.param = param;
  }

  set node(node: NodeLayout) {
    this.node_ = node;
  }

  get node(): NodeLayout {
    if (this.node_ == null) throw new Error(`[schematic] - handle has no node`);
    return this.node_;
  }

  get absolutePosition(): xy.XY {
    return xy.translate(box.topLeft(this.node.box), this.position);
  }
}

export class NodeLayout {
  key: string;
  box: box.Box;
  handles: HandleLayout[];

  constructor(key: string, box: box.Box, handles: HandleLayout[]) {
    this.key = key;
    this.box = box;
    this.handles = handles;
    handles.forEach((h) => (h.node = this));
  }

  /** @returns a copy whose box and handles change apart from this layout's. */
  clone(): NodeLayout {
    const handles = this.handles.map(
      (h) => new HandleLayout(h.position, h.orientation, h.param),
    );
    return new NodeLayout(this.key, this.box, handles);
  }
}

const HANDLE_SIDE = /react-flow__handle-(left|right|top|bottom)/;

/**
 * measureNode reads how the canvas draws a node, scaled to the diagram by zoom: a box
 * at position with the drawn size, and the center and side of each handle from the top
 * left of the box. Use it where the React Flow store is out of reach, such as in a
 * toolbar outside the diagram.
 * @throws {Error} if the canvas does not draw the node, or a handle has no side.
 */
export const measureNode = (key: string, position: xy.XY, zoom: number): NodeLayout => {
  const el = selectNode(key);
  const drawn = box.construct(el);
  const handles = Array.from(el.getElementsByClassName("react-flow__handle"), (h) => {
    const side = h.className.match(HANDLE_SIDE)?.[1];
    if (side == null || !location.isOuter(side))
      throw new Error(`[diagram] - cannot find the side of a handle of node ${key}`);
    const offset = xy.sub(box.center(box.construct(h)), box.topLeft(drawn));
    const param = h.getAttribute("data-handleid") ?? undefined;
    return new HandleLayout(xy.scale(offset, 1 / zoom), side, param);
  });
  const dims = dimensions.scale(box.dims(drawn), 1 / zoom);
  return new NodeLayout(key, box.construct(position, dims), handles);
};

export const calculateCursorPosition = (
  region: box.Box,
  cursor: xy.Crude,
  viewport: diagram.Viewport,
): xy.XY => {
  const zoomXY = xy.construct(viewport.zoom);
  const s = scale.XY.translate(xy.scale(box.topLeft(region), -1))
    .translate(xy.scale(viewport.position, -1))
    .magnify(xy.reciprocal(zoomXY));
  return s.pos(xy.construct(cursor));
};

export interface PartitionedNodeChanges {
  /** @brief changes that should be forwarded to the diagram's onNodesChange handler. */
  passthrough: RFNodeChange[];
  /**
   * @brief finalized measured dimensions keyed by node id. Excludes in-progress
   * resizes and zero-area measurements, which react-flow emits before a node has
   * actually been laid out.
   */
  sizes: [string, dimensions.Dimensions][];
  /** @brief ids of removed nodes, whose stale measurements should be discarded. */
  removed: string[];
}

/**
 * @brief splits raw react-flow node changes into measured dimensions, removals, and
 * the changes that should be passed through to the diagram. Dimension changes that are
 * still resizing or report a zero width or height are dropped, since react-flow emits
 * those before a node has settled into its final layout.
 */
export const partitionNodeChanges = (
  changes: Iterable<RFNodeChange>,
): PartitionedNodeChanges => {
  const passthrough: RFNodeChange[] = [];
  const sizes: [string, dimensions.Dimensions][] = [];
  const removed: string[] = [];
  for (const change of changes) {
    if (change.type === "dimensions") {
      const d = change.dimensions;
      if (d == null || d.width === 0 || d.height === 0 || change.resizing) continue;
      sizes.push([change.id, { width: d.width, height: d.height }]);
      continue;
    }
    if (change.type === "remove") removed.push(change.id);
    passthrough.push(change);
  }
  return { passthrough, sizes, removed };
};

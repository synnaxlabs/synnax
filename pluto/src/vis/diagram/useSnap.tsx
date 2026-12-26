// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Cursor } from "@synnaxlabs/lyra/cursor";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { direction, location, map, xy } from "@synnaxlabs/x";
import {
  type Node as RFNode,
  type NodeChange as RFNodeChange,
  useReactFlow,
  useReactFlowStoreApi,
  ViewportPortal,
} from "@xyflow/react";
import { type KeyboardEvent, type ReactElement, useRef, useState } from "react";

import { CSS } from "@/css";
import type { diagram } from "@/vis/diagram/aether";
import { snap } from "@/vis/diagram/snap";
import { LIVE_ZOOM_CLASS } from "@/vis/diagram/useWriteZoom";
import { resolveEndpoint, snapHandlesOf } from "@/vis/diagram/util";

const NO_GUIDES: snap.Guide[] = [];
// The keys that React Flow moves the selection on.
const ARROW_KEYS = new Set(["ArrowUp", "ArrowDown", "ArrowLeft", "ArrowRight"]);

type Move = Extract<RFNodeChange, { type: "position" }> & { position: xy.XY };

const isMove = (c: RFNodeChange): c is Move =>
  c.type === "position" && c.position != null;

const shift = (changes: RFNodeChange[], delta: xy.XY): RFNodeChange[] =>
  changes.map((c) =>
    isMove(c) ? { ...c, position: xy.translate(c.position, delta) } : c,
  );

interface Grab {
  node: string;
  /** The grab point, relative to the top left corner of the node. */
  point: xy.XY;
}

export interface UseSnapProps {
  /** How drags snap. Undefined leaves every change as it is. */
  state?: snap.State;
  nodes: diagram.Node[];
  edges: diagram.Edge[];
  isJunction?: (key: string) => boolean;
}

export interface UseSnapReturn {
  /** Snaps the position changes of a drag or of an arrow key press. */
  apply: (changes: Iterable<RFNodeChange>) => RFNodeChange[];
  /** Records the node and the point that a drag grabs. */
  onDragStart: (e: MouseEvent | TouchEvent, node: RFNode) => void;
  /**
   * Marks the key press that React Flow moves the selection on. Call it in the capture
   * phase of a key down around React Flow, and {@link onKeyDown} in its bubble phase.
   * Only the moves between the two step to the grid.
   */
  onKeyDownCapture: (e: KeyboardEvent) => void;
  onKeyDown: () => void;
  /** The guides to show for the drag in progress. */
  guides: snap.Guide[];
}

/**
 * Snaps the nodes that a drag or an arrow key moves. Holding Control (Command on macOS)
 * inverts snapping for a drag. With snapping on, an arrow key moves to the next grid
 * line and Shift with an arrow key moves 1 px. With snapping off, an arrow key moves
 * 1 px and Shift with an arrow key moves one grid step. Use it inside React Flow.
 */
export const useSnap = ({
  state,
  nodes,
  edges,
  isJunction,
}: UseSnapProps): UseSnapReturn => {
  const modifiers = Cursor.useModifiersRef();
  const { nodesStore } = useReactFlowStoreApi();
  const { screenToFlowPosition } = useReactFlow();
  const [guides, setGuides] = useState(NO_GUIDES);
  const draggingRef = useRef(false);
  // The arrow key press that React Flow moves the selection on, and whether Shift made
  // it fine.
  const arrowRef = useRef<{ fine: boolean } | null>(null);
  const grabRef = useRef<Grab | null>(null);
  const nodesRef = useSyncedRef(nodes);
  const edgesRef = useSyncedRef(edges);

  const handlesOf = (key: string): snap.Handle[] => {
    const node = nodesStore.getState().nodeLookup.get(key);
    return node == null ? [] : snapHandlesOf(node.internals);
  };

  const anchorOf = (key: string, grab: xy.XY): snap.Anchor => {
    const connected = new Set<string>();
    for (const { source, target } of edgesRef.current)
      for (const end of [source, target])
        if (end.node === key) connected.add(end.param);
    return { connected, grab };
  };

  const partnersOf = (moving: Map<string, xy.XY>): snap.Partner[] => {
    const { nodeLookup } = nodesStore.getState();
    const handles = new Map<string, snap.Handle[]>();
    const partners: snap.Partner[] = [];
    const endpoint = ({ node, param }: diagram.Handle): diagram.EdgeEndpoint | null => {
      const other = nodeLookup.get(node);
      return other == null ? null : resolveEndpoint(other.internals, param);
    };
    let links: Map<string, [diagram.Handle, diagram.Handle][]> | undefined;
    const partner = (
      to: diagram.Handle,
      side: location.Outer,
    ): diagram.EdgeEndpoint | null => {
      const first = endpoint(to);
      if (
        first == null ||
        !isJunction?.(to.node) ||
        first.orientation !== location.swap(side)
      )
        return first;
      if (links == null) {
        links = new Map();
        for (const { source, target } of edgesRef.current)
          for (const [a, b] of [
            [source, target],
            [target, source],
          ])
            if (isJunction(a.node))
              map.getOrInsert(links, a.node, () => []).push([a, b]);
      }
      const along = location.direction(side);
      const across = direction.swap(along);
      const sign = side === "right" || side === "bottom" ? 1 : -1;
      const visited = new Set<string>();
      let current = to;
      while (!visited.has(current.node)) {
        visited.add(current.node);
        const link = links
          .get(current.node)
          ?.find(([a]) => endpoint(a)?.orientation === side);
        if (link == null || moving.has(link[1].node)) return first;
        const next = endpoint(link[1]);
        const start = endpoint(link[0]);
        if (
          next == null ||
          start == null ||
          next.orientation !== first.orientation ||
          (next.position[along] - start.position[along]) * sign <= 0 ||
          Math.abs(next.position[across] - first.position[across]) > snap.GRID
        )
          return first;
        current = link[1];
        if (!isJunction(current.node)) return next;
      }
      return first;
    };
    const add = (from: diagram.Handle, to: diagram.Handle): void => {
      if (!moving.has(from.node) || moving.has(to.node)) return;
      const handle = map
        .getOrInsert(handles, from.node, () => handlesOf(from.node))
        .find(({ id }) => id === from.param);
      if (handle == null) return;
      const end = partner(to, handle.side);
      if (end == null) return;
      partners.push({
        handle,
        node: from.node,
        position: end.position,
        side: end.orientation,
      });
    };
    for (const { source, target } of edgesRef.current) {
      add(source, target);
      add(target, source);
    }
    return partners;
  };

  const snapDrag = ({ disabled, mode }: snap.State, moves: Move[]): snap.DragResult => {
    const { ctrlKey, metaKey } = modifiers.current;
    if (disabled !== (ctrlKey || metaKey)) return { delta: xy.ZERO, guides: NO_GUIDES };
    const grab = grabRef.current;
    const grabbed = moves.find(({ id }) => id === grab?.node) ?? moves[0];
    const point = grab?.node === grabbed.id ? grab.point : xy.ZERO;
    const positions = new Map(moves.map(({ id, position }) => [id, position]));
    return snap.drag({
      mode,
      position: grabbed.position,
      handles: handlesOf(grabbed.id),
      anchor: anchorOf(grabbed.id, point),
      positions,
      partners: mode === "partner" ? partnersOf(positions) : [],
    });
  };

  // React Flow moves the selection a fixed step per arrow key press. Only the sign of
  // that step counts: each node moves from its stored position.
  const nudge = (
    { disabled, mode }: snap.State,
    changes: RFNodeChange[],
    moves: Move[],
  ): RFNodeChange[] => {
    const stored = new Map(
      nodesRef.current.map(({ key, position }) => [key, position]),
    );
    const [first] = moves;
    const from = stored.get(first.id);
    if (from == null) return changes;
    const raw = xy.sub(first.position, from);
    const dir = { x: Math.sign(raw.x), y: Math.sign(raw.y) };
    const fine = arrowRef.current?.fine === true;
    const delta =
      !disabled && !fine
        ? snap.nudge({
            mode,
            position: from,
            handles: handlesOf(first.id),
            anchor: anchorOf(first.id, xy.ZERO),
            direction: dir,
          })
        : xy.scale(dir, fine === disabled ? snap.GRID : 1);
    return changes.map((c) =>
      isMove(c)
        ? { ...c, position: xy.translate(stored.get(c.id) ?? c.position, delta) }
        : c,
    );
  };

  const apply = (changeset: Iterable<RFNodeChange>): RFNodeChange[] => {
    const changes = [...changeset];
    if (state == null) return changes;
    const moves = changes.filter(isMove);
    if (moves.length === 0) return changes;
    const dragging = moves.some((c) => c.dragging === true);
    // A drag ends with one more change that is not dragging, as an arrow key moves.
    const ended = !dragging && draggingRef.current;
    draggingRef.current = dragging;
    if (dragging || ended) {
      const { delta, guides: next } = snapDrag(state, moves);
      setGuides(ended || next.length === 0 ? NO_GUIDES : next);
      return shift(changes, delta);
    }
    // A resize from the top or left and a moved line end also move a node.
    return arrowRef.current != null ? nudge(state, changes, moves) : changes;
  };

  const onKeyDownCapture = (e: KeyboardEvent): void => {
    arrowRef.current = ARROW_KEYS.has(e.key) ? { fine: e.shiftKey } : null;
  };

  const onKeyDown = (): void => {
    arrowRef.current = null;
  };

  const onDragStart = (e: MouseEvent | TouchEvent, node: RFNode): void => {
    const client = "touches" in e ? e.touches[0] : e;
    if (client == null) {
      grabRef.current = null;
      return;
    }
    const pointer = screenToFlowPosition(xy.construct(client), { snapToGrid: false });
    grabRef.current = { node: node.id, point: xy.sub(pointer, node.position) };
  };

  return { apply, onDragStart, onKeyDownCapture, onKeyDown, guides };
};

export interface GuidesProps {
  guides: snap.Guide[];
}

/** Draws the snap guides of a drag. Render it inside React Flow. */
export const Guides = ({ guides }: GuidesProps): ReactElement | null => {
  if (guides.length === 0) return null;
  return (
    <ViewportPortal>
      {guides.map(({ direction, from, to }) => (
        <div
          key={direction}
          className={CSS.cls(
            CSS.BE("diagram", "snap-guide"),
            LIVE_ZOOM_CLASS,
            CSS.BEM("diagram", "snap-guide", direction),
          )}
          style={{
            left: Math.min(from.x, to.x),
            top: Math.min(from.y, to.y),
            width: direction === "x" ? Math.abs(to.x - from.x) : 0,
            height: direction === "y" ? Math.abs(to.y - from.y) : 0,
          }}
        />
      ))}
    </ViewportPortal>
  );
};

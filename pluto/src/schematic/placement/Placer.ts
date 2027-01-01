// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type actions, schematic } from "@synnaxlabs/client";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { box, xy } from "@synnaxlabs/x";
import { type InternalNode, useReactFlowStoreApi } from "@xyflow/react";
import { useEffect, useRef } from "react";

import { Assembly } from "@/schematic/assembly";
import { Group } from "@/schematic/group";
import { Order } from "@/schematic/order";
import { type Land, useRegistry } from "@/schematic/placement/placement";
import { preprocess, useDispatch, useRead } from "@/schematic/queries";
import { Scope } from "@/schematic/scope";
import { Diagram } from "@/vis/diagram";

/** GAP is the space between a node and one placed beside it. */
const GAP = Diagram.snap.MAJOR_GRID;

export interface PlacerProps {
  /** Called with the key of each node the placer lands, on the next frame. */
  onLand: (key: string) => void;
  /** boxOf returns the box a node draws in, or null before it has one. */
  boxOf: Group.BoxOf;
}

/** A node added with no position, waiting for its size. */
interface Landing {
  key: string;
  tx: actions.Transaction<schematic.Action>;
  members: schematic.Node[];
  findParent: boolean;
}

/** The last node landed, where it landed, and the row of nodes that it ends. */
interface Landed {
  key: string;
  position: xy.XY;
  /** The left edge of the first node of the row, and the bottom of the row. */
  row: { left: number; bottom: number };
}

/**
 * Placer lands each node that the views of the schematic add with no position. A node
 * lands to the right of the node landed before it while that node stays where it
 * landed. When the node does not fit in the view there, it starts a new row below,
 * under the first node of the row. Else it lands at the center of the view. It snaps as
 * a drag does. The add and the move are one undo step. Render it inside the diagram.
 */
export const Placer = ({ onLand, boxOf }: PlacerProps): null => {
  const key = Scope.use();
  const registry = useRegistry();
  const { nodesStore, viewportStore } = useReactFlowStoreApi();
  const { beginTransaction } = useDispatch();
  const read = useRead();
  const { snap } = Diagram.useContext();
  const snapRef = useSyncedRef(snap);
  const onLandRef = useSyncedRef(onLand);
  const boxOfRef = useSyncedRef(boxOf);
  const landedRef = useRef<Landed | null>(null);

  useEffect(() => {
    if (registry == null) return;
    const landings: Landing[] = [];
    const frames = new Set<number>();

    const view = (): box.Box => {
      const { transform, width, height } = viewportStore.getState();
      const [x, y, zoom] = transform;
      return box.construct(
        { x: -x / zoom, y: -y / zoom },
        { width: width / zoom, height: height / zoom },
      );
    };

    const snapped = (node: InternalNode, at: xy.XY): xy.XY => {
      const state = snapRef.current;
      if (state == null || state.disabled) return at;
      const { width = 0, height = 0 } = node.measured;
      const { delta } = Diagram.snap.drag({
        mode: state.mode,
        position: at,
        handles: Diagram.snapHandlesOf(node.internals),
        anchor: { connected: new Set(), grab: { x: width / 2, y: height / 2 } },
        positions: new Map([[node.id, at]]),
        partners: [],
      });
      return xy.translate(at, delta);
    };

    const landingOf = (node: InternalNode): Omit<Landed, "key"> => {
      const { width = 0, height = 0 } = node.measured;
      const v = view();
      const fits = (at: xy.XY): boolean =>
        box.contains(v, box.construct(at, { width, height }));
      const landing = (position: xy.XY, row?: Landed["row"]) => ({
        position,
        row: {
          left: row?.left ?? position.x,
          bottom: Math.max(row?.bottom ?? -Infinity, position.y + height),
        },
      });
      const last = landedRef.current;
      const prev =
        last == null ? undefined : nodesStore.getState().nodeLookup.get(last.key);
      if (last != null && prev != null && xy.equals(prev.position, last.position)) {
        const b = Diagram.internalNodeBox(prev);
        const beside = snapped(node, {
          x: box.right(b) + GAP,
          y: box.center(b).y - height / 2,
        });
        if (fits(beside)) return landing(beside, last.row);
        const below = snapped(node, { x: last.row.left, y: last.row.bottom + GAP });
        if (fits(below)) return landing(below);
      }
      return landing(
        snapped(node, xy.sub(box.center(v), { x: width / 2, y: height / 2 })),
      );
    };

    // Landings go in the order they were added, so each sees the one before it.
    const check = (): void => {
      const { nodeLookup } = nodesStore.getState();
      while (landings.length > 0) {
        const node = nodeLookup.get(landings[0].key);
        if (node?.measured.width == null) return;
        const { key: nodeKey, tx, members, findParent } = landings[0];
        if (members.some((m) => nodeLookup.get(m.key)?.measured.width == null)) return;
        landings.shift();
        const { position, row } = landingOf(node);
        const moves: schematic.Action[] = [
          schematic.setNodePosition({ key: nodeKey, position }),
        ];
        const current = read();
        if (findParent && current != null) {
          const { width = 0, height = 0 } = node.measured;
          const center = box.center(box.construct(position, { width, height }));
          moves.push(
            ...Group.settleActions({
              nodes: current.nodes,
              moved: [nodeKey],
              centerOf: () => center,
              boxOf: boxOfRef.current,
            }),
          );
        }
        const delta = xy.sub(position, node.position);
        for (const m of members)
          moves.push(
            schematic.setNodePosition({
              key: m.key,
              position: xy.translate(m.position, delta),
            }),
          );
        // A node that lands in a group with a layout takes its place there at once.
        tx.add(current == null ? moves : preprocess(current, moves));
        void tx.commit();
        landedRef.current = { key: nodeKey, position, row };
        // React Flow measures a node in a ResizeObserver callback. A selection there
        // changes the layout in the same frame, which WebKit reports as a loop.
        const frame = requestAnimationFrame(() => {
          frames.delete(frame);
          onLandRef.current(nodeKey);
        });
        frames.add(frame);
      }
    };

    const land: Land = (node) => {
      const current = read();
      if (current == null) return;
      const position = box.center(view());
      const actions = Order.stackNew(
        current,
        Assembly.placement({ ...node, position }),
      );
      const members = actions.flatMap((a) =>
        a.type === "set_node" && a.setNode.node.parent === node.key
          ? [a.setNode.node]
          : [],
      );
      const tx = beginTransaction({ key });
      tx.add(actions);
      landings.push({ key: node.key, tx, members, findParent: node.parent == null });
    };

    const unsubscribe = nodesStore.subscribe(check);
    const remove = registry.set(key, land);
    return () => {
      remove();
      unsubscribe();
      for (const { tx } of landings) tx.abort();
      for (const frame of frames) cancelAnimationFrame(frame);
    };
  }, [
    registry,
    key,
    read,
    nodesStore,
    viewportStore,
    beginTransaction,
    snapRef,
    onLandRef,
    boxOfRef,
  ]);
  return null;
};

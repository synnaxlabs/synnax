// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { xy } from "@synnaxlabs/x";
import { useOptionsStore, useReactFlow, useReactFlowStoreApi } from "@xyflow/react";
import { type Ref, useEffect, useImperativeHandle } from "react";

import { Edge } from "@/schematic/edge";
import { Diagram } from "@/vis/diagram";

/** CLICK_SLOP is how far, in screen pixels, a press may move and still be a click. */
const CLICK_SLOP = 3;

/**
 * LINE_REACH is how near, in screen pixels, a click must be to take a line: half the
 * press zone that `Segmented.css` gives a line, so the box takes the same clicks.
 */
const LINE_REACH = 9;

/** BOX_SELECTOR matches the box around a selection, which covers its items. */
export const BOX_SELECTOR = ".react-flow__nodesselection";
const ITEM_SELECTOR = ".react-flow__node, .react-flow__edge";

/** Hits finds what sits under a point on the screen. */
export interface Hits {
  /** pinnedAt returns the topmost node that a lock holds under the point, or null. */
  pinnedAt: (client: xy.XY) => string | null;
  /**
   * itemAt returns the node, or else the nearest line, under a point in the box around
   * a selection, or null. The box covers them, so it finds them by position. It skips
   * the items a lock holds: pinnedAt finds those.
   */
  itemAt: (client: xy.XY) => string | null;
}

export interface SelectionClicksProps {
  ref?: Ref<Hits>;
  editable: boolean;
  /** pinned holds the keys of the nodes and lines that a lock holds in place. */
  pinned: ReadonlySet<string>;
  /**
   * Handles a click with no drag on an item, or on empty canvas when the item is null.
   * inBox is whether the click landed in the box around a selection.
   * @returns whether it handled the click. A handled click reaches nothing else.
   */
  onClick: (item: string | null, shift: boolean, inBox: boolean) => boolean;
}

interface Press {
  at: xy.XY;
  inBox: boolean;
}

const clientOf = (e: MouseEvent): xy.XY => ({ x: e.clientX, y: e.clientY });

/**
 * SelectionClicks gives the schematic the clicks that React Flow keeps: a click in the
 * box around a selection, which covers the items in it, and a click on an item of a
 * selection. Its ref finds the node a lock holds under a point, which takes no
 * pointer. Render it inside the diagram.
 */
export const SelectionClicks = ({
  ref,
  editable,
  pinned,
  onClick,
}: SelectionClicksProps): null => {
  const store = useReactFlowStoreApi();
  const flow = useReactFlow();
  const lines = Edge.Lines.useStore("Schematic.SelectionClicks");
  const domNode = useOptionsStore((s) => s.domNode);
  const onClickRef = useSyncedRef(onClick);
  const pinnedRef = useSyncedRef(pinned);

  const nodeAt = (client: xy.XY, keep: (key: string) => boolean): string | null =>
    Diagram.nodeAt(
      store.nodesStore.getState().nodeLookup.values(),
      flow.screenToFlowPosition(client),
      keep,
    );

  // The item under a click in the box: a node, or else the line nearest it.
  const itemAt = (client: xy.XY): string | null => {
    const free = (key: string): boolean => !pinnedRef.current.has(key);
    const node = nodeAt(client, free);
    if (node != null) return node;
    const at = flow.screenToFlowPosition(client);
    const zoom = flow.getZoom();
    let item: string | null = null;
    let near = Infinity;
    for (const line of lines.get()) {
      if (!free(line.key)) continue;
      const hit = Edge.Path.nearest(line.points, at);
      if (hit == null) continue;
      const d = xy.distance(Edge.Path.pointAt(line.points, hit.at), at);
      const reach = Math.max(line.width / 2 + 2, LINE_REACH / zoom);
      if (d <= reach && d < near) {
        near = d;
        item = line.key;
      }
    }
    return item;
  };
  const itemAtRef = useSyncedRef(itemAt);

  useImperativeHandle(ref, () => ({
    pinnedAt: (client) => nodeAt(client, (key) => pinnedRef.current.has(key)),
    itemAt: (client) => itemAtRef.current(client),
  }));

  useEffect(() => {
    if (!editable || domNode == null) return;
    let press: Press | null = null;
    const handlePointerDown = (e: PointerEvent): void => {
      press =
        e.button === 0 && e.target instanceof Element
          ? { at: clientOf(e), inBox: e.target.closest(BOX_SELECTOR) != null }
          : null;
    };
    const handleClick = (e: MouseEvent): void => {
      const start = press;
      press = null;
      if (start == null || !(e.target instanceof Element)) return;
      const client = clientOf(e);
      if (xy.distance(start.at, client) > CLICK_SLOP) return;
      const item = start.inBox
        ? itemAtRef.current(client)
        : (e.target.closest(ITEM_SELECTOR)?.getAttribute("data-id") ?? null);
      const shift = Diagram.MULTI_SELECT_KEYS.some((k) => e.getModifierState(k));
      if (!onClickRef.current(item, shift, start.inBox)) return;
      e.stopPropagation();
      store.optionsStore.setState({ nodesSelectionActive: false });
    };
    domNode.addEventListener("pointerdown", handlePointerDown, true);
    domNode.addEventListener("click", handleClick, true);
    return () => {
      domNode.removeEventListener("pointerdown", handlePointerDown, true);
      domNode.removeEventListener("click", handleClick, true);
    };
  }, [editable, domNode, store, itemAtRef, onClickRef]);
  return null;
};

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type actions, schematic } from "@synnaxlabs/client";
import { xy } from "@synnaxlabs/x";
import { useRef } from "react";

import { Copy } from "@/schematic/copy";
import { Group } from "@/schematic/group";
import { useDispatch, useRead, useSingleDispatch } from "@/schematic/queries";
import { Scope } from "@/schematic/scope";
import type { Select } from "@/schematic/select";
import type { Diagram } from "@/vis/diagram";

/** Dragged is what a drag tells of each node that it moves. */
interface Dragged {
  id: string;
  measured?: { width?: number; height?: number };
}

/** Drag is held open until it ends, however long it pauses, so that its moves undo in
 * one step. */
interface Drag {
  tx: actions.Transaction<schematic.Action>;
  /** from is where the nodes of an ⌥-drag started, or null when it leaves no copy. */
  from: ReadonlyMap<string, xy.XY> | null;
}

export interface UseDragParams extends Omit<Copy.UseDuplicateParams, "selected"> {
  selection: Select.Selection;
}

export interface UseDragReturn
  extends
    Pick<Copy.UseDuplicateReturn, "duplicate">,
    Pick<
      Diagram.DiagramProps,
      | "onMove"
      | "onNodeDragStart"
      | "onNodeDragStop"
      | "onSelectionDragStart"
      | "onSelectionDragStop"
    > {}

/** useDrag moves what a person drags on the canvas, each drag as one undo step. */
export const useDrag = ({ selection, ...params }: UseDragParams): UseDragReturn => {
  const key = Scope.use();
  const read = useRead();
  const dispatch = useSingleDispatch();
  const { beginTransaction } = useDispatch();
  const { duplicate, copyForDrag } = Copy.useDuplicate({
    ...params,
    selected: selection.ref,
  });
  const dragRef = useRef<Drag | null>(null);

  const start = (dragged: readonly Dragged[], copy: boolean): void => {
    const s = read();
    if (s == null) return;
    const tx = beginTransaction({ key });
    const keys = dragged.map((n) => n.id);
    const copied = copy ? copyForDrag(s, keys) : null;
    if (copied != null) tx.add(copied.actions);
    dragRef.current = { tx, from: copied?.from ?? null };
  };

  // An ⌥-drag that moved nothing leaves no copy.
  const stop = (): void => {
    const drag = dragRef.current;
    if (drag == null) return;
    dragRef.current = null;
    const { tx, from } = drag;
    const still =
      from != null &&
      read()?.nodes.some((n) => {
        const at = from.get(n.key);
        return at != null && !xy.equals(at, n.position);
      }) !== true;
    if (still) tx.abort();
    else void tx.commit({ gathers: true });
  };

  // A drag on a member moves what it belongs to, and a group box refits to its members.
  // The retarget reads the selection and the focused group, which the dispatch
  // preprocess cannot see.
  const onMove = (moves: Diagram.Move[]): void => {
    const nodes = read()?.nodes ?? [];
    dispatch(
      Group.retargetMoves({
        moves,
        nodes,
        parentOf: Group.buildParentOf(nodes),
        selected: new Set(selection.ref.current),
        focus: selection.focus,
      }).map((move) => schematic.setNodePosition(move)),
    );
  };

  // A drag puts each part it moves in the container where the part lands, or takes it
  // out of the container it left, in the undo step of the drag.
  const settle = (dragged: readonly Dragged[]): void => {
    const nodes = read()?.nodes ?? [];
    const sizes = new Map(dragged.map((n) => [n.id, n.measured]));
    const positions = new Map(nodes.map((n) => [n.key, n.position]));
    const actions = Group.settleActions({
      nodes,
      moved: dragged.map((n) => n.id),
      centerOf: (key) => {
        const { width, height } = sizes.get(key) ?? {};
        const at = positions.get(key);
        if (width == null || height == null || at == null) return null;
        return { x: at.x + width / 2, y: at.y + height / 2 };
      },
    });
    if (actions.length > 0) dispatch(actions);
    stop();
  };

  return {
    duplicate,
    onMove,
    onNodeDragStart: (e, _, dragged) => start(dragged, e.altKey),
    onNodeDragStop: (_, __, dragged) => settle(dragged),
    // A drag of the selection box is one undo step too, and ⌥ does not copy it.
    onSelectionDragStart: (_, dragged) => start(dragged, false),
    onSelectionDragStop: (_, dragged) => settle(dragged),
  };
};

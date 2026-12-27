// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";

import { Copy } from "@/schematic/copy";
import { Group } from "@/schematic/group";
import { useRead, useSingleDispatch } from "@/schematic/queries";
import type { Select } from "@/schematic/select";
import type { Diagram } from "@/vis/diagram";

/** Dragged is what a drag tells of each node that it moves. */
interface Dragged {
  id: string;
  measured?: { width?: number; height?: number };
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
  const read = useRead();
  const dispatch = useSingleDispatch();
  const { duplicate, onDragStart, onDragStop } = Copy.useDuplicate({
    ...params,
    selected: selection.ref,
  });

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
    onDragStop();
  };

  return {
    duplicate,
    onMove,
    onNodeDragStart: (e, _, dragged) => onDragStart(dragged, { copy: e.altKey }),
    onNodeDragStop: (_, __, dragged) => settle(dragged),
    // A drag of the selection box is one undo step too, and ⌥ does not copy it.
    onSelectionDragStart: (_, dragged) => onDragStart(dragged, { copy: false }),
    onSelectionDragStop: (_, dragged) => settle(dragged),
  };
};

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type actions, schematic } from "@synnaxlabs/client";
import { array, type dimensions, xy } from "@synnaxlabs/x";
import { useRef, useState } from "react";

import { Copy } from "@/schematic/copy";
import { Group } from "@/schematic/group";
import {
  useDispatch,
  useHeldDispatch,
  useRead,
  useSingleDispatch,
} from "@/schematic/queries";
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
  /** parentOf and focus are from the start of the drag. A node that leaves a group on
   * the way still moves as it did. */
  parentOf: Map<string, string>;
  focus: string | null;
  /** units are what the drag moves: whole groups, and the nodes that move alone. */
  units: string[];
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
    > {
  /** held holds what the drag moves, and is empty with no drag. */
  held: string[];
}

const NONE: string[] = [];

const centerAt = (
  at: xy.XY | undefined,
  size: dimensions.Dimensions | null | undefined,
): xy.XY | null =>
  at == null || size == null
    ? null
    : xy.translate(at, { x: size.width / 2, y: size.height / 2 });

/** useDrag moves what a person drags on the canvas, each drag as one undo step. */
export const useDrag = ({ selection, ...params }: UseDragParams): UseDragReturn => {
  const key = Scope.use();
  const read = useRead();
  const dispatch = useSingleDispatch();
  const dispatchHeld = useHeldDispatch();
  const { beginTransaction } = useDispatch();
  const { sizeOf, boxOf } = params;
  const [held, setHeld] = useState(NONE);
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
    dragRef.current = {
      tx,
      from: copied?.from ?? null,
      parentOf: Group.buildParentOf(s.nodes),
      focus: selection.focus,
      units: NONE,
    };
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
    const drag = dragRef.current;
    const targets = Group.retargetMoves({
      moves,
      nodes,
      parentOf: drag?.parentOf ?? Group.buildParentOf(nodes),
      selected: new Set(selection.ref.current),
      focus: drag == null ? selection.focus : drag.focus,
    });
    const actions = targets.map((move) => schematic.setNodePosition(move));
    if (drag == null) return dispatch(actions);
    const units = targets.map((move) => move.key);
    if (!array.equalUnordered(drag.units, units)) {
      drag.units = units;
      setHeld(units);
    }
    const at = new Map(targets.map((move) => [move.key, move.position]));
    const joins = Group.settleActions({
      nodes,
      moved: units,
      centerOf: (key) => centerAt(at.get(key), sizeOf(key)),
      boxOf,
      held: true,
    });
    dispatchHeld([...actions, ...joins]);
  };

  // A drag puts each part it moves in the container where the part lands, or takes it
  // out of the container it left, in the undo step of the drag. A part that lands in a
  // group with a layout takes its place there.
  const settle = (dragged: readonly Dragged[]): void => {
    const nodes = read()?.nodes ?? [];
    const sizes = new Map(
      dragged.flatMap(({ id, measured: { width, height } = {} }) =>
        width == null || height == null ? [] : [[id, { width, height }]],
      ),
    );
    const positions = new Map(nodes.map((n) => [n.key, n.position]));
    const actions = Group.settleActions({
      nodes,
      moved: dragged.map((n) => n.id),
      centerOf: (key) => centerAt(positions.get(key), sizes.get(key)),
      boxOf,
    });
    for (const key of dragRef.current?.units ?? NONE) {
      const position = positions.get(key);
      if (position != null) actions.push(schematic.setNodePosition({ key, position }));
    }
    if (actions.length > 0) dispatch(actions);
    setHeld(NONE);
    stop();
  };

  return {
    duplicate,
    held,
    onMove,
    onNodeDragStart: (e, _, dragged) => start(dragged, e.altKey),
    onNodeDragStop: (_, __, dragged) => settle(dragged),
    // A drag of the selection box is one undo step too, and ⌥ does not copy it.
    onSelectionDragStart: (_, dragged) => start(dragged, false),
    onSelectionDragStop: (_, dragged) => settle(dragged),
  };
};

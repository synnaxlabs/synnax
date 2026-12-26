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

import { containerOf, place, type SelectionParams, take } from "@/schematic/copy/items";
import { Node } from "@/schematic/node";
import { useDispatch, useRead, useSingleDispatch } from "@/schematic/queries";
import { Scope } from "@/schematic/scope";

/** The last copy, which the next duplicate of the copy repeats. */
interface Repeat {
  /** copies are the keys of the nodes that the next duplicate repeats on. */
  copies: string[];
  /** source is where the original of the first copy was when it was copied. */
  source: xy.XY;
  offset: xy.XY;
}

/** A drag, held open until it ends so that its moves undo in one step. */
interface Drag {
  tx: actions.Transaction<schematic.Action>;
  /** copied maps each node that an Option-drag copied to where it started, or is null
   * when the drag copies nothing. */
  copied: Map<string, xy.XY> | null;
}

export interface UseDuplicateParams extends SelectionParams {
  /** @returns the shift that puts a copy of the nodes to their right, or null when the
   * diagram is not drawn. */
  besideOf: (keys: string[]) => xy.XY | null;
}

export interface UseDuplicateReturn {
  /**
   * Copies the selected nodes to their right. When the selection is the last copy, the
   * copy repeats the move the person gave it.
   */
  duplicate: () => void;
  /** Starts the undo step of a drag, and leaves a copy of the dragged nodes at the
   * start when copy is true. */
  onDragStart: (dragged: Array<{ id: string }>, opts: { copy: boolean }) => void;
  /** Ends the undo step of the drag, however long it paused. It drops the copy of an
   * Option-drag that moved nothing. */
  onDragStop: () => void;
}

/**
 * useDuplicate duplicates the selection, by a key or a menu, and by an Option-drag. As
 * the hook that holds a drag, it makes each drag one undo step.
 */
export const useDuplicate = ({
  selected,
  onSelect,
  sizeOf,
  besideOf,
}: UseDuplicateParams): UseDuplicateReturn => {
  const key = Scope.use();
  const read = useRead();
  const dispatch = useSingleDispatch();
  const { beginTransaction } = useDispatch();
  const repeatRef = useRef<Repeat | null>(null);
  const dragRef = useRef<Drag | null>(null);

  const duplicate = (): void => {
    const s = read();
    if (s == null) return;
    const items = take(s, selected.current ?? [], "between");
    const { nodes } = items;
    if (nodes.length === 0) return;
    const last = repeatRef.current;
    let offset: xy.XY | null = null;
    if (
      last != null &&
      last.copies.length === nodes.length &&
      nodes.every((n) => last.copies.includes(n.key))
    ) {
      const first = nodes.find((n) => n.key === last.copies[0]);
      offset = first == null ? last.offset : xy.sub(first.position, last.source);
      if (xy.equals(offset, xy.ZERO)) offset = last.offset;
    }
    if (offset == null || xy.equals(offset, xy.ZERO))
      offset = besideOf(nodes.map((n) => n.key));
    if (offset == null) return;
    const parentOf = containerOf(s.nodes, sizeOf);
    const { actions, remap, keys } = place({ items, offset, parentOf });
    dispatch(actions);
    onSelect(keys);
    repeatRef.current = {
      copies: [...remap.values()],
      source: nodes[0].position,
      offset,
    };
  };

  const onDragStart = (dragged: Array<{ id: string }>, { copy }: { copy: boolean }) => {
    const s = read();
    if (s == null) return;
    const tx = beginTransaction({ key });
    dragRef.current = { tx, copied: null };
    const items = take(
      s,
      dragged.map((n) => n.id),
      "between",
    );
    const { nodes } = items;
    if (!copy || nodes.length === 0) return;
    // A copy stays where its original was, so no drag takes it out of its container.
    const containers = new Set(
      s.nodes.filter((n) => Node.GroupBox.isContainer(n.config)).map((n) => n.key),
    );
    const { actions, remap } = place({
      items,
      offset: xy.ZERO,
      parentOf: (_, { parent }) =>
        parent != null && containers.has(parent) ? parent : undefined,
    });
    // A line with one end in the drag moves to the copy.
    const moved = s.edges.flatMap((edge) => {
      const { source, target } = edge;
      const from = remap.get(source.node);
      const to = remap.get(target.node);
      if ((from == null) === (to == null)) return [];
      const next = {
        ...edge,
        source: { ...source, node: from ?? source.node },
        target: { ...target, node: to ?? target.node },
      };
      return [
        schematic.removeEdge({ key: edge.key }),
        schematic.addEdge({ edge: next }),
      ];
    });
    tx.add([...actions, ...moved]);
    dragRef.current = {
      tx,
      copied: new Map(nodes.map((n) => [n.key, n.position])),
    };
    repeatRef.current = {
      copies: nodes.map((n) => n.key),
      source: nodes[0].position,
      offset: xy.ZERO,
    };
  };

  const onDragStop = (): void => {
    const drag = dragRef.current;
    if (drag == null) return;
    dragRef.current = null;
    const { tx, copied } = drag;
    const still =
      copied != null &&
      read()?.nodes.some((n) => {
        const from = copied.get(n.key);
        return from != null && !xy.equals(from, n.position);
      }) !== true;
    if (still) tx.abort();
    else void tx.commit({ gathers: true });
  };

  return { duplicate, onDragStart, onDragStop };
};

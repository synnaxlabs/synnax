// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type actions, query, schematic } from "@synnaxlabs/client";
import { uuid, xy } from "@synnaxlabs/x";
import { type RefObject, useRef } from "react";

import { Node } from "@/schematic/node";
import { useDispatch } from "@/schematic/queries";
import { Scope } from "@/schematic/scope";
import { Synnax } from "@/synnax";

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

export interface UseDuplicateParams {
  selected: RefObject<string[] | undefined>;
  /** Copies the selected nodes moved by offset, and returns their keys mapped to the
   * keys of their copies. */
  copy: (offset: xy.XY) => Record<string, string> | null;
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
  copy,
  besideOf,
}: UseDuplicateParams): UseDuplicateReturn => {
  const key = Scope.use();
  const client = Synnax.use();
  const { beginTransaction } = useDispatch();
  const repeatRef = useRef<Repeat | null>(null);
  const dragRef = useRef<Drag | null>(null);

  const cached = (): schematic.Schematic | null => {
    const s = client?.schematics.watch({ key }).getCached();
    return query.isLive(s) ? s : null;
  };

  const duplicate = (): void => {
    const keys = new Set(selected.current);
    const nodes = cached()?.nodes.filter((n) => keys.has(n.key)) ?? [];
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
    const remap = copy(offset);
    if (remap == null) return;
    repeatRef.current = {
      copies: nodes.map((n) => remap[n.key]),
      source: nodes[0].position,
      offset,
    };
  };

  const onDragStart = (dragged: Array<{ id: string }>, { copy }: { copy: boolean }) => {
    const s = cached();
    if (s == null) return;
    const tx = beginTransaction({ key });
    dragRef.current = { tx, copied: null };
    const keys = new Set(dragged.map((n) => n.id));
    const originals = s.nodes.filter((n) => keys.has(n.key));
    if (!copy || originals.length === 0) return;
    const remap = new Map(originals.map((n) => [n.key, uuid.create()]));
    const moved = (end: schematic.Handle): schematic.Handle => {
      const node = remap.get(end.node);
      return node == null ? end : { ...end, node };
    };
    // A copy stays where its original was, so no drag takes it out of its container.
    const containers = new Set(
      s.nodes.filter((n) => Node.GroupBox.isContainer(n.config)).map((n) => n.key),
    );
    const changes: schematic.Action[] = originals.map(({ parent, ...rest }) => {
      const node = { ...rest, key: remap.get(rest.key) ?? rest.key };
      let copied = parent == null ? undefined : remap.get(parent);
      if (copied == null && parent != null && containers.has(parent)) copied = parent;
      return schematic.setNode({
        node: copied == null ? node : { ...node, parent: copied },
      });
    });
    // A pipe inside the drag gets a copy. A pipe out of it moves to the copy.
    for (const edge of s.edges) {
      const inside = remap.has(edge.source.node) && remap.has(edge.target.node);
      const crosses = remap.has(edge.source.node) || remap.has(edge.target.node);
      const next = { ...edge, source: moved(edge.source), target: moved(edge.target) };
      if (inside)
        changes.push(schematic.addEdge({ edge: { ...next, key: uuid.create() } }));
      else if (crosses)
        changes.push(
          schematic.removeEdge({ key: edge.key }),
          schematic.addEdge({ edge: next }),
        );
    }
    tx.add(changes);
    dragRef.current = {
      tx,
      copied: new Map(originals.map((n) => [n.key, n.position])),
    };
    repeatRef.current = {
      copies: originals.map((n) => n.key),
      source: originals[0].position,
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
      cached()?.nodes.some((n) => {
        const from = copied.get(n.key);
        return from != null && !xy.equals(from, n.position);
      }) !== true;
    if (still) tx.abort();
    else void tx.commit({ gathers: true });
  };

  return { duplicate, onDragStart, onDragStop };
};

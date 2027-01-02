// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { xy } from "@synnaxlabs/x";
import { useRef } from "react";

import { containerOf, place, type SelectionParams, take } from "@/schematic/copy/items";
import { Node } from "@/schematic/node";
import { useInsert, useRead } from "@/schematic/queries";

/** The last copy, which the next duplicate of the copy repeats. */
interface Repeat {
  /** copies are the keys of the nodes that the next duplicate repeats on. */
  copies: string[];
  /** source is where the original of the first copy was when it was copied. */
  source: xy.XY;
  offset: xy.XY;
}

/** DragCopy is the copy that an ⌥-drag leaves where it starts. */
interface DragCopy {
  actions: schematic.Action[];
  /** from maps each node that the drag moves to where it started. */
  from: ReadonlyMap<string, xy.XY>;
}

export interface UseDuplicateParams extends SelectionParams {
  /** besideOf returns the shift that puts a copy of the nodes to their right. */
  besideOf: (keys: readonly string[]) => xy.XY;
}

export interface UseDuplicateReturn {
  /**
   * Copies the selected nodes to their right. When the selection is the last copy, the
   * copy repeats the move the person gave it.
   */
  duplicate: () => void;
  /** Builds the copy that an ⌥-drag of the nodes leaves, or returns null when the keys
   * name no node. The next duplicate repeats the drag. */
  copyForDrag: (s: schematic.Schematic, keys: readonly string[]) => DragCopy | null;
}

/** useDuplicate duplicates the selection, by a key or a menu, and by an ⌥-drag. */
export const useDuplicate = ({
  selected,
  onSelect,
  sizeOf,
  boxOf,
  besideOf,
}: UseDuplicateParams): UseDuplicateReturn => {
  const read = useRead();
  const insert = useInsert();
  const repeatRef = useRef<Repeat | null>(null);

  const duplicate = (): void => {
    const s = read();
    if (s == null) return;
    const items = take(s, selected.current, "between");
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
    const parentOf = containerOf(s.nodes, { sizeOf, boxOf });
    const { actions, remap, keys } = place({ items, offset, parentOf });
    insert(actions);
    onSelect(keys);
    repeatRef.current = {
      copies: [...remap.values()],
      source: nodes[0].position,
      offset,
    };
  };

  const copyForDrag = (
    s: schematic.Schematic,
    keys: readonly string[],
  ): DragCopy | null => {
    const items = take(s, keys, "between");
    const { nodes } = items;
    if (nodes.length === 0) return null;
    // A copy stays where its original was, so no drag takes it out of its container or
    // its group with a layout.
    const { isContainer, isLaidOut } = Node.GroupBox;
    const holders = new Set(
      s.nodes
        .filter(({ config }) => isContainer(config) || isLaidOut(config))
        .map((n) => n.key),
    );
    const { actions, remap } = place({
      items,
      offset: xy.ZERO,
      parentOf: (_, { parent }) =>
        parent != null && holders.has(parent) ? parent : undefined,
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
    repeatRef.current = {
      copies: nodes.map((n) => n.key),
      source: nodes[0].position,
      offset: xy.ZERO,
    };
    return {
      actions: [...actions, ...moved],
      from: new Map(nodes.map((n) => [n.key, n.position])),
    };
  };

  return { duplicate, copyForDrag };
};

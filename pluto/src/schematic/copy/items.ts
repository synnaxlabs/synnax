// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { type dimensions, uuid, xy } from "@synnaxlabs/x";
import type { RefObject } from "react";

import { Group } from "@/schematic/group";
import { Node } from "@/schematic/node";

/** Items are symbols and lines to copy. */
export interface Items {
  nodes: schematic.Node[];
  edges: schematic.Edge[];
}

/** SelectionParams tell a copy what a person selects, and where it draws. */
export interface SelectionParams {
  /** selected holds the keys of the selection, read when a copy starts. */
  selected: RefObject<string[]>;
  /** onSelect takes the selection that a cut, a paste, or a duplicate leaves. */
  onSelect: (keys: string[]) => void;
  /** sizeOf returns the size a node draws at, or null before it has one. */
  sizeOf: (node: string) => dimensions.Dimensions | null;
  /** boxOf returns the box a node draws in, or null before it has one. */
  boxOf: Group.BoxOf;
}

/**
 * take returns the nodes among the keys, and the lines among the keys ("selected") or
 * each line between two of the nodes ("between").
 */
export const take = (
  { nodes, edges }: Items,
  keys: readonly string[],
  lines: "selected" | "between",
): Items => {
  const held = new Set(keys);
  return {
    nodes: nodes.filter((n) => held.has(n.key)),
    edges: edges.filter((e) =>
      lines === "selected"
        ? held.has(e.key)
        : held.has(e.source.node) && held.has(e.target.node),
    ),
  };
};

/** ParentOf returns the group of a copy whose original left its own group behind. */
export type ParentOf = (
  copy: schematic.Node,
  original: schematic.Node,
) => string | undefined;

/**
 * containerOf returns a {@link ParentOf} that puts a copy in the container or the group
 * with a layout that holds its center. The size of a copy is the size of its original.
 * When the original does not draw, as after a cut or from another schematic, the group
 * must hold the top left of the copy, as with a drop.
 */
export const containerOf =
  (
    nodes: readonly schematic.Node[],
    { sizeOf, boxOf }: Pick<SelectionParams, "sizeOf" | "boxOf">,
  ): ParentOf =>
  ({ position }, original) => {
    const { width, height } = sizeOf(original.key) ?? { width: 0, height: 0 };
    const at = xy.translate(position, { x: width / 2, y: height / 2 });
    // A tee is part of its lines, so it joins no layout.
    const drawn = Node.isJunction(original.config) ? () => null : boxOf;
    return Group.containerAt(nodes, at, drawn) ?? undefined;
  };

export interface PlaceParams {
  items: Items;
  /** offset is the move from each original to its copy. */
  offset: xy.XY;
  parentOf: ParentOf;
}

export interface Placed {
  /** actions add the copies to a schematic. */
  actions: schematic.Action[];
  /** remap maps the key of each node to the key of its copy, in the order of the
   * nodes. */
  remap: Map<string, string>;
  /** keys are the keys of all copies, lines included. */
  keys: string[];
}

/**
 * place copies the items under new keys. A copy joins the copy of its group, and it is
 * never locked. A line with an end that is not among the items has no copy.
 */
export const place = ({ items, offset, parentOf }: PlaceParams): Placed => {
  const remap = new Map(items.nodes.map(({ key }) => [key, uuid.create()]));
  const nodes = items.nodes.map((original): schematic.Node => {
    const { parent, ...rest } = original;
    const copy = {
      ...rest,
      key: remap.get(original.key) as string,
      position: xy.translate(original.position, offset),
      locked: false,
    };
    const group =
      (parent == null ? undefined : remap.get(parent)) ?? parentOf(copy, original);
    return group == null ? copy : { ...copy, parent: group };
  });
  const edges = items.edges.flatMap((edge): schematic.Edge[] => {
    const { source, target, config } = edge;
    const from = remap.get(source.node);
    const to = remap.get(target.node);
    if (from == null || to == null) return [];
    return [
      {
        ...edge,
        key: uuid.create(),
        source: { ...source, node: from },
        target: { ...target, node: to },
        config: { ...config, bends: config.bends.map((b) => xy.translate(b, offset)) },
      },
    ];
  });
  return {
    actions: [
      ...nodes.map((node) => schematic.setNode({ node })),
      ...edges.map((edge) => schematic.addEdge({ edge })),
    ],
    remap,
    keys: [...nodes, ...edges].map(({ key }) => key),
  };
};

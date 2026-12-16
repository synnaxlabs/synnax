// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";

import { Node } from "@/schematic/node";

export interface Params {
  nodes: schematic.Node[];
  edges: schematic.Edge[];
  selected: string[];
  /** pinned holds the keys that a lock holds in place. The selection never grows into
   * them. */
  pinned: ReadonlySet<string>;
}

/**
 * Grows the selection one step. The first step adds the line: each pipe that joins the
 * selection through junctions. When the line adds nothing, the step adds the system:
 * each pipe and symbol that joins the selection.
 * @returns the selected keys, then the added keys.
 */
export const connected = ({ nodes, edges, selected, pinned }: Params): string[] => {
  const sel = new Set(selected);
  const junctions = new Set(
    nodes.filter((n) => Node.isJunction(n.config)).map((n) => n.key),
  );
  const pipes = new Map(edges.map((e) => [e.key, e]));
  const at = new Map<string, schematic.Edge[]>();
  for (const e of edges)
    for (const k of [e.source.node, e.target.node]) {
      const list = at.get(k) ?? [];
      list.push(e);
      at.set(k, list);
    }
  const grow = (pass: (node: string) => boolean): Set<string> => {
    const seen = new Set<string>();
    const queue = [...selected];
    for (let k = queue.pop(); k != null; k = queue.pop()) {
      if (seen.has(k) || (pinned.has(k) && !sel.has(k))) continue;
      seen.add(k);
      const pipe = pipes.get(k);
      if (pipe != null) queue.push(pipe.source.node, pipe.target.node);
      else if (pass(k)) queue.push(...(at.get(k) ?? []).map((e) => e.key));
    }
    return seen;
  };
  const line = [...grow((k) => junctions.has(k) || sel.has(k))].filter(
    (k) => pipes.has(k) && !sel.has(k),
  );
  if (line.length > 0) return [...selected, ...line];
  return [...selected, ...[...grow(() => true)].filter((k) => !sel.has(k))];
};

// kindOf returns the symbol a node draws, with an old name taken as the built-in that
// it draws the same as.
const kindOf = (config: Node.Config): string => {
  const key = Node.symbolKey(config);
  return Node.ALIASES.get(key) ?? key;
};

/**
 * Adds each pipe and symbol of a kind in the selection. The kind of a symbol is the
 * symbol it draws, such as a ball valve. The kind of a pipe is its variant, such as
 * pneumatic. Group boxes are never added.
 * @returns the selected keys, then the added keys.
 */
export const sameKind = ({ nodes, edges, selected, pinned }: Params): string[] => {
  const sel = new Set(selected);
  const items: [string, string][] = [
    ...nodes
      .filter((n) => n.config.variant !== Node.GroupBox.VARIANT)
      .map((n): [string, string] => [n.key, `symbol:${kindOf(n.config)}`]),
    ...edges.map((e): [string, string] => [e.key, `pipe:${e.config.variant}`]),
  ];
  const kinds = new Set(items.filter(([k]) => sel.has(k)).map(([, kind]) => kind));
  const added = items.filter(
    ([k, kind]) => kinds.has(kind) && !sel.has(k) && !pinned.has(k),
  );
  return [...selected, ...added.map(([k]) => k)];
};

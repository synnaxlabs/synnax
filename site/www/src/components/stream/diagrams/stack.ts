// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { DiagramDef, NodeDef } from "@/components/stream/diagrams/types";

const PADDING = 12;
const SIBLING_GAP = 8;
const RANK_GAP = 40;
const MIN_NODE_WIDTH = 92;

interface Measure {
  charWidth: number;
  /** The width of everything in a node beside its label. */
  chrome: number;
}

const MEASURES: Record<NonNullable<DiagramDef["variant"]>, Measure> = {
  schematic: { charWidth: 6.4, chrome: 40 },
  pill: { charWidth: 6.7, chrome: 36 },
};

/**
 * Lays a diagram out for a narrow column. Each column of the diagram becomes a rank,
 * the ranks run from top to bottom, and each node is only as wide as its text needs.
 */
export const stack = (def: DiagramDef): DiagramDef => {
  const { charWidth, chrome } = MEASURES[def.variant ?? "schematic"];
  const width = ({ label, w }: NodeDef): number =>
    Math.min(w, Math.max(MIN_NODE_WIDTH, Math.ceil(label.length * charWidth + chrome)));
  const ranks = [...new Set(def.nodes.map(({ x }) => x))]
    .sort((a, b) => a - b)
    .map((x) => def.nodes.filter((n) => n.x === x).sort((a, b) => a.y - b.y));
  const rankWidths = ranks.map(
    (rank) => rank.reduce((sum, n) => sum + width(n) + SIBLING_GAP, 0) - SIBLING_GAP,
  );
  const contentWidth = Math.max(...rankWidths);
  const nodes: NodeDef[] = [];
  let top = PADDING;
  for (const [i, rank] of ranks.entries()) {
    const height = Math.max(...rank.map(({ h, narrowHeight }) => narrowHeight ?? h));
    let left = PADDING + (contentWidth - rankWidths[i]) / 2;
    for (const node of rank) {
      const w = width(node);
      nodes.push({ ...node, x: left + w / 2, y: top + height / 2, w, h: height });
      left += w + SIBLING_GAP;
    }
    top += height + RANK_GAP;
  }
  return {
    ...def,
    viewBox: `0 0 ${contentWidth + 2 * PADDING} ${top - RANK_GAP + PADDING}`,
    nodes,
  };
};

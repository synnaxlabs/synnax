// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { xy } from "@synnaxlabs/x";
import type { InternalNode } from "@xyflow/react";

import { type Part, type Targets, targetsOf } from "@/schematic/edge/common/pen/snap";
import { Diagram } from "@/vis/diagram";

/** Drawn is a line already laid out. */
export interface Drawn {
  key: string;
  points: xy.XY[];
  width: number;
}

export interface CollectParams {
  lines: Drawn[];
  nodes: Iterable<InternalNode>;
  /** skip is the key of a line that snaps to nothing of its own. */
  skip?: string;
  /** points are more corners to line up with. */
  points?: xy.XY[];
  /** width is the full width of the line being drawn. */
  width: number;
  gap: number;
}

/** collect returns the targets the cursor snaps onto in a schematic: every handle,
 * every corner, and the standard gap beside every straight part. */
export const collect = ({
  lines,
  nodes,
  skip,
  points = [],
  width,
  gap,
}: CollectParams): Targets => {
  const all = [...points];
  const parts: Part[] = [];
  for (const ln of lines) {
    if (ln.key === skip) continue;
    for (let i = 1; i < ln.points.length; i++)
      parts.push({ a: ln.points[i - 1], b: ln.points[i], width: ln.width });
    all.push(...ln.points.slice(1, -1));
  }
  for (const node of nodes) {
    const { handleBounds } = node.internals;
    for (const h of [
      ...(handleBounds?.source ?? []),
      ...(handleBounds?.target ?? []),
    ]) {
      const end = Diagram.resolveEndpoint(node.internals, h.id ?? "");
      if (end != null) all.push(end.position);
    }
  }
  return targetsOf({ points: all, parts, width, gap });
};

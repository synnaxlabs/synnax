// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import type { xy } from "@synnaxlabs/x";

/** toSegments turns an orthogonal polyline into the segments an edge stores. */
export const toSegments = (points: xy.XY[]): schematic.Segment[] => {
  const out: schematic.Segment[] = [];
  for (let i = 1; i < points.length; i++) {
    const dx = points[i].x - points[i - 1].x;
    const dy = points[i].y - points[i - 1].y;
    const seg: schematic.Segment =
      Math.abs(dx) >= Math.abs(dy)
        ? { direction: "x", length: dx }
        : { direction: "y", length: dy };
    if (Math.abs(seg.length) < 0.01) continue;
    const last = out[out.length - 1];
    if (last != null && last.direction === seg.direction) last.length += seg.length;
    else out.push(seg);
  }
  return out;
};

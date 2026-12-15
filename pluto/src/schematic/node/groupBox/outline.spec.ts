// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { xy } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { GroupBox } from "@/schematic/node/groupBox";

/** strayOf returns how far the middle of each segment of run strays from the edge of
 * the rectangle that bounds run, with corners of radius r. */
const strayOf = (run: xy.XY[], r: number): number[] => {
  const xs = run.map((p) => p.x);
  const ys = run.map((p) => p.y);
  const [x0, x1, y0, y1] = [
    Math.min(...xs),
    Math.max(...xs),
    Math.min(...ys),
    Math.max(...ys),
  ];
  const center = { x: (x0 + x1) / 2, y: (y0 + y1) / 2 };
  const half = { x: (x1 - x0) / 2 - r, y: (y1 - y0) / 2 - r };
  return run.map((p, i) => {
    const q = run[(i + 1) % run.length];
    const mid = { x: (p.x + q.x) / 2, y: (p.y + q.y) / 2 };
    const dx = Math.abs(mid.x - center.x) - half.x;
    const dy = Math.abs(mid.y - center.y) - half.y;
    const outside = Math.hypot(Math.max(dx, 0), Math.max(dy, 0));
    return Math.abs(outside + Math.min(Math.max(dx, dy), 0) - r);
  });
};

describe("GroupBox.faceOf", () => {
  it("should follow each 2 px corner of a cabinet's mounting plate within 0.4 px", () => {
    const [, plate] = GroupBox.faceOf(
      "outline_cabinet",
      { width: 200, height: 160 },
      "sealed",
    );
    const [run] = plate.runs;
    expect(Math.max(...strayOf(run, 2))).toBeLessThanOrEqual(0.4);
  });
});

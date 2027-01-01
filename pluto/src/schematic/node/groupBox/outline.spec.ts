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
import { describe, expect, it } from "vitest";

import { GroupBox } from "@/schematic/node/groupBox";

const DIMS = { width: 200, height: 100 };

const wallOf = (
  outline: schematic.symbol.Ref,
  kind: schematic.WallKind = "sealed",
): schematic.Wall => ({ kind, outline, dimensions: DIMS });

const builtin = (name: string): schematic.symbol.Ref => ({ type: "builtin", name });

const extent = ({ points }: GroupBox.Ring) => ({
  x0: Math.min(...points.map((p) => p.x)),
  x1: Math.max(...points.map((p) => p.x)),
  y0: Math.min(...points.map((p) => p.y)),
  y1: Math.max(...points.map((p) => p.y)),
});

describe("GroupBox.boundaryOf", () => {
  it.each([
    ["outline_box", 1.8],
    ["outline_cabinet", 2.5],
  ])("should run the ring of the %s along the middle of its wall", (name, half) => {
    const [ring] = GroupBox.boundaryOf(wallOf(builtin(name)));
    expect(extent(ring)).toEqual({
      x0: half,
      x1: DIMS.width - half,
      y0: half,
      y1: DIMS.height - half,
    });
    expect(ring.halves.every((h) => h === half)).toBe(true);
    expect(ring.halves).toHaveLength(ring.points.length);
  });

  it("should round the corners of the box ring as the box draws them", () => {
    const [{ points }] = GroupBox.boundaryOf(wallOf(builtin("outline_box")));
    // No point of the ring falls in the square corner the box rounds off.
    expect(points.some((p) => p.x < 4 && p.y < 4)).toBe(false);
    // The ring passes the corner of radius 10 at 45° within half a pixel.
    const c = 1.8 + 10;
    const near = Math.min(
      ...points.map((p) => Math.abs(Math.hypot(p.x - c, p.y - c) - 10)),
    );
    expect(near).toBeLessThan(0.5);
  });

  it("should close the ring of the can across the middle of its top plate", () => {
    const [ring] = GroupBox.boundaryOf(wallOf(builtin("outline_can")));
    const top = ring.points.findIndex(
      (p, i) => p.y === 5.5 && ring.points[(i + 1) % ring.points.length].y === 5.5,
    );
    expect(top).toBeGreaterThanOrEqual(0);
    expect(ring.halves[top]).toBe(5);
    expect(ring.halves.filter((h) => h === 0.75)).toHaveLength(ring.halves.length - 1);
    // The can hangs 12 in from each side of its plate, down to its bottom wall.
    expect(extent(ring)).toEqual({ x0: 12, x1: 188, y0: 5.5, y1: 99.25 });
  });

  it("should run the ring of a scope along its dashed limit", () => {
    const [ring] = GroupBox.boundaryOf(wallOf(builtin("outline_box"), "scope"));
    expect(extent(ring)).toEqual({ x0: 0.625, x1: 199.375, y0: 0.625, y1: 99.375 });
    const [can] = GroupBox.boundaryOf(wallOf(builtin("outline_can"), "scope"));
    expect(extent(can).y0).toBe(10);
  });

  it("should give a custom outline no ring before it is traced", () => {
    expect(GroupBox.boundaryOf(wallOf({ type: "custom", key: "rocket" }))).toEqual([]);
  });

  it("should stretch the trace of a custom outline to its container", () => {
    const trace: GroupBox.Trace = {
      size: { width: 50, height: 50 },
      rings: [
        {
          points: [
            { x: 0, y: 25 },
            { x: 25, y: 0 },
            { x: 50, y: 25 },
          ],
          halves: [1, 1, 1],
        },
      ],
    };
    const rings = GroupBox.boundaryOf(
      wallOf({ type: "custom", key: "rocket" }),
      { x: 10, y: 20 },
      trace,
    );
    expect(rings).toEqual([
      {
        points: [
          { x: 10, y: 70 },
          { x: 110, y: 20 },
          { x: 210, y: 70 },
        ],
        halves: [1, 1, 1],
      },
    ]);
  });

  it("should run the ring of a missing outline along the box it draws", () => {
    expect(GroupBox.boundaryOf(wallOf({ type: "missing", key: "gone" }))).toEqual(
      GroupBox.boundaryOf(wallOf(builtin("outline_box"))),
    );
  });

  it("should place the ring with the container's top left at origin", () => {
    const [local] = GroupBox.boundaryOf(wallOf(builtin("outline_cabinet")));
    const [placed] = GroupBox.boundaryOf(wallOf(builtin("outline_cabinet")), {
      x: 40,
      y: -30,
    });
    expect(placed.points).toEqual(
      local.points.map((p) => ({ x: p.x + 40, y: p.y - 30 })),
    );
    expect(placed.halves).toEqual(local.halves);
  });
});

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

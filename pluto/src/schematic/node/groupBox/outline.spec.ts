// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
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
    const ring = GroupBox.boundaryOf(wallOf(builtin(name)));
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
    const { points } = GroupBox.boundaryOf(wallOf(builtin("outline_box")));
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
    const ring = GroupBox.boundaryOf(wallOf(builtin("outline_can")));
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
    const ring = GroupBox.boundaryOf(wallOf(builtin("outline_box"), "scope"));
    expect(extent(ring)).toEqual({ x0: 0.625, x1: 199.375, y0: 0.625, y1: 99.375 });
    const can = GroupBox.boundaryOf(wallOf(builtin("outline_can"), "scope"));
    expect(extent(can).y0).toBe(10);
  });

  it("should run the ring of a custom outline along the edge of its box", () => {
    const ring = GroupBox.boundaryOf(wallOf({ type: "custom", key: "rocket" }));
    expect(ring.points).toEqual([
      { x: 0, y: 0 },
      { x: 200, y: 0 },
      { x: 200, y: 100 },
      { x: 0, y: 100 },
    ]);
    expect(ring.halves).toEqual([0.75, 0.75, 0.75, 0.75]);
  });

  it("should run the ring of a missing outline along the box it draws", () => {
    expect(GroupBox.boundaryOf(wallOf({ type: "missing", key: "gone" }))).toEqual(
      GroupBox.boundaryOf(wallOf(builtin("outline_box"))),
    );
  });

  it("should place the ring with the container's top left at origin", () => {
    const local = GroupBox.boundaryOf(wallOf(builtin("outline_cabinet")));
    const placed = GroupBox.boundaryOf(wallOf(builtin("outline_cabinet")), {
      x: 40,
      y: -30,
    });
    expect(placed.points).toEqual(
      local.points.map((p) => ({ x: p.x + 40, y: p.y - 30 })),
    );
    expect(placed.halves).toEqual(local.halves);
  });
});

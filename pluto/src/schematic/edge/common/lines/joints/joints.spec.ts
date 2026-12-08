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

import { joints } from "@/schematic/edge/common/lines/joints";

const tube = (key: string, width: number, ...points: xy.XY[]): joints.Tube => ({
  key,
  width,
  points,
});

/** corners reads the corners of a patch outline. */
const corners = (d: string): xy.XY[] =>
  [...d.matchAll(/(-?[\d.]+),(-?[\d.]+)/g)].map(([, x, y]) => ({
    x: Number(x),
    y: Number(y),
  }));

describe("hubs", () => {
  it("should join tubes that end at one point, drawn as the widest", () => {
    const a = tube("a", 10, { x: 0, y: 0 }, { x: 100, y: 0 });
    const b = tube("b", 14, { x: 100, y: 0 }, { x: 100, y: 100 });
    const c = tube("c", 10, { x: 200, y: 0 }, { x: 300, y: 0 });
    expect(joints.hubs([a, b, c])).toEqual([{ at: { x: 100, y: 0 }, tube: b }]);
  });

  it("should join ends a fraction of a unit apart", () => {
    const a = tube("a", 10, { x: 0, y: 0 }, { x: 100, y: 0 });
    const b = tube("b", 10, { x: 100.1, y: 0 }, { x: 100.1, y: 100 });
    expect(joints.hubs([a, b])).toHaveLength(1);
  });

  it("should find no hub where a tube ends alone", () => {
    expect(joints.hubs([tube("a", 10, { x: 0, y: 0 }, { x: 100, y: 0 })])).toEqual([]);
  });
});

describe("bridge", () => {
  const over = tube("o", 10, { x: 0, y: 50 }, { x: 100, y: 50 });

  it("should cut a box across the line passed over, clear of each side", () => {
    const d = joints.bridge(over, {
      at: { x: 50, y: 50 },
      under: 10,
      direction: { x: 0, y: 1 },
    });
    expect(d).toBe("M44,42L56,42L56,58L44,58Z");
  });

  it("should run the sides of the cut along a line passed over at a slant", () => {
    const direction = { x: Math.SQRT1_2, y: Math.SQRT1_2 };
    const [a, b, c, d] = corners(
      joints.bridge(over, { at: { x: 50, y: 50 }, under: 10, direction }),
    );
    expect([a.y, b.y, c.y, d.y]).toEqual([42, 42, 58, 58]);
    expect(c.x - b.x).toBeCloseTo(c.y - b.y);
    expect(d.x - a.x).toBeCloseTo(d.y - a.y);
    expect(b.x - a.x).toBeCloseTo(12 * Math.SQRT2);
  });

  it("should wind every cut the same way", () => {
    const back = tube("o", 10, { x: 100, y: 50 }, { x: 0, y: 50 });
    const at = { x: 50, y: 50 };
    const area = (d: string): number => {
      const p = corners(d);
      return p.reduce((s, q, i) => {
        const r = p[(i + 1) % p.length];
        return s + q.x * r.y - r.x * q.y;
      }, 0);
    };
    const up = { x: 0, y: -1 };
    const down = { x: 0, y: 1 };
    const signs = [
      joints.bridge(over, { at, under: 10, direction: down }),
      joints.bridge(over, { at, under: 10, direction: up }),
      joints.bridge(back, { at, under: 10, direction: down }),
    ].map((d) => Math.sign(area(d)));
    expect(new Set(signs).size).toBe(1);
  });
});

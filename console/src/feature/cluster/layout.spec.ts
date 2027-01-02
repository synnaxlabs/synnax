// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan, type xy } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { arrange, type Edge } from "@/feature/cluster/layout";

const SHAPE = 1.5;

const star = (...delays: number[]): Edge[] =>
  delays.map((ms, i) => ({ a: 0, b: i + 1, delay: TimeSpan.milliseconds(ms) }));

const even = (count: number): Edge[] =>
  Array.from({ length: count }, (_, i) => ({ a: 0, b: i + 1 }));

const distance = (points: xy.XY[], { a, b }: Edge): number =>
  Math.hypot(points[a].x - points[b].x, points[a].y - points[b].y);

const side = (p: xy.XY, q: xy.XY, r: xy.XY): number =>
  Math.sign((q.x - p.x) * (r.y - p.y) - (q.y - p.y) * (r.x - p.x));

const crossings = (points: xy.XY[], edges: Edge[]): number =>
  edges.flatMap((l, i) =>
    edges.slice(i + 1).filter((m) => {
      if (new Set([l.a, l.b, m.a, m.b]).size < 4) return false;
      const [p, q, r, s] = [l.a, l.b, m.a, m.b].map((core) => points[core]);
      return side(p, q, r) !== side(p, q, s) && side(r, s, p) !== side(r, s, q);
    }),
  ).length;

describe("cluster layout", () => {
  it("should make a link longer by the logarithm of its delay", () => {
    const edges = star(1, 10, 100);
    const { points } = arrange(4, edges, SHAPE);
    const [short, middle, long] = edges.map((edge) => distance(points, edge));
    expect(middle).toBeGreaterThan(short + 20);
    expect(long).toBeGreaterThan(middle + 20);
    // A hundred times the delay is far from a hundred times the length.
    expect(long).toBeLessThan(short * 2.5);
  });

  it("should give the same picture for the same Cores", () => {
    const edges = star(1, 10, 100, 20);
    expect(arrange(5, edges, SHAPE)).toEqual(arrange(5, edges, SHAPE));
  });

  it("should make links of unknown delay even", () => {
    const edges = even(3);
    const { points } = arrange(4, edges, SHAPE);
    const lengths = edges.map((edge) => distance(points, edge));
    expect(Math.max(...lengths) / Math.min(...lengths)).toBeLessThan(1.05);
  });

  it("should stretch the picture for a new delay, and not turn it", () => {
    const before = arrange(6, star(20, 20, 20, 20, 20), SHAPE).points;
    const after = arrange(6, star(20, 20, 60, 20, 20), SHAPE).points;
    before.forEach((p, i) =>
      expect(Math.hypot(p.x - after[i].x, p.y - after[i].y)).toBeLessThan(120),
    );
  });

  it("should find a picture with no crossed links in any order of the Cores", () => {
    // A hub, and a path through five of its six Cores.
    const pairs = [
      [0, 1],
      [0, 2],
      [0, 3],
      [0, 4],
      [0, 5],
      [0, 6],
      [1, 2],
      [2, 5],
      [5, 4],
      [4, 3],
    ];
    for (let turn = 0; turn < 7; turn++) {
      const edges = pairs.map(([a, b]) => ({ a: (a + turn) % 7, b: (b + turn) % 7 }));
      const { points } = arrange(7, edges, SHAPE);
      expect(crossings(points, edges)).toBe(0);
    }
  });
});

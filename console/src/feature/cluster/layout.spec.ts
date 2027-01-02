// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { xy } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import {
  arrange,
  CORE_SIZE,
  type Edge,
  type Picture,
  stretch,
} from "@/feature/cluster/layout";

const SHAPE = 1.5;

const star = (...steps: number[]): Edge[] =>
  steps.map((step, i) => ({ a: 0, b: i + 1, step }));

const place = (count: number, edges: Edge[]): Picture =>
  stretch(arrange(count, edges, SHAPE), edges, true);

const even = (count: number): Edge[] =>
  Array.from({ length: count }, (_, i) => ({ a: 0, b: i + 1 }));

/**
 * A hub with six Cores around it that also have links. One Core is far from both of its
 * neighbors, by the last two links, and the link before them is between.
 */
const sevenOf = (slow: number): Edge[] =>
  [
    [0, 1, 0],
    [0, 2, 0],
    [0, 3, 0],
    [0, 4, 0],
    [1, 2, 0],
    [1, 4, 0],
    [4, 3, 0],
    [0, 6, 5],
    [2, 5, slow],
    [0, 5, slow],
  ].map(([a, b, step]) => ({ a, b, step }));

const distance = (points: xy.XY[], { a, b }: Edge): number =>
  Math.hypot(points[a].x - points[b].x, points[a].y - points[b].y);

/** The length of a link when nothing else is in the picture. */
const aloneOf = (step?: number): number => {
  const edge = { a: 0, b: 1, step };
  return distance(place(2, [edge]).points, edge);
};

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
  it("should make a link longer with each step of its delay", () => {
    const edges = star(0, 2, 7);
    const { points } = place(4, edges);
    const [short, middle, long] = edges.map((edge) => distance(points, edge));
    expect(middle).toBeGreaterThan(short + 20);
    expect(long).toBeGreaterThan(middle + 20);
    // The circles of the Cores stay large beside the links.
    expect(long).toBeLessThan(short * 2.5);
  });

  it("should keep room for a link and its text beside links of a long delay", () => {
    for (let slow = 2; slow <= 12; slow++) {
      const edges = sevenOf(slow);
      const { points } = place(7, edges);
      const gaps = edges.map((edge) => distance(points, edge) - CORE_SIZE);
      expect(Math.min(...gaps)).toBeGreaterThan(80);
    }
  });

  it("should show at first sight which of seven Cores is far away", () => {
    const { points } = place(7, sevenOf(9));
    const gaps = sevenOf(9).map((edge) => distance(points, edge) - CORE_SIZE);
    const far = Math.min(...gaps.slice(-2));
    expect(far).toBeGreaterThan(1.2 * gaps[gaps.length - 3]);
    expect(far).toBeGreaterThan(1.5 * Math.max(...gaps.slice(0, -3)));
  });

  it.each([1, 1.5])(
    "should give each link most of its length in a room of shape %s",
    (shape) => {
      // Each order of the keys gives another picture of the same Cores.
      for (let turn = 0; turn < 7; turn++) {
        const edges = sevenOf(9).map(({ a, b, step }) => ({
          a: (a + turn) % 7,
          b: (b + turn) % 7,
          step,
        }));
        const { points } = stretch(arrange(7, edges, shape), edges, true);
        const parts = edges.map((edge) => distance(points, edge) / aloneOf(edge.step));
        expect(Math.min(...parts)).toBeGreaterThan(0.75);
      }
    },
  );

  it("should keep the size of the circles when no link is squeezed", () => {
    const edges = star(3, 3, 4);
    const base = arrange(4, edges, SHAPE);
    expect(stretch(base, edges, true).room).toEqual(base.room);
  });

  it("should not grow the room without end when a delay changes again and again", () => {
    const base = arrange(7, sevenOf(12), SHAPE);
    let picture = stretch(base, sevenOf(12), true);
    for (let i = 0; i < 6; i++)
      picture = stretch(picture, sevenOf(12 + (i % 2)), false);
    expect(picture.room.width / base.room.width).toBeLessThan(1.25);
  });

  it("should give the same picture for the same Cores", () => {
    const edges = star(0, 2, 7, 3);
    expect(place(5, edges)).toEqual(place(5, edges));
  });

  it("should make links of unknown delay even", () => {
    const edges = even(3);
    const { points } = place(4, edges);
    const lengths = edges.map((edge) => distance(points, edge));
    expect(Math.max(...lengths) / Math.min(...lengths)).toBeLessThan(1.05);
  });

  it("should stretch the picture for a new delay, and not turn it", () => {
    const before = place(6, star(3, 3, 3, 3, 3)).points;
    const after = place(6, star(3, 3, 6, 3, 3)).points;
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
      const { points } = place(7, edges);
      expect(crossings(points, edges)).toBe(0);
    }
  });

  it("should keep the far Cores near their places for a new delay, with 50 Cores", () => {
    const hubs = 5;
    const edges: Edge[] = Array.from({ length: 49 }, (_, i) =>
      i < hubs - 1
        ? { a: 0, b: i + 1, step: 5 }
        : { a: (i + 1) % hubs, b: i + 1, step: (i * 7) % 11 },
    );
    const first = place(50, edges);
    for (const changed of [10, 14, 40]) {
      const next = edges.map((edge, i) =>
        i === changed ? { ...edge, step: (edge.step ?? 0) + 2 } : edge,
      );
      const { points } = stretch(first, next, false);
      const moved = points.map((p, i) =>
        Math.hypot(p.x - first.points[i].x, p.y - first.points[i].y),
      );
      expect(Math.max(...moved)).toBeLessThan(120);
      expect(crossings(points, next)).toBe(0);
    }
  });
});

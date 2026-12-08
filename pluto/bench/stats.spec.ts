// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import {
  checkAA,
  compare,
  countsDiffer,
  createRandom,
  mannWhitney,
  median,
  pairOrder,
  quantile,
  ratioInterval,
} from "./stats";

// normal draws n values from a normal distribution with Box-Muller.
const normal = (random: () => number, n: number, mean: number, sd: number) =>
  Array.from({ length: n }, () => {
    const u = 1 - random();
    const v = random();
    return mean + sd * Math.sqrt(-2 * Math.log(u)) * Math.cos(2 * Math.PI * v);
  });

describe("bench statistics", () => {
  describe("createRandom", () => {
    it("should give the same values for the same start", () => {
      const a = createRandom(7);
      const b = createRandom(7);
      const values = Array.from({ length: 5 }, () => a());
      expect(Array.from({ length: 5 }, () => b())).toEqual(values);
      for (const v of values) {
        expect(v).toBeGreaterThanOrEqual(0);
        expect(v).toBeLessThan(1);
      }
    });
  });

  describe("median and quantile", () => {
    it("should take the middle value or the mean of the middle two", () => {
      expect(median([3, 1, 2])).toBe(2);
      expect(median([4, 1, 3, 2])).toBe(2.5);
      expect(median([])).toBeNaN();
    });

    it("should read a quantile between neighbors", () => {
      expect(quantile([1, 2, 3, 4, 5], 0.5)).toBe(3);
      expect(quantile([1, 2, 3, 4, 5], 0.25)).toBe(2);
      expect(quantile([10, 20], 0.95)).toBeCloseTo(19.5);
    });
  });

  // Expected values come from scipy.stats.mannwhitneyu with method="asymptotic" and
  // use_continuity=True.
  describe("mannWhitney", () => {
    it("should give U and p for samples with no overlap", () => {
      const r = mannWhitney([1, 2, 3], [4, 5, 6]);
      expect(r.u).toBe(0);
      expect(r.p).toBeCloseTo(0.08085559837005224, 6);
    });

    it("should give p of 1 for the same samples", () => {
      const r = mannWhitney([1, 2, 3], [1, 2, 3]);
      expect(r.u).toBe(4.5);
      expect(r.p).toBe(1);
    });

    it("should correct for ties", () => {
      const r = mannWhitney([1, 1, 2, 3], [2, 3, 3, 4]);
      expect(r.u).toBe(2.5);
      expect(r.p).toBeCloseTo(0.13416918012812581, 6);
    });

    it("should take samples of different sizes", () => {
      const r = mannWhitney([3, 1, 4, 1, 5, 9, 2, 6], [5, 3, 5, 8, 9, 7, 9, 3, 2]);
      expect(r.u).toBe(22.5);
      expect(r.p).toBeCloseTo(0.20702196820234253, 6);
    });
  });

  describe("ratioInterval", () => {
    it("should hold 1 for two draws of one distribution", () => {
      const random = createRandom(1);
      const a = normal(random, 40, 10, 1);
      const b = normal(random, 40, 10, 1);
      const r = ratioInterval(a, b, createRandom(2));
      expect(r.low).toBeLessThan(1);
      expect(r.high).toBeGreaterThan(1);
    });

    it("should leave out 1 for a 10% shift", () => {
      const random = createRandom(1);
      const a = normal(random, 40, 10, 0.5);
      const b = normal(random, 40, 11, 0.5);
      const r = ratioInterval(a, b, createRandom(2));
      expect(r.ratio).toBeCloseTo(1.1, 1);
      expect(r.low).toBeGreaterThan(1);
    });

    it("should give the same interval for the same start", () => {
      const a = [1, 2, 3, 4, 5];
      const b = [2, 3, 4, 5, 6];
      expect(ratioInterval(a, b, createRandom(3), 500)).toEqual(
        ratioInterval(a, b, createRandom(3), 500),
      );
    });
  });

  describe("pairOrder", () => {
    it("should take each order in half the pairs", () => {
      const order = pairOrder(20, createRandom(4));
      expect(order).toHaveLength(20);
      expect(order.filter(([first]) => first === "a")).toHaveLength(10);
      expect(order.filter(([first]) => first === "b")).toHaveLength(10);
      for (const [first, second] of order) expect(first).not.toBe(second);
    });

    it("should differ by at most one for an odd count", () => {
      const order = pairOrder(21, createRandom(5));
      const ab = order.filter(([first]) => first === "a").length;
      expect(Math.abs(ab - (21 - ab))).toBe(1);
    });
  });

  describe("compare", () => {
    it("should find a 10% slowdown slower", () => {
      const random = createRandom(6);
      const a = normal(random, 30, 10, 0.3);
      const b = normal(random, 30, 11, 0.3);
      const c = compare(a, b, 0.02, createRandom(7));
      expect(c.p).toBeLessThan(0.01);
      expect(c.verdict).toBe("slower");
    });

    it("should find a 10% speedup faster", () => {
      const random = createRandom(6);
      const a = normal(random, 30, 11, 0.3);
      const b = normal(random, 30, 10, 0.3);
      expect(compare(a, b, 0.02, createRandom(7)).verdict).toBe("faster");
    });

    it("should find no change within the host's noise floor", () => {
      const random = createRandom(6);
      const a = normal(random, 30, 10, 0.3);
      const b = normal(random, 30, 11, 0.3);
      const c = compare(a, b, 0.15, createRandom(7));
      expect(c.p).toBeLessThan(0.01);
      expect(c.verdict).toBe("no change");
    });

    it("should find no change for two draws of one distribution", () => {
      const random = createRandom(8);
      const a = normal(random, 30, 10, 1);
      const b = normal(random, 30, 10, 1);
      expect(compare(a, b, 0, createRandom(9)).verdict).toBe("no change");
    });
  });

  describe("countsDiffer", () => {
    it("should find the same counts the same", () => {
      expect(countsDiffer([12, 12, 12], [12, 12, 12])).toBe(false);
    });

    it("should find a difference of one a change", () => {
      expect(countsDiffer([12, 12, 12], [13, 13, 13])).toBe(true);
    });
  });

  describe("checkAA", () => {
    it("should take the largest move of each measure as its floor", () => {
      const r = checkAA([
        { measure: "cpu", ratio: 1.01, p: 0.5 },
        { measure: "cpu", ratio: 0.97, p: 0.4 },
        { measure: "main", ratio: 1.02, p: 0.3 },
      ]);
      expect(r.floors.cpu).toBeCloseTo(0.03);
      expect(r.floors.main).toBeCloseTo(0.02);
      expect(r.noisy).toBe(false);
    });

    it("should find a host noisy when a measure moves more than 5%", () => {
      const r = checkAA([{ measure: "cpu", ratio: 1.06, p: 0.5 }]);
      expect(r.noisyMeasures).toEqual(["cpu"]);
      expect(r.noisy).toBe(true);
    });

    it("should find a host noisy when more than 1 in 100 tests are false changes", () => {
      const results = Array.from({ length: 100 }, (_, i) => ({
        measure: "cpu",
        ratio: 1,
        p: i < 2 ? 0.001 : 0.5,
      }));
      const r = checkAA(results);
      expect(r.falseRate).toBe(0.02);
      expect(r.noisy).toBe(true);
    });
  });
});

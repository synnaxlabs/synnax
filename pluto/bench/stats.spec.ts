// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { median } from "@synnaxlabs/bench/stats";
import { describe, expect, it } from "vitest";

import {
  checkAA,
  compare,
  createRandom,
  mannWhitney,
  pairOrder,
  quantile,
  ratioInterval,
  splitFloor,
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

    it("should read infinity between two infinite neighbors", () => {
      expect(quantile([1, Infinity, Infinity], 0.9)).toBe(Infinity);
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
    it("should find a 20% rise higher", () => {
      const random = createRandom(6);
      const a = normal(random, 30, 10, 0.3);
      const b = normal(random, 30, 12, 0.3);
      const c = compare(a, b, 0.02, createRandom(7));
      expect(c.p).toBeLessThan(0.01);
      expect(c.verdict).toBe("higher");
    });

    it("should find a 20% fall lower", () => {
      const random = createRandom(6);
      const a = normal(random, 30, 12, 0.3);
      const b = normal(random, 30, 10, 0.3);
      expect(compare(a, b, 0.02, createRandom(7)).verdict).toBe("lower");
    });

    it("should find a change under 10% no clear change, even when p is small", () => {
      const random = createRandom(6);
      const a = normal(random, 30, 10, 0.3);
      const b = normal(random, 30, 10.5, 0.3);
      const c = compare(a, b, 0, createRandom(7));
      expect(c.p).toBeLessThan(0.01);
      expect(c.low).toBeGreaterThan(1);
      expect(c.verdict).toBe("no clear change");
    });

    it("should find no clear change when p is not under 0.01", () => {
      const c = compare([10, 11, 12], [13, 14, 15], 0, createRandom(7));
      expect(c.ratio).toBeGreaterThan(1.1);
      expect(c.low).toBeGreaterThan(1);
      expect(c.p).toBeGreaterThanOrEqual(0.01);
      expect(c.verdict).toBe("no clear change");
    });

    it("should give no verdict when the host's floor is over the bar", () => {
      const random = createRandom(6);
      const a = normal(random, 30, 10, 0.3);
      const b = normal(random, 30, 12, 0.3);
      const c = compare(a, b, 0.25, createRandom(7));
      expect(c.p).toBeLessThan(0.01);
      expect(c.floor).toBe(0.25);
      expect(c.verdict).toBe("floor over the bar");
    });

    it("should give no verdict when one A/A arm did no work", () => {
      const c = compare([1, 1, 1], [2, 2, 2], Infinity, createRandom(9));
      expect(c.verdict).toBe("floor over the bar");
    });

    it("should find a change that moves further than a floor over the bar", () => {
      const random = createRandom(6);
      const a = normal(random, 30, 10, 0.3);
      const b = normal(random, 30, 12, 0.3);
      const c = compare(a, b, 0.15, createRandom(7));
      expect(c.verdict).toBe("higher");
    });

    it("should find no clear change under 10%, whatever the floor", () => {
      const random = createRandom(6);
      const a = normal(random, 30, 10, 0.3);
      const b = normal(random, 30, 10.5, 0.3);
      expect(compare(a, b, 0.25, createRandom(7)).verdict).toBe("no clear change");
    });

    it("should find a change at a floor of exactly the bar", () => {
      const random = createRandom(6);
      const a = normal(random, 30, 10, 0.3);
      const b = normal(random, 30, 12, 0.3);
      expect(compare(a, b, 0.1, createRandom(7)).verdict).toBe("higher");
    });

    it("should find no clear change for two arms of zeros", () => {
      const c = compare([0, 0, 0], [0, 0, 0], 0, createRandom(9));
      expect(c.ratio).toBe(1);
      expect(c.verdict).toBe("no clear change");
    });

    it("should find no clear change for two draws of one distribution", () => {
      const random = createRandom(8);
      const a = normal(random, 30, 10, 1);
      const b = normal(random, 30, 10, 1);
      expect(compare(a, b, 0, createRandom(9)).verdict).toBe("no clear change");
    });
  });

  describe("splitFloor", () => {
    it("should find no floor for passes that all agree", () => {
      expect(splitFloor([5, 5, 5, 5], [5, 5, 5, 5], createRandom(3))).toBe(0);
    });

    it("should find a wide floor when the passes fall in two groups", () => {
      const a = [1, 2, 1, 2, 1, 2, 1, 2, 1, 2, 1, 2];
      const b = [2, 1, 2, 1, 2, 1, 2, 1, 2, 1, 2, 1];
      expect(splitFloor(a, b, createRandom(3))).toBeGreaterThan(0.3);
    });

    it("should find a narrower floor from more passes", () => {
      const random = createRandom(4);
      const few = splitFloor(
        normal(random, 6, 10, 1),
        normal(random, 6, 10, 1),
        createRandom(5),
      );
      const many = splitFloor(
        normal(random, 60, 10, 1),
        normal(random, 60, 10, 1),
        createRandom(5),
      );
      expect(many).toBeLessThan(few);
    });

    it("should find an infinite floor when one arm did no work", () => {
      expect(splitFloor([0, 0, 0], [1, 1, 1], createRandom(3))).toBe(Infinity);
    });
  });

  describe("checkAA", () => {
    it("should keep a floor for each measure of each case", () => {
      const r = checkAA(
        [
          {
            case: "live",
            measure: "cpu",
            a: [10, 10, 10, 10],
            b: [10, 10, 10, 10],
            p: 0.5,
          },
          {
            case: "table",
            measure: "cpu",
            a: [10, 10.2, 10, 10.2],
            b: [10.2, 10, 10.2, 10],
            p: 0.5,
          },
        ],
        createRandom(3),
      );
      expect(r.floors.live.cpu).toBe(0);
      expect(r.floors.table.cpu).toBeGreaterThan(0);
      expect(r.floors.table.cpu).toBeLessThan(0.03);
      expect(r.noisy).toBe(false);
    });

    it("should find a host noisy when the passes of a measure fall in two groups", () => {
      const r = checkAA(
        [
          {
            case: "live",
            measure: "gpu",
            a: [1, 2, 1, 2, 1, 2],
            b: [2, 1, 2, 1, 2, 1],
            p: 0.5,
          },
        ],
        createRandom(3),
      );
      expect(r.noisyMeasures).toEqual(["live: gpu"]);
      expect(r.noisy).toBe(true);
    });

    it("should find a host noisy when one arm did no work", () => {
      const r = checkAA(
        [{ case: "resize", measure: "fps", a: [0, 0, 0], b: [1, 1, 1], p: 0.5 }],
        createRandom(3),
      );
      expect(r.noisyMeasures).toEqual(["resize: fps"]);
    });

    const withFalses = (n: number, falses: number) =>
      Array.from({ length: n }, (_, i) => ({
        case: "live",
        measure: "cpu",
        a: [10, 10],
        b: [10, 10],
        p: i < falses ? 0.001 : 0.5,
      }));

    it("should find a host quiet when its false changes fit a 1% rate", () => {
      const r = checkAA(withFalses(112, 2), createRandom(3));
      expect(r.falseRate).toBeCloseTo(2 / 112);
      expect(r.noisy).toBe(false);
    });

    it("should find a host noisy when its false changes are too many for a 1% rate", () => {
      expect(checkAA(withFalses(112, 5), createRandom(3)).noisy).toBe(true);
    });
  });
});

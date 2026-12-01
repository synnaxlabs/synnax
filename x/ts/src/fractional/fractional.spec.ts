// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { fractional } from "@/fractional";

describe("fractional", () => {
  describe("keyBetween", () => {
    it.each<[string | null, string | null, string]>([
      [null, null, "a0"],
      ["a0", null, "a1"],
      [null, "a0", "Zz"],
      ["a0", "a1", "a0V"],
      ["a0", "a0V", "a0G"],
      ["a1", "a2", "a1V"],
      ["Zz", "a0", "ZzV"],
      ["a0V", "a1", "a0l"],
      ["az", null, "b00"],
      ["Zz", null, "a0"],
      [null, "Zz", "Zy"],
      ["b0z", null, "b10"],
      [null, "A00000000000000000000000001", "A00000000000000000000000000"],
      ["zzzzzzzzzzzzzzzzzzzzzzzzzzz", null, "zzzzzzzzzzzzzzzzzzzzzzzzzzzV"],
      ["a0", "a00001", "a00000V"],
    ])("should generate a key between %s and %s", (a, b, expected) => {
      expect(fractional.keyBetween(a, b)).toBe(expected);
    });

    it.each<[string | null, string | null]>([
      ["a00", null],
      ["A00000000000000000000000000", null],
      ["a0", "a0"],
      ["a1", "a0"],
      ["!", null],
      ["a", null],
      ["", null],
    ])("should throw for the keys %s and %s", (a, b) => {
      expect(() => fractional.keyBetween(a, b)).toThrow();
    });

    it("should keep keys in order under repeated inserts", () => {
      const keys = [fractional.keyBetween(null, null)];
      for (let i = 0; i < 500; i++) {
        const j = (i * 7919) % (keys.length + 1);
        keys.splice(j, 0, fractional.keyBetween(keys[j - 1] ?? null, keys[j] ?? null));
      }
      expect(new Set(keys).size).toBe(keys.length);
      expect(keys.toSorted()).toEqual(keys);
    });
  });

  describe("keysBetween", () => {
    it.each<[string | null, string | null, number, string[]]>([
      [null, null, 5, ["a0", "a1", "a2", "a3", "a4"]],
      ["a0", null, 3, ["a1", "a2", "a3"]],
      [null, "a0", 3, ["Zx", "Zy", "Zz"]],
      ["a0", "a1", 5, ["a08", "a0G", "a0V", "a0d", "a0l"]],
      ["a0", "a1", 0, []],
    ])("should generate keys between %s and %s", (a, b, n, expected) => {
      expect(fractional.keysBetween(a, b, n)).toEqual(expected);
    });

    it("should throw for reversed bounds", () => {
      expect(() => fractional.keysBetween("a1", "a0", 3)).toThrow();
    });
  });
});

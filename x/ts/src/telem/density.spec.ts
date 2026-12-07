// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it, test } from "vitest";

import { Density } from "@/telem";

describe("Density", () => {
  describe("construct", () => {
    test("construct from CrudeValueExtension", () => {
      const density = new Density({ value: 8 });
      expect(density.valueOf()).toBe(8);
    });

    test("construct from number", () => {
      const density = new Density(8);
      expect(density.valueOf()).toBe(8);
    });

    test("construct from Density", () => {
      const density = new Density(8);
      expect(density.valueOf()).toBe(8);
    });
  });

  describe("schema", () => {
    it("should parse number", () => {
      const density = Density.z.parse(8);
      expect(density).toBeInstanceOf(Density);
      expect(density.valueOf()).toBe(8);
    });

    it("should pass through existing Density instance", () => {
      const original = new Density(4);
      const density = Density.z.parse(original);
      expect(density).toBe(original);
      expect(density.valueOf()).toBe(4);
    });

    const testCases = [
      { input: 1, expected: 1 },
      { input: 2, expected: 2 },
      { input: 4, expected: 4 },
      { input: 8, expected: 8 },
      { input: 0, expected: 0 },
    ];

    testCases.forEach(({ input, expected }) => {
      it(`should parse ${input} to Density with value ${expected}`, () => {
        const density = Density.z.parse(input);
        expect(density).toBeInstanceOf(Density);
        expect(density.valueOf()).toBe(expected);
      });
    });
  });
});

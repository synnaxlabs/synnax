// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it, test } from "vitest";

import { Size } from "@/telem";

describe("Size", () => {
  describe("construct", () => {
    test("construct from CrudeValueExtension", () => {
      const size = new Size({ value: 1024 });
      expect(size.valueOf()).toBe(1024);
    });

    test("construct from number", () => {
      const size = new Size(1024);
      expect(size.valueOf()).toBe(1024);
    });

    test("construct from Size", () => {
      const size = new Size(1024);
      expect(size.valueOf()).toBe(1024);
    });
  });
  const TO_STRING_TESTS: Array<[Size, string]> = [
    [Size.bytes(1), "1B"],
    [Size.kilobytes(1), "1KB"],
    [Size.megabytes(1), "1MB"],
    [Size.gigabytes(1), "1GB"],
    [Size.terabytes(1), "1TB"],
    [Size.megabytes(4).add(Size.kilobytes(500)), "4MB 500KB"],
  ];

  test("toString", () => {
    TO_STRING_TESTS.forEach(([size, expected]) => {
      expect(size.toString()).toEqual(expected);
    });
  });

  it.each([
    [Size.ZERO, "0 B"],
    [Size.bytes(999), "999 B"],
    [Size.bytes(1000), "1 KB"],
    [Size.bytes(17_900), "17.9 KB"],
    [Size.bytes(99_940), "99.9 KB"],
    [Size.bytes(99_960), "100 KB"],
    [Size.bytes(999_400), "999 KB"],
    [Size.bytes(999_600), "1 MB"],
    [Size.megabytes(268.4), "268 MB"],
    [Size.megabytes(1212.75), "1.2 GB"],
    [Size.terabytes(2), "2 TB"],
    [Size.terabytes(12_345), "12345 TB"],
    [Size.megabytes(-1.5), "-1.5 MB"],
  ])("should print %s in semantic format", (size, expected) => {
    expect(size.toString("semantic")).toEqual(expected);
  });

  const TRUNCATE_TESTS: Array<[Size, Size, Size]> = [
    [Size.bytes(1).add(Size.kilobytes(1)), Size.KILOBYTE, Size.kilobytes(1)],
    [Size.megabytes(100).add(Size.kilobytes(500)), Size.MEGABYTE, Size.megabytes(100)],
    [
      Size.gigabytes(1).add(Size.megabytes(500)).add(Size.kilobytes(500)),
      Size.MEGABYTE,
      Size.gigabytes(1).add(Size.megabytes(500)),
    ],
  ];

  test("truncate", () => {
    TRUNCATE_TESTS.forEach(([size, unit, expected]) => {
      expect(size.truncate(unit).valueOf()).toEqual(expected.valueOf());
    });
  });

  describe("schema", () => {
    it("should parse number", () => {
      const size = Size.z.parse(1024);
      expect(size).toBeInstanceOf(Size);
      expect(size.valueOf()).toBe(1024);
    });

    it("should pass through existing Size instance", () => {
      const original = new Size(2048);
      const size = Size.z.parse(original);
      expect(size).toBe(original);
      expect(size.valueOf()).toBe(2048);
    });

    it("should parse a string", () => {
      const size = Size.z.parse("1024");
      expect(size).toBeInstanceOf(Size);
      expect(size.valueOf()).toBe(1024);
    });

    const testCases = [
      { input: 0, expected: 0 },
      { input: 1, expected: 1 },
      { input: 1024, expected: 1024 },
      { input: 1048576, expected: 1048576 },
      { input: 1073741824, expected: 1073741824 },
    ];

    testCases.forEach(({ input, expected }) => {
      it(`should parse ${input} to Size with value ${expected}`, () => {
        const size = Size.z.parse(input);
        expect(size).toBeInstanceOf(Size);
        expect(size.valueOf()).toBe(expected);
      });
    });
  });

  describe("arithmetic operations", () => {
    test("add", () => {
      const s1 = Size.kilobytes(10);
      const s2 = Size.kilobytes(5);
      const result = s1.add(s2);
      expect(result).toBeInstanceOf(Size);
      expect(result.valueOf()).toBe(15000);
    });

    test("add with number", () => {
      const s1 = Size.bytes(100);
      const result = s1.add(50);
      expect(result).toBeInstanceOf(Size);
      expect(result.valueOf()).toBe(150);
    });

    test("sub", () => {
      const s1 = Size.kilobytes(10);
      const s2 = Size.kilobytes(3);
      const result = s1.sub(s2);
      expect(result).toBeInstanceOf(Size);
      expect(result.valueOf()).toBe(7000);
    });

    test("sub with number", () => {
      const s1 = Size.bytes(100);
      const result = s1.sub(30);
      expect(result).toBeInstanceOf(Size);
      expect(result.valueOf()).toBe(70);
    });

    test("mult", () => {
      const s1 = Size.kilobytes(5);
      const result = s1.mult(2);
      expect(result).toBeInstanceOf(Size);
      expect(result.valueOf()).toBe(10000);
    });

    test("mult with decimal", () => {
      const s1 = Size.kilobytes(10);
      const result = s1.mult(0.5);
      expect(result).toBeInstanceOf(Size);
      expect(result.valueOf()).toBe(5000);
    });

    test("div", () => {
      const s1 = Size.kilobytes(10);
      const result = s1.div(2);
      expect(result).toBeInstanceOf(Size);
      expect(result.valueOf()).toBe(5000);
    });

    test("div with decimal", () => {
      const s1 = Size.kilobytes(5);
      const result = s1.div(0.5);
      expect(result).toBeInstanceOf(Size);
      expect(result.valueOf()).toBe(10000);
    });
  });
});

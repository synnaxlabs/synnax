// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { readFileSync } from "node:fs";

import { describe, expect, it, test } from "vitest";

import { primitive } from "@/primitive";
import { type CrudeDataType, DataType, DataTypeCode } from "@/telem";

describe("DataType", () => {
  describe("isInt64Like", () => {
    it("should hold only int64 and timestamp", () => {
      expect(DataType.INT64.isInt64Like).toBe(true);
      expect(DataType.TIMESTAMP.isInt64Like).toBe(true);
      expect(DataType.UINT64.isInt64Like).toBe(false);
      expect(DataType.FLOAT64.isInt64Like).toBe(false);
    });
  });

  describe("widen", () => {
    // The vectors are shared with the Python implementation.
    const VECTORS_URL = new URL("../../../testdata/telem/widen.json", import.meta.url);
    const { cases } = JSON.parse(readFileSync(VECTORS_URL, "utf-8")) as {
      cases: Array<{ a: string; b: string; widened?: string; error?: boolean }>;
    };
    it("should hold every pair of data types", () => expect(cases).toHaveLength(289));
    cases.forEach(({ a, b, widened, error }) =>
      it(`should widen ${a} and ${b}`, () => {
        const [da, db] = [new DataType(a), new DataType(b)];
        if (error === true)
          expect(() => da.widen(db)).toThrow(
            `cannot widen ${a} and ${b} into one data type`,
          );
        else expect(da.widen(db).toString()).toEqual(widened);
      }),
    );
    it("should widen a crude data type", () => {
      expect(DataType.INT8.widen("float32")).toEqual(DataType.FLOAT32);
      expect(DataType.INT8.widen(new Int16Array())).toEqual(DataType.INT16);
    });
    it("should throw when a crude data type names no data type", () => {
      expect(() => DataType.INT8.widen("float")).toThrow('"float" is not a data type');
    });
  });

  describe("code", () => {
    const CODES: Array<[DataType, number]> = [
      [DataType.UINT8, 1],
      [DataType.UINT16, 2],
      [DataType.UINT32, 3],
      [DataType.UINT64, 4],
      [DataType.INT8, 5],
      [DataType.INT16, 6],
      [DataType.INT32, 7],
      [DataType.INT64, 8],
      [DataType.FLOAT32, 9],
      [DataType.FLOAT64, 10],
      [DataType.TIMESTAMP, 11],
      [DataType.UUID, 12],
      [DataType.STRING, 13],
      [DataType.BYTES, 14],
      [DataType.JSON, 15],
      [DataType.BOOLEAN, 16],
      [DataType.VIDEO, 17],
    ];
    CODES.forEach(([dt, code]) =>
      it(`should map ${dt.toString()} to code ${code} and back`, () => {
        expect(dt.code).toEqual(code);
        expect(DataType.fromCode(code)?.equals(dt)).toBe(true);
      }),
    );
    it("should give no data type to a code with no data type", () => {
      [0, 18, 255].forEach((code) => expect(DataType.fromCode(code)).toBeUndefined());
    });
  });

  describe("isVariable", () => {
    it("should return true if the data type has a variable length", () => {
      expect(DataType.INT32.isVariable).toBe(false);
    });
    it("should return false if the data type does not have a variable length", () => {
      expect(DataType.STRING.isVariable).toBe(true);
    });
    it("should return true for BYTES", () => {
      expect(DataType.BYTES.isVariable).toBe(true);
    });
    it("should return true for VIDEO", () => {
      expect(DataType.VIDEO.isVariable).toBe(true);
    });
    it("should return false for BOOLEAN", () => {
      expect(DataType.BOOLEAN.isVariable).toBe(false);
    });
    it("should report density BIT8 for BOOLEAN", () => {
      expect(DataType.BOOLEAN.density.valueOf()).toBe(1);
    });
  });

  describe("construct", () => {
    test("construct from CrudeValueExtension", () => {
      const dt = new DataType({ value: "int32" });
      expect(dt.toString()).toBe("int32");
    });

    const tests: Array<[CrudeDataType, DataType]> = [
      [new Int32Array(), DataType.INT32],
      [new Int8Array(), DataType.INT8],
      [new Uint8Array(), DataType.UINT8],
      [new Uint16Array(), DataType.UINT16],
      [new Uint32Array(), DataType.UINT32],
      [new BigInt64Array(), DataType.INT64],
      [new BigUint64Array(), DataType.UINT64],
      [new Float32Array(), DataType.FLOAT32],
      [new Float64Array(), DataType.FLOAT64],
      [new BigInt64Array(), DataType.INT64],
      [new BigUint64Array(), DataType.UINT64],
    ];
    tests.forEach(([array, expected]) => {
      test(`construct from ${array.constructor.name} to ${expected.toString()}`, () => {
        const dt = new DataType(array);
        expect(dt.toString()).toBe(expected.toString());
      });
    });

    test("from a subclass of a typed array", () => {
      class Samples extends Float32Array {}
      expect(new DataType(new Samples(2)).equals(DataType.FLOAT32)).toBe(true);
    });

    test("from a Node Buffer", () => {
      expect(new DataType(Buffer.from([1, 2])).equals(DataType.UINT8)).toBe(true);
    });

    test("from data type", () => {
      const dt = new DataType(DataType.INT32);
      expect(dt.toString()).toBe(DataType.INT32.toString());
    });

    test("from string", () => {
      const dt = new DataType("int32");
      expect(dt.toString()).toBe("int32");
    });

    test("from the empty string", () => {
      const dt = new DataType("");
      expect(dt.toString()).toBe("");
      expect(dt.code).toEqual(DataTypeCode.unknown);
      expect(DataType.z.parse("").equals(dt)).toBe(true);
    });

    test("from a string that names no data type", () => {
      expect(() => new DataType("custom")).toThrow('"custom" is not a data type');
      expect(() => new DataType({ value: "f32" })).toThrow('"f32" is not a data type');
    });
  });

  describe("equals", () => {
    const TESTS: [string, CrudeDataType, boolean][] = [
      ["DataType.INT32", DataType.INT32, true],
      ["DataType.INT64", DataType.INT64, false],
      ["int32", "int32", true],
      ["int64", "int64", false],
      ["an Int32Array", new Int32Array([1]), true],
      ["a Float32Array", new Float32Array([1]), false],
      ["{ value: int32 }", { value: "int32" }, true],
      ["{ value: int64 }", { value: "int64" }, false],
    ];
    TESTS.forEach(([name, other, expected]) =>
      it(`should return ${expected} when comparing int32 to ${name}`, () => {
        expect(DataType.INT32.equals(other)).toBe(expected);
      }),
    );
  });

  describe("matches", () => {
    it("should return true when any of the data types is equal", () => {
      expect(
        DataType.INT64.matches(new Float32Array([1]), new BigInt64Array([1n])),
      ).toBe(true);
      expect(DataType.INT64.matches("int32", { value: "int64" })).toBe(true);
    });
    it("should return false when none of the data types is equal", () => {
      expect(DataType.INT64.matches(new Float32Array([1]), { value: "int32" })).toBe(
        false,
      );
      expect(DataType.INT64.matches()).toBe(false);
    });
  });

  describe("schema", () => {
    it("should parse string", () => {
      const dt = DataType.z.parse("int32");
      expect(dt).toBeInstanceOf(DataType);
      expect(dt.toString()).toBe("int32");
    });

    it("should pass through existing DataType instance", () => {
      const original = DataType.INT32;
      const dt = DataType.z.parse(original);
      expect(dt).toBe(original);
      expect(dt.toString()).toBe("int32");
    });

    it("should reject a string that names no data type", () => {
      expect(DataType.z.safeParse("custom").success).toBe(false);
      expect(DataType.z.safeParse({ value: "custom" }).success).toBe(false);
    });

    it("should parse a structurally-equivalent DataType from another realm", () => {
      const foreign = { value: "timestamp" };
      const dt = DataType.z.parse(foreign);
      expect(dt).toBeInstanceOf(DataType);
      expect(dt.toString()).toBe("timestamp");
    });

    const testCases = [
      { input: "int8", expected: "int8", short: "i8" },
      { input: "int16", expected: "int16", short: "i16" },
      { input: "int32", expected: "int32", short: "i32" },
      { input: "int64", expected: "int64", short: "i64" },
      { input: "uint8", expected: "uint8", short: "u8" },
      { input: "uint16", expected: "uint16", short: "u16" },
      { input: "uint32", expected: "uint32", short: "u32" },
      { input: "uint64", expected: "uint64", short: "u64" },
      { input: "float32", expected: "float32", short: "f32" },
      { input: "float64", expected: "float64", short: "f64" },
      { input: "string", expected: "string", short: "str" },
      { input: "timestamp", expected: "timestamp", short: "ts" },
      { input: "uuid", expected: "uuid", short: "uuid" },
      { input: "json", expected: "json", short: "json" },
      { input: "bytes", expected: "bytes", short: "bytes" },
      { input: "video", expected: "video", short: "video" },
    ];

    testCases.forEach(({ input, expected, short }) => {
      it(`should parse "${input}" to DataType with value "${expected}"`, () => {
        const dt = DataType.z.parse(input);
        expect(dt).toBeInstanceOf(DataType);
        expect(dt.toString()).toBe(expected);
        expect(dt.toString(true)).toBe(short);
      });
    });
  });

  describe("hash", () => {
    it("returns the data type identifier as a string", () => {
      expect(DataType.FLOAT32.hash()).toBe("float32");
      expect(DataType.STRING.hash()).toBe("string");
    });

    it("is stable across instances representing the same data type", () => {
      expect(new DataType("uint8").hash()).toBe(new DataType("uint8").hash());
    });

    it("differs across distinct data types", () => {
      expect(DataType.FLOAT32.hash()).not.toBe(DataType.FLOAT64.hash());
    });

    it("satisfies primitive.isHashable", () => {
      expect(primitive.isHashable(DataType.FLOAT32)).toBe(true);
    });
  });
});

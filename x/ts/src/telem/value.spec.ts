// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";
import * as z from "zod";

import { binary } from "@/binary";
import { isCrudeValueExtension, TimeSpan, ValueExtension } from "@/telem";

describe("ValueExtension", () => {
  class MyValueExtension extends ValueExtension<bigint> {}

  describe("valueOf", () => {
    it("should return the value", () => {
      const value = new MyValueExtension(12n);
      expect(value.valueOf()).toEqual(12n);
    });
  });

  describe("toJSON", () => {
    it("should return the value", () => {
      const value = new MyValueExtension(12n);
      expect(value.toJSON()).toEqual(12n);
    });
  });

  describe("toString", () => {
    it("should return the value", () => {
      const value = new MyValueExtension(12n);
      expect(value.toString()).toEqual("12");
    });
  });

  describe("encode + decode", () => {
    it("should encode + decode a value extension", () => {
      const v = { myDog: new MyValueExtension(12n) };
      const encoded = binary.JSON_CODEC.encode(v);
      const decoded = binary.JSON_CODEC.decode(encoded);
      expect(decoded).toEqual({ myDog: "12" });
    });

    it("should encode + decode a value extension with a schema", () => {
      const v = { myDog: new MyValueExtension(12n) };
      const schema = z.object({
        myDog: z
          .bigint()
          .or(z.string())
          .transform((v) => new MyValueExtension(BigInt(v))),
      });
      const encoded = binary.JSON_CODEC.encode(v);
      const decoded = binary.JSON_CODEC.decode(encoded, schema);
      expect(decoded).toEqual({ myDog: new MyValueExtension(12n) });
      expect(decoded.myDog).toBeInstanceOf(MyValueExtension);
    });
  });
});

describe("isCrudeValueExtension", () => {
  it("should return true for an object whose value has the given type", () => {
    expect(isCrudeValueExtension({ value: 12n }, "bigint")).toBe(true);
    expect(isCrudeValueExtension({ value: 12 }, "number")).toBe(true);
    expect(isCrudeValueExtension({ value: "int32" }, "string")).toBe(true);
    expect(isCrudeValueExtension(TimeSpan.SECOND, "bigint")).toBe(true);
  });

  it("should return false for an object whose value has another type", () => {
    expect(isCrudeValueExtension({ value: 12 }, "bigint")).toBe(false);
    expect(isCrudeValueExtension({ value: "12" }, "number")).toBe(false);
    expect(isCrudeValueExtension({ value: null }, "string")).toBe(false);
  });

  it("should return false for a value that is not an object with a value", () => {
    expect(isCrudeValueExtension(12n, "bigint")).toBe(false);
    expect(isCrudeValueExtension(null, "bigint")).toBe(false);
    expect(isCrudeValueExtension({}, "bigint")).toBe(false);
  });
});

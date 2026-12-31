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
import { zod } from "@/zod";

describe("length", () => {
  describe("minLength", () => {
    const schema = z.string().check(zod.minLength(4));

    it.each([
      ["ASCII letters", "abcd"],
      ["accented letters", "éééé"],
      ["emoji", "😀😀😀😀"],
    ])("should accept %s at the minimum", (_, value) => {
      expect(schema.parse(value)).toEqual(value);
    });

    it.each([
      ["ASCII letters", "abc"],
      ["accented letters", "ééé"],
      ["emoji", "😀😀😀"],
    ])("should reject %s below the minimum", (_, value) => {
      const result = schema.safeParse(value);
      expect(result.error?.issues[0]?.message).toEqual(
        "must be at least 4 characters long",
      );
    });
  });

  describe("maxLength", () => {
    const schema = z.string().check(zod.maxLength(4));

    it.each([
      ["ASCII letters", "abcd"],
      ["accented letters", "éééé"],
      ["emoji", "😀😀😀😀"],
    ])("should accept %s at the maximum", (_, value) => {
      expect(schema.parse(value)).toEqual(value);
    });

    it.each([
      ["ASCII letters", "abcde"],
      ["accented letters", "ééééé"],
      ["emoji", "😀😀😀😀😀"],
      ["a family emoji, which is five code points", "👨‍👩‍👧"],
    ])("should reject %s above the maximum", (_, value) => {
      const result = schema.safeParse(value);
      expect(result.error?.issues[0]?.message).toEqual(
        "must be at most 4 characters long",
      );
    });

    it("should stay chainable with string methods and a default", () => {
      const chained = z.string().check(zod.maxLength(4)).regex(/^a/).default("abc");
      expect(chained.parse(undefined)).toEqual("abc");
      expect(chained.safeParse("abcde").success).toBe(false);
      expect(chained.safeParse("bcd").success).toBe(false);
    });
  });

  describe("when", () => {
    it("should skip the check when it returns false", () => {
      const schema = z.string().check(zod.minLength(4, { when: zod.filled }));
      expect(schema.parse("")).toEqual("");
    });

    it.each([
      ["minLength", zod.minLength(4, { when: zod.filled })],
      ["maxLength", zod.maxLength(1, { when: zod.filled })],
      ["maxUTF8Bytes", zod.maxUTF8Bytes(1, { when: zod.filled })],
    ])("should run %s when it returns true", (_, check) => {
      expect(z.string().check(check).safeParse("éé").success).toBe(false);
    });
  });

  describe("label", () => {
    it.each([
      [
        "minLength",
        z.string().check(zod.minLength(4, { label: "Name" })),
        "ab",
        "Name must be at least 4 characters long",
      ],
      [
        "maxLength",
        z.string().check(zod.maxLength(1, { label: "Name" })),
        "ab",
        "Name must be at most 1 characters long",
      ],
      [
        "minBytes",
        binary.bytesZ.check(zod.minBytes(1, { label: "Sync" })),
        "",
        "Sync must be at least 1 bytes long",
      ],
      [
        "maxBytes",
        binary.bytesZ.check(zod.maxBytes(1, { label: "Sync" })),
        "AQI=",
        "Sync must be at most 1 bytes long",
      ],
      [
        "maxUTF8Bytes",
        z.string().check(zod.maxUTF8Bytes(2, { label: "Node" })),
        "abc",
        "Node must be at most 2 bytes long",
      ],
    ])("should name the field in the message of %s", (_, schema, value, message) => {
      expect(schema.safeParse(value).error?.issues[0]?.message).toEqual(message);
    });
  });

  // Each text decodes to fewer bytes than it has characters, so a bound that counted
  // the text would give the wrong result.
  describe("minBytes", () => {
    const schema = binary.bytesZ.check(zod.minBytes(3));

    it("should accept bytes at the minimum", () => {
      expect(schema.parse("AQID")).toEqual(new Uint8Array([1, 2, 3]));
    });

    it("should reject bytes below the minimum", () => {
      const result = schema.safeParse("AQI=");
      expect(result.error?.issues[0]?.message).toEqual("must be at least 3 bytes long");
    });
  });

  describe("maxBytes", () => {
    const schema = binary.bytesZ.check(zod.maxBytes(3));

    it("should accept bytes at the maximum", () => {
      expect(schema.parse("AQID")).toEqual(new Uint8Array([1, 2, 3]));
    });

    it("should reject bytes above the maximum", () => {
      const result = schema.safeParse("AQIDBA==");
      expect(result.error?.issues[0]?.message).toEqual("must be at most 3 bytes long");
    });
  });

  describe("maxUTF8Bytes", () => {
    const schema = z.string().check(zod.maxUTF8Bytes(4));

    it.each(["abcd", "éé", "😀"])("should accept %s, which is 4 bytes", (value) => {
      expect(schema.parse(value)).toEqual(value);
    });

    it.each(["abcde", "ééé"])("should reject %s, which is over 4 bytes", (value) => {
      const result = schema.safeParse(value);
      expect(result.error?.issues[0]?.message).toEqual("must be at most 4 bytes long");
    });
  });
});

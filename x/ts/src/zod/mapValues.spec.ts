// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it, vi } from "vitest";
import * as z from "zod";

import { zod } from "@/zod";

const linkZ = z.uint32();

// Takes out the link 1, and turns the link 2 into 20.
const mapLinks: zod.ValueMapper = (schema, value) => {
  if (schema !== linkZ) return value;
  if (value === 1) return undefined;
  return value === 2 ? 20 : value;
};

describe("mapValues", () => {
  interface Spec {
    name: string;
    schema: z.ZodType;
    value: unknown;
    expected: unknown;
  }

  const SPECS: Spec[] = [
    {
      name: "a field of an object",
      schema: z.object({ link: linkZ, size: z.uint32() }),
      value: { link: 2, size: 2 },
      expected: { link: 20, size: 2 },
    },
    {
      name: "an optional field that it takes out",
      schema: z.object({ link: linkZ.optional(), size: z.uint32() }),
      value: { link: 1, size: 1 },
      expected: { size: 1 },
    },
    {
      name: "a field with a default that it takes out",
      schema: z.object({ link: linkZ.default(0), size: z.uint32() }),
      value: { link: 1, size: 1 },
      expected: { size: 1 },
    },
    {
      name: "a list entry that it takes out",
      schema: linkZ.array(),
      value: [3, 1, 2],
      expected: [3, 20],
    },
    {
      name: "a list entry that needs the field that it takes out",
      schema: z.object({ entries: z.object({ link: linkZ }).array() }),
      value: { entries: [{ link: 1 }, { link: 3 }] },
      expected: { entries: [{ link: 3 }] },
    },
    {
      name: "a record entry that it takes out",
      schema: z.record(z.string(), linkZ),
      value: { a: 1, b: 2 },
      expected: { b: 20 },
    },
    {
      name: "a tuple",
      schema: z.tuple([z.uint32(), linkZ]),
      value: [2, 2],
      expected: [2, 20],
    },
    {
      name: "both sides of an intersection",
      schema: z.object({ a: linkZ }).and(z.object({ b: linkZ.optional() })),
      value: { a: 2, b: 1 },
      expected: { a: 20 },
    },
    {
      name: "a lazy schema",
      schema: z.lazy(() => z.object({ link: linkZ })),
      value: { link: 2 },
      expected: { link: 20 },
    },
    {
      name: "a field after a transform",
      schema: z.object({ link: zod.nullToUndefined(linkZ) }),
      value: { link: 1 },
      expected: {},
    },
    {
      name: "a field that the schema does not know",
      schema: z.object({ size: z.uint32() }),
      value: { size: 2, link: 1 },
      expected: { size: 2, link: 1 },
    },
  ];

  it.each(SPECS)("should map $name", ({ schema, value, expected }) => {
    const before = structuredClone(value);
    expect(zod.mapValues(schema, value, mapLinks)).toStrictEqual(expected);
    expect(value).toStrictEqual(before);
  });

  it("should return undefined when the value itself goes", () => {
    const schema = z.object({ link: linkZ });
    expect(zod.mapValues(schema, { link: 1 }, mapLinks)).toBeUndefined();
  });

  it("should return the same value when nothing changes", () => {
    const schema = z.object({ links: linkZ.array() });
    const value = { links: [3, 4] };
    expect(zod.mapValues(schema, value, mapLinks)).toBe(value);
  });

  it("should keep the parts that do not change", () => {
    const itemZ = z.object({ links: linkZ.array() });
    const value = { a: { links: [2] }, b: { links: [3] } };
    const mapped = zod.mapValues(z.object({ a: itemZ, b: itemZ }), value, mapLinks);
    expect(mapped).toEqual({ a: { links: [20] }, b: { links: [3] } });
    expect(mapped?.b).toBe(value.b);
  });

  it("should not go into a value that it replaced", () => {
    const outerZ = z.object({ link: linkZ });
    const next = { link: 1 };
    const mapped = zod.mapValues(
      z.object({ outer: outerZ }),
      { outer: { link: 3 } },
      (schema, value) => (schema === outerZ ? next : mapLinks(schema, value)),
    );
    expect(mapped?.outer).toBe(next);
  });

  describe("unions", () => {
    const channelZ = z.object({ type: z.literal("channel"), key: linkZ });
    const fixedZ = z.object({ type: z.literal("fixed"), key: z.uint32() });

    it("should use only the option that the discriminator picks", () => {
      const schema = z.discriminatedUnion("type", [channelZ, fixedZ]).array();
      const value = [
        { type: "fixed", key: 1 },
        { type: "channel", key: 1 },
        { type: "channel", key: 2 },
      ] as z.infer<typeof schema>;
      expect(zod.mapValues(schema, value, mapLinks)).toEqual([
        { type: "fixed", key: 1 },
        { type: "channel", key: 20 },
      ]);
    });

    it("should use only the first option that reads the value", () => {
      const schema = z.union([z.object({ size: z.uint32() }), linkZ]).array();
      const value = [{ size: 1 }, 1, 2];
      expect(zod.mapValues(schema, value, mapLinks)).toEqual([{ size: 1 }, 20]);
    });

    it("should leave a value that no option reads", () => {
      const schema = z.discriminatedUnion("type", [channelZ, fixedZ]);
      const value = { type: "other", key: 1 };
      expect(zod.mapValues<unknown>(schema, value, mapLinks)).toBe(value);
    });
  });

  it("should give a schema only the values that are not null", () => {
    const map = vi.fn<zod.ValueMapper>((_, value) => value);
    zod.mapValues(linkZ.nullish(), null, map);
    expect(map).not.toHaveBeenCalled();
  });
});

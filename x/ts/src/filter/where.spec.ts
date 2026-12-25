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

import { compare } from "@/compare";
import { filter } from "@/filter";

interface Thing {
  key: string;
  name: string;
  serial?: string;
  span: { start: number };
}

interface Where {
  and?: Where[];
  or?: Where[];
  not?: Where;
  key?: filter.Set<z.ZodString>;
  name?: filter.String;
  serial?: filter.String;
  long?: boolean;
}

const thing: Thing = { key: "b", name: "Pump", span: { start: 3 } };

const bare = filter.createMatcher<Thing, Where, "key" | "name" | "serial">({
  key: filter.matchesSet,
  name: filter.matchesString,
  serial: filter.matchesString,
});

const typed = filter.createMatcher<Thing, Where, "name", "long">({
  name: filter.matchesString,
});

const long: filter.Lines<Thing, Where, "long"> = {
  long: (record, value) => record.name.length > 3 === value,
};

const unchecked: filter.Lines<Thing, Where, "long"> = { long: null };

const whereZ: z.ZodType<Where> = filter.whereZ(
  { key: filter.setZ(z.string()).optional() },
  () => whereZ,
);

describe("where", () => {
  describe("createMatcher", () => {
    it("should match every record with an absent where", () => {
      expect(bare.matches({}, thing)).toBe(true);
    });

    it("should check each bare line against the field of the same name", () => {
      expect(bare.matches({}, thing, { key: { eq: "b" } })).toBe(true);
      expect(bare.matches({}, thing, { key: { eq: "c" } })).toBe(false);
      expect(bare.matches({}, thing, { name: { startsWith: "Pu" } })).toBe(true);
    });

    it("should match no operator against an absent field", () => {
      expect(bare.matches({}, thing, { serial: { contains: "" } })).toBe(false);
      expect(
        bare.matches({}, { ...thing, serial: "A1" }, { serial: { eq: "A1" } }),
      ).toBe(true);
    });

    it("should walk and, or, and not", () => {
      const yes: Where = { key: { eq: "b" } };
      const no: Where = { key: { eq: "c" } };
      expect(bare.matches({}, thing, { and: [yes, yes] })).toBe(true);
      expect(bare.matches({}, thing, { and: [yes, no] })).toBe(false);
      expect(bare.matches({}, thing, { or: [no, yes] })).toBe(true);
      expect(bare.matches({}, thing, { or: [no, no] })).toBe(false);
      expect(bare.matches({}, thing, { not: no })).toBe(true);
      expect(bare.matches({}, thing, { not: yes })).toBe(false);
    });

    it("should check a typed line with its entry in lines", () => {
      expect(typed.matches(long, thing, { long: true })).toBe(true);
      expect(typed.matches(long, thing, { long: false })).toBe(false);
    });

    it("should throw on a typed line whose entry in lines is null", () => {
      expect(() => typed.matches(unchecked, thing, { long: true })).toThrow(
        "only the Core can check long",
      );
    });

    it("should report no absent where as server-computed", () => {
      expect(bare.serverComputed({})).toBe(false);
    });

    it("should report a bare line with a regex as server-computed", () => {
      expect(bare.serverComputed({}, { name: { regex: "^P" } })).toBe(true);
      expect(bare.serverComputed({}, { name: { eq: "Pump" } })).toBe(false);
    });

    it("should report a typed line whose entry in lines is null", () => {
      expect(typed.serverComputed(unchecked, { long: true })).toBe(true);
      expect(typed.serverComputed(long, { long: true })).toBe(false);
    });

    it("should report a nested server-computed where", () => {
      const regex: Where = { name: { regex: "^P" } };
      expect(bare.serverComputed({}, { and: [regex] })).toBe(true);
      expect(bare.serverComputed({}, { or: [regex] })).toBe(true);
      expect(bare.serverComputed({}, { not: regex })).toBe(true);
    });
  });

  describe("createOrderer", () => {
    interface Cursor {
      key: string;
      name?: string;
      spanStart?: number;
    }
    const orderer = filter.createOrderer(
      (record: Thing): Cursor => ({ key: record.key }),
      compare.codePoints,
      {
        name: filter.orderBy(
          (record: Thing): Cursor => ({ key: record.key, name: record.name }),
          (cursor: Cursor) => cursor.name,
          compare.text,
        ),
        span_start: filter.orderBy(
          (record: Thing): Cursor => ({
            key: record.key,
            spanStart: record.span.start,
          }),
          (cursor: Cursor) => cursor.spanStart,
          (a: number, b: number) => a - b,
        ),
      },
    );

    const tied = filter.createOrderer(
      (record: Thing): Cursor => ({ key: record.key }),
      compare.codePoints,
      {
        span_start_name: filter.orderBy(
          (record: Thing): Cursor => ({
            key: record.key,
            spanStart: record.span.start,
            name: record.name,
          }),
          (cursor: Cursor) => cursor.spanStart,
          compare.numbers,
          {
            field: "name",
            value: (cursor: Cursor) => cursor.name,
            compare: compare.text,
          },
        ),
      },
    );

    it("should find a position in storage order without an order", () => {
      expect(orderer.cursor(thing)).toEqual({ key: "b" });
    });

    it("should find a position in an order", () => {
      expect(orderer.cursor(thing, { field: "name" })).toEqual({
        key: "b",
        name: "Pump",
      });
      expect(orderer.cursor(thing, { field: "span_start" })).toEqual({
        key: "b",
        spanStart: 3,
      });
    });

    it("should compare by key without an order", () => {
      expect(orderer.compareCursors({ key: "a" }, { key: "b" })).toBeLessThan(0);
    });

    it("should compare by the order's value, then by key", () => {
      const order = { field: "name" } as const;
      const a = { key: "b", name: "a" };
      const b = { key: "a", name: "B" };
      expect(orderer.compareCursors(a, b, order)).toBeLessThan(0);
      expect(
        orderer.compareCursors({ key: "a", name: "x" }, { key: "b", name: "x" }, order),
      ).toBeLessThan(0);
    });

    it("should break a tie by a second value, then by key", () => {
      const order = { field: "span_start_name" } as const;
      const at = (key: string, spanStart: number, name: string): Cursor => ({
        key,
        spanStart,
        name,
      });
      const positions = [at("a", 2, "a"), at("c", 1, "b"), at("b", 1, "B")];
      const sorted = [at("b", 1, "B"), at("c", 1, "b"), at("a", 2, "a")];
      expect([...positions].sort((a, b) => tied.compareCursors(a, b, order))).toEqual(
        sorted,
      );
      expect(
        [...positions].sort((a, b) =>
          tied.compareCursors(a, b, { ...order, descending: true }),
        ),
      ).toEqual(sorted.reverse());
      expect(() =>
        tied.compareCursors({ key: "a", spanStart: 1 }, at("b", 1, "b"), order),
      ).toThrow("a cursor has no name");
    });

    it("should reverse a descending order", () => {
      expect(
        orderer.compareCursors(
          { key: "a", spanStart: 1 },
          { key: "b", spanStart: 2 },
          { field: "span_start", descending: true },
        ),
      ).toBeGreaterThan(0);
    });

    it("should throw on a cursor with no value for the order", () => {
      expect(() =>
        orderer.compareCursors({ key: "a" }, { key: "b" }, { field: "span_start" }),
      ).toThrow("a cursor has no span_start");
    });
  });

  describe("whereZ", () => {
    it("should read lines at any depth", () => {
      expect(whereZ.parse({ not: { or: [{ key: { eq: "a" } }] } })).toEqual({
        not: { or: [{ key: { eq: "a" } }] },
      });
    });

    it("should read a null and or or as absent", () => {
      expect(whereZ.parse({ and: null, or: null })).toEqual({});
    });

    it("should reject an unknown line", () => {
      expect(() => whereZ.parse({ height: { eq: "a" } })).toThrow();
    });
  });

  describe("whereInputZ and treeInputShape", () => {
    const inputs = { key: filter.setInputZ(z.string()).exactOptional() };
    type WhereInput = filter.Input<typeof inputs> & {
      and?: WhereInput[];
      or?: WhereInput[];
      not?: WhereInput;
    };
    const whereInputZ: z.ZodType<
      Pick<Where, "and" | "or" | "not" | "key">,
      WhereInput
    > = filter.whereInputZ(inputs, () => whereInputZ);

    it("should read a value in place of an operator at any depth", () => {
      expect(
        whereInputZ.parse({ not: { or: [{ key: "a" }, { key: ["b"] }] } }),
      ).toEqual({
        not: { or: [{ key: { eq: "a" } }, { key: { in: ["b"] } }] },
      });
    });

    it("should reject a field the inputs do not hold", () => {
      expect(() => whereInputZ.parse({ name: "a" })).toThrow();
    });

    it("should read and, or, and not beside other fields", () => {
      const fieldsZ = z.strictObject({
        ...filter.treeInputShape(whereInputZ),
        ...inputs,
        limit: z.number().exactOptional(),
      });
      expect(fieldsZ.parse({ key: "a", and: [{ key: "b" }], limit: 2 })).toEqual({
        key: { eq: "a" },
        and: [{ key: { eq: "b" } }],
        limit: 2,
      });
    });
  });

  describe("shortcutZ", () => {
    const shortcutZ = filter.shortcutZ(z.uuid());
    const key = "6ba7b810-9dad-11d1-80b4-00c04fd430c8";

    it("should read a key", () => {
      expect(shortcutZ.parse(key)).toEqual({ where: { key: { eq: key } } });
    });

    it("should read a name", () => {
      expect(shortcutZ.parse("Pump")).toEqual({ where: { name: { eq: "Pump" } } });
    });

    it("should read a list of keys", () => {
      expect(shortcutZ.parse([key])).toEqual({ where: { key: { in: [key] } } });
    });

    it("should read a list as names unless every member is a key", () => {
      expect(shortcutZ.parse([key, "Pump"])).toEqual({
        where: { name: { in: [key, "Pump"] } },
      });
    });
  });
});

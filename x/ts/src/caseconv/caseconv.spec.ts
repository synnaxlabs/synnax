// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { readdirSync, readFileSync } from "node:fs";

import { describe, expect, it } from "vitest";
import * as z from "zod";

import { caseconv } from "@/caseconv";
import { record } from "@/record";
import { zod } from "@/zod";

// Recursive record type for accessing case-converted results in tests.
// Case conversion changes key names, so we can't use the original type.
type R = Record<string, any>;

/** A defaulted array whose elements hold a field that keeps the case of its keys. */
const PRESERVED_SCHEMA = z.object({
  items: z
    .object({
      name: z.string(),
      data: caseconv.preserveCase(z.record(z.string(), z.unknown())),
    })
    .array()
    .default(() => []),
});

const PRESERVED_INPUT = {
  items: [
    {
      name: "test",
      data: {
        camelCaseKey: "value1",
        PascalCaseKey: "value2",
        snake_case_key: "value3",
      },
    },
  ],
};

describe("caseconv", () => {
  describe("snakeToCamel", () => {
    describe("strings", () => {
      const SPECS: [string, string][] = [
        ["foo_bar", "fooBar"],
        ["foo_bar_baz", "fooBarBaz"],
        ["foo", "foo"],
        ["fooBar", "fooBar"],
        ["fooBarBaz", "fooBarBaz"],
        ["NS=1;ID=5", "NS=1;ID=5"],
        ["foo-bar", "foo-bar"],
        ["FooBar", "fooBar"],
        ["foo.bar", "foo.bar"],
        ["foo_bar_baz.qux", "fooBarBaz.qux"],
        ["node_id", "nodeID"],
        ["node_ids", "nodeIDs"],
        ["foo_x_id", "fooXID"],
        ["ch_1_id", "ch_1ID"],
        ["id", "id"],
        ["ids", "ids"],
        ["_id", "id"],
        ["user_grid", "userGrid"],
        ["foo_idle", "fooIdle"],
        ["node_id_map", "nodeIdMap"],
        ["nodeID", "nodeID"],
      ];
      SPECS.forEach(([input, expected]) => {
        it(`should convert ${input} to ${expected}`, () => {
          expect(caseconv.snakeToCamelKey(input)).toBe(expected);
        });
      });
    });
    describe("objects", () => {
      const SPECS: [unknown, unknown][] = [
        [{ foo_bar: 1 }, { fooBar: 1 }],
        [{ foo_bar_baz: 1 }, { fooBarBaz: 1 }],
        [{ foo: 1 }, { foo: 1 }],
        [{ fooBar: 1 }, { fooBar: 1 }],
        [{ fooBarBaz: 1 }, { fooBarBaz: 1 }],
        [
          { NS: 1, ID: 5 },
          { NS: 1, ID: 5 },
        ],
        [{ "foo-bar": 1 }, { "foo-bar": 1 }],
        [{ foo_bar: { baz_qux: 1 } }, { fooBar: { bazQux: 1 } }],
        [[{ foo_bar: 1 }], [{ fooBar: 1 }]],
        [
          [{ foo_bar: 1 }, { baz_qux: 2 }],
          [{ fooBar: 1 }, { bazQux: 2 }],
        ],
        [
          { channel_key: "test", time_stamp: 123, value: [1, 2, 3] },
          { channelKey: "test", timeStamp: 123, value: [1, 2, 3] },
        ],
      ];
      SPECS.forEach(([input, expected], i) => {
        it(`should convert object ${i}`, () => {
          expect(caseconv.snakeToCamel(input)).toEqual(expected);
        });
      });
    });
  });
  describe("camelToSnake", () => {
    it("should invert snakeToCamel for every snake_case schema name", () => {
      const root = new URL("../../../../schemas/", import.meta.url);
      const names = new Set(
        readdirSync(root, { recursive: true, encoding: "utf8" })
          .filter((path) => path.endsWith(".oracle"))
          .flatMap((path) =>
            Array.from(
              readFileSync(new URL(path, root), "utf8").matchAll(
                /^\s+([a-z][a-z\d_]*)\b/gm,
              ),
              ([, name = ""]) => name,
            ),
          ),
      );
      expect(names).toContain("node_id");
      const changed = [...names].filter(
        (name) => caseconv.camelToSnakeKey(caseconv.snakeToCamelKey(name)) !== name,
      );
      expect(changed).toEqual([]);
    });

    describe("strings", () => {
      const SPECS: [string, string][] = [
        ["fooBar", "foo_bar"],
        ["fooBarBaz", "foo_bar_baz"],
        ["foo", "foo"],
        ["foo_bar", "foo_bar"],
        ["foo_bar_baz", "foo_bar_baz"],
        ["NS=1;ID=5", "NS=1;ID=5"],
        ["foo-bar", "foo-bar"],
        ["foo.bar", "foo.bar"],
        ["fooBarBaz.qux", "foo_bar_baz.qux"],
        ["setXChannel", "set_x_channel"],
        ["fooXBar", "foo_x_bar"],
        ["fooXY", "foo_x_y"],
        ["setXYChannel", "set_x_y_channel"],
        ["nodeID", "node_id"],
        ["nodeIDs", "node_ids"],
        ["fooXID", "foo_x_id"],
        ["ch1ID", "ch1_id"],
        ["id", "id"],
        ["ID", "ID"],
        ["userGrid", "user_grid"],
        ["fooIdle", "foo_idle"],
        ["nodeIdMap", "node_id_map"],
        ["fooID.bar", "foo_i_d.bar"],
        ["node_id", "node_id"],
      ];
      SPECS.forEach(([input, expected]) => {
        it(`should convert ${input} to ${expected}`, () => {
          expect(caseconv.camelToSnakeKey(input)).toBe(expected);
        });
      });
      it("should invert snakeToCamel for single-letter segments", () => {
        for (const snake of ["set_x_channel", "foo_x_y", "set_x_y_channel"])
          expect(caseconv.camelToSnakeKey(caseconv.snakeToCamelKey(snake))).toBe(snake);
      });
    });
    describe("objects", () => {
      const SPECS: [unknown, unknown][] = [
        [{ fooBar: 1 }, { foo_bar: 1 }],
        [{ fooBarBaz: 1 }, { foo_bar_baz: 1 }],
        [{ foo: 1 }, { foo: 1 }],
        [{ foo_bar: 1 }, { foo_bar: 1 }],
        [{ foo_bar_baz: 1 }, { foo_bar_baz: 1 }],
        [
          { NS: 1, ID: 5 },
          { NS: 1, ID: 5 },
        ],
        [{ "foo-bar": 1 }, { "foo-bar": 1 }],
        [{ fooBar: { bazQux: 1 } }, { foo_bar: { baz_qux: 1 } }],
        [[{ fooBar: 1 }], [{ foo_bar: 1 }]],
        [
          [{ fooBar: 1 }, { bazQux: 2 }],
          [{ foo_bar: 1 }, { baz_qux: 2 }],
        ],
        [
          { channelKey: "test", timeStamp: 123, value: [1, 2, 3] },
          { channel_key: "test", time_stamp: 123, value: [1, 2, 3] },
        ],
      ];
      SPECS.forEach(([input, expected], i) => {
        it(`should convert object ${i}`, () => {
          expect(caseconv.camelToSnake(input)).toEqual(expected);
        });
      });
    });
  });
  describe("string values", () => {
    it("Should leave a string value as it is", () => {
      expect(caseconv.snakeToCamel("foo_bar")).toBe("foo_bar");
      expect(caseconv.camelToSnake("fooBar")).toBe("fooBar");
    });
    it("Should leave the strings of an array as they are", () => {
      expect(caseconv.snakeToCamel(["foo_bar", { baz_qux: "a_b" }])).toEqual([
        "foo_bar",
        { bazQux: "a_b" },
      ]);
      expect(caseconv.camelToSnake(["fooBar", ["bazQux"]])).toEqual([
        "fooBar",
        ["bazQux"],
      ]);
    });
  });
  describe("inherited key names", () => {
    const schema = z.object({ sampleRate: z.number() });

    it("should convert keys that name Object.prototype members", () => {
      const input = { sample_rate: 1, constructor: 2, to_string: 3, value_of: 4 };
      expect(caseconv.snakeToCamel(input, { schema })).toEqual({
        sampleRate: 1,
        constructor: 2,
        toString: 3,
        valueOf: 4,
      });
    });

    it("should convert a path segment that names an Object.prototype member", () => {
      const { path } = caseconv.snakeToCamelPath(["has_own_property", "inner_key"], {
        schema,
      });
      expect(path).toEqual(["hasOwnProperty", "innerKey"]);
    });
  });

  describe("preserveKeys", () => {
    const configZ = z.object({
      variant: z.string(),
      backgroundColor: z.string().optional(),
      strokeWidth: z.number().optional(),
    });

    it("should keep record keys but convert value keys on snakeToCamel", () => {
      const schema = z.object({
        configs: caseconv.preserveKeys(z.record(z.string(), configZ)),
      });
      const input = {
        configs: {
          node_a1: { variant: "box", background_color: "#fff", stroke_width: 2 },
        },
      };
      const result = caseconv.snakeToCamel(input, { schema }) as R;
      const configs = result.configs as Record<string, R>;
      expect(configs).toEqual({
        node_a1: { variant: "box", backgroundColor: "#fff", strokeWidth: 2 },
      });
    });

    it("should keep record keys but convert value keys on camelToSnake", () => {
      const schema = z.object({
        configs: caseconv.preserveKeys(z.record(z.string(), configZ)),
      });
      const input = {
        configs: {
          nodeA1: { variant: "box", backgroundColor: "#fff", strokeWidth: 2 },
        },
      };
      const result = caseconv.camelToSnake(input, { schema }) as R;
      const configs = result.configs as Record<string, R>;
      expect(configs).toEqual({
        nodeA1: { variant: "box", background_color: "#fff", stroke_width: 2 },
      });
    });

    it("should convert nested arrays inside record values", () => {
      const valueZ = z.object({
        segments: z.array(z.object({ direction: z.string() })),
        textColor: z.string().optional(),
      });
      const schema = z.object({
        configs: caseconv.preserveKeys(z.record(z.string(), valueZ)),
      });
      const input = {
        configs: {
          edge_b2: { segments: [{ direction: "x" }], text_color: "#000" },
        },
      };
      const result = caseconv.snakeToCamel(input, { schema }) as R;
      const configs = result.configs as Record<string, R>;
      expect(configs).toEqual({
        edge_b2: { segments: [{ direction: "x" }], textColor: "#000" },
      });
    });
  });

  describe("preserveKeys traversal", () => {
    const configZ = z.object({ strokeWidth: z.number().optional() });

    it("should resolve the value schema through optional wrappers", () => {
      const schema = z.object({
        configs: caseconv.preserveKeys(z.record(z.string(), configZ).optional()),
      });
      const input = { configs: { node_a1: { stroke_width: 2 } } };
      const result = caseconv.snakeToCamel(input, { schema }) as R;
      const configs = result.configs as Record<string, R>;
      expect(configs.node_a1?.strokeWidth).toBe(2);
    });

    it("should resolve the value schema through pipes", () => {
      const schema = z.object({
        configs: caseconv.preserveKeys(
          z.record(z.string(), configZ).transform((v) => v),
        ),
      });
      const input = { configs: { node_a1: { stroke_width: 2 } } };
      const result = caseconv.snakeToCamel(input, { schema }) as R;
      const configs = result.configs as Record<string, R>;
      expect(configs.node_a1?.strokeWidth).toBe(2);
    });

    it("should resolve the value schema through unions, skipping non-records", () => {
      const schema = z.object({
        configs: caseconv.preserveKeys(
          z.union([z.null(), z.record(z.string(), configZ)]),
        ),
      });
      const input = { configs: { node_a1: { stroke_width: 2 } } };
      const result = caseconv.snakeToCamel(input, { schema }) as R;
      const configs = result.configs as Record<string, R>;
      expect(configs.node_a1?.strokeWidth).toBe(2);
    });

    it("should preserve keys with primitive record values", () => {
      const schema = z.object({
        configs: caseconv.preserveKeys(z.record(z.string(), z.number())),
      });
      const input = { configs: { node_a1: 5 } };
      const result = caseconv.snakeToCamel(input, { schema }) as R;
      expect((result.configs as Record<string, number>).node_a1).toBe(5);
    });

    it("should preserve keys when no value schema is resolvable", () => {
      const schema = z.object({
        configs: caseconv.preserveKeys(z.unknown()),
      });
      const input = { configs: { node_a1: { stroke_width: 2 } } };
      const result = caseconv.snakeToCamel(input, { schema }) as R;
      const configs = result.configs as Record<string, R>;
      expect(Object.keys(configs)).toEqual(["node_a1"]);
    });
  });

  describe("arrays in arrays", () => {
    const pairZ = caseconv.encodeWith(
      z.tuple([z.number(), z.number()]),
      ([a, b]) => `${a}:${b}`,
    );
    const cellZ = z.object({
      data: caseconv.preserveCase(z.record(z.string(), z.number())),
    });

    it("should keep the schema of an array in an array of a field", () => {
      const schema = z.object({ grid: z.array(z.array(cellZ)) });
      expect(
        caseconv.camelToSnake({ grid: [[{ data: { myKey: 1 } }]] }, { schema }),
      ).toEqual({ grid: [[{ data: { myKey: 1 } }]] });
      expect(
        caseconv.snakeToCamel({ grid: [[{ data: { my_key: 1 } }]] }, { schema }),
      ).toEqual({ grid: [[{ data: { my_key: 1 } }]] });
    });

    it("should encode marked values in an array in an array of a field", () => {
      const schema = z.object({ pairGrid: z.array(z.array(pairZ)) });
      expect(caseconv.camelToSnake({ pairGrid: [[[1, 2]]] }, { schema })).toEqual({
        pair_grid: [["1:2"]],
      });
    });

    it("should encode marked values in the arrays of a record with kept keys", () => {
      const schema = z.object({
        pairs: caseconv.preserveKeys(z.record(z.string(), z.array(pairZ))),
      });
      expect(
        caseconv.camelToSnake({ pairs: { someKey: [[1, 2]] } }, { schema }),
      ).toEqual({ pairs: { someKey: ["1:2"] } });
    });

    describe("decoding", () => {
      const decodablePairZ = caseconv.encodeWith(
        z
          .union([z.tuple([z.number(), z.number()]), z.string()])
          .transform((v) => (typeof v === "string" ? v.split(":").map(Number) : v)),
        ([a, b]) => `${a}:${b}`,
      );

      it("should decode marked values in an array in an array of a field", () => {
        const schema = z.object({ pairGrid: z.array(z.array(decodablePairZ)) });
        expect(caseconv.snakeToCamel({ pair_grid: [["1:2"]] }, { schema })).toEqual({
          pairGrid: [[[1, 2]]],
        });
      });

      it("should decode marked values in the arrays of a record with kept keys", () => {
        const schema = z.object({
          pairs: caseconv.preserveKeys(z.record(z.string(), z.array(decodablePairZ))),
        });
        expect(
          caseconv.snakeToCamel({ pairs: { some_key: ["1:2"] } }, { schema }),
        ).toEqual({ pairs: { some_key: [[1, 2]] } });
      });
    });

    it("should convert the objects in arrays in a record with kept keys", () => {
      const schema = z.object({
        grids: caseconv.preserveKeys(
          z.record(z.string(), z.array(z.array(z.object({ fooBar: z.number() })))),
        ),
      });
      expect(
        caseconv.snakeToCamel({ grids: { some_key: [[{ foo_bar: 1 }]] } }, { schema }),
      ).toEqual({ grids: { some_key: [[{ fooBar: 1 }]] } });
    });
  });

  describe("encodeWith", () => {
    const pairZ = caseconv.encodeWith(
      z.tuple([z.number(), z.number()]),
      ([a, b]) => `${a}:${b}`,
    );
    const schema = z.object({
      fieldPair: pairZ,
      optionalPair: pairZ.optional(),
      pairList: z.array(pairZ),
      nested: z.object({ innerPair: pairZ }),
      plain: z.array(z.number()),
      pairs: z.record(z.string(), pairZ),
    });
    const value = {
      fieldPair: [1, 2],
      optionalPair: [3, 4],
      pairList: [[5, 6]],
      nested: { innerPair: [7, 8] },
      plain: [9],
      pairs: { someKey: [10, 11] },
    };

    it("Should encode marked values when converting to snake case", () => {
      expect(caseconv.camelToSnake(value, { schema })).toEqual({
        field_pair: "1:2",
        optional_pair: "3:4",
        pair_list: ["5:6"],
        nested: { inner_pair: "7:8" },
        plain: [9],
        pairs: { some_key: "10:11" },
      });
    });

    it("Should leave marked values as they are when converting to camel case", () => {
      expect(caseconv.snakeToCamel(value, { schema })).toEqual(value);
    });

    it("Should encode a marked value inside zod.nullToUndefined", () => {
      const clearableZ = z.object({ clearablePair: zod.nullToUndefined(pairZ) });
      expect(
        caseconv.camelToSnake({ clearablePair: [1, 2] }, { schema: clearableZ }),
      ).toEqual({ clearable_pair: "1:2" });
    });

    it("Should encode a marked value at the end of a path", () => {
      const { path, convert } = caseconv.camelToSnakePath(["nested", "innerPair"], {
        schema,
      });
      expect(path).toEqual(["nested", "inner_pair"]);
      expect(convert([1, 2])).toEqual("1:2");
    });

    it("Should encode each marked value of a list at the end of a path", () => {
      const { convert } = caseconv.camelToSnakePath(["pairList"], { schema });
      expect(
        convert([
          [1, 2],
          [3, 4],
        ]),
      ).toEqual(["1:2", "3:4"]);
    });

    it("Should encode a marked value at a path into a record", () => {
      const { convert } = caseconv.camelToSnakePath(["pairs", "first"], {
        schema: z.object({ pairs: z.record(z.string(), pairZ) }),
      });
      expect(convert([1, 2])).toEqual("1:2");
    });

    it("Should encode the marked values in the objects of a record", () => {
      const docZ = z.object({
        holders: z.record(z.string(), z.object({ innerPair: pairZ })),
      });
      expect(
        caseconv.camelToSnake(
          { holders: { a: { innerPair: [1, 2] } } },
          { schema: docZ },
        ),
      ).toEqual({ holders: { a: { inner_pair: "1:2" } } });
    });

    it("Should encode the marked values in the arrays of objects of a record", () => {
      const docZ = z.object({
        holders: z.record(z.string(), z.array(z.object({ innerPair: pairZ }))),
      });
      expect(
        caseconv.camelToSnake(
          { holders: { a: [{ innerPair: [1, 2] }] } },
          { schema: docZ },
        ),
      ).toEqual({ holders: { a: [{ inner_pair: "1:2" }] } });
    });

    it("Should decode the marked values in the objects of a record", () => {
      const decodedZ = caseconv.encodeWith(
        z
          .union([z.tuple([z.number(), z.number()]), z.string()])
          .transform((v) => (typeof v === "string" ? v.split(":").map(Number) : v)),
        ([a, b]) => `${a}:${b}`,
      );
      const docZ = z.object({
        holders: z.record(z.string(), z.object({ innerPair: decodedZ })),
      });
      expect(
        caseconv.snakeToCamel(
          { holders: { a: { inner_pair: "1:2" } } },
          { schema: docZ },
        ),
      ).toEqual({ holders: { a: { innerPair: [1, 2] } } });
    });

    it("Should encode the marked values of a lazy record", () => {
      const docZ = z.object({ pairs: z.lazy(() => z.record(z.string(), pairZ)) });
      expect(caseconv.camelToSnake({ pairs: { a: [1, 2] } }, { schema: docZ })).toEqual(
        { pairs: { a: "1:2" } },
      );
    });

    it("Should encode the marked values of a lazy array", () => {
      const docZ = z.object({ pairList: z.lazy(() => z.array(pairZ)) });
      expect(caseconv.camelToSnake({ pairList: [[1, 2]] }, { schema: docZ })).toEqual({
        pair_list: ["1:2"],
      });
    });

    it("Should encode a marked value inside a lazy union option", () => {
      const docZ = z.object({
        shape: z.discriminatedUnion("variant", [
          z.lazy(() => z.object({ variant: z.literal("a"), pairValue: pairZ })),
        ]),
      });
      expect(
        caseconv.camelToSnake(
          { shape: { variant: "a", pairValue: [1, 2] } },
          { schema: docZ },
        ),
      ).toEqual({ shape: { variant: "a", pair_value: "1:2" } });
    });

    describe("decoding", () => {
      const decodablePairZ = caseconv.encodeWith(
        z
          .union([z.tuple([z.number(), z.number()]), z.string()])
          .transform((v) => (typeof v === "string" ? v.split(":").map(Number) : v)),
        ([a, b]) => `${a}:${b}`,
      );
      const docZ = z.object({
        nested: z.object({ innerPair: decodablePairZ }),
        optionalPair: decodablePairZ.optional(),
        pairList: z.array(decodablePairZ),
        pairs: z.record(z.string(), decodablePairZ),
      });

      it("Should decode every marked value of a document", () => {
        expect(
          caseconv.snakeToCamel(
            { nested: { inner_pair: "1:2" }, pair_list: ["3:4"], pairs: { a: "5:6" } },
            { schema: docZ },
          ),
        ).toEqual({
          nested: { innerPair: [1, 2] },
          pairList: [[3, 4]],
          pairs: { a: [5, 6] },
        });
      });

      it("Should leave a rejected marked value for the caller's parse", () => {
        expect(
          caseconv.snakeToCamel(
            { nested: { inner_pair: [1, 2, 3] }, pair_list: [], pairs: {} },
            { schema: docZ },
          ),
        ).toEqual({ nested: { innerPair: [1, 2, 3] }, pairList: [], pairs: {} });
      });

      it("Should throw a parse error for a rejected marked value at a path", () => {
        const { convert } = caseconv.snakeToCamelPath(["nested", "inner_pair"], {
          schema: docZ,
        });
        expect(() => convert([1, 2, 3])).toThrow(zod.ParseError);
      });

      it("Should throw a parse error for a rejected marked value inside a path value", () => {
        const { convert } = caseconv.snakeToCamelPath(["nested"], { schema: docZ });
        expect(() => convert({ inner_pair: [1, 2, 3] })).toThrow(zod.ParseError);
      });

      it("Should pass a null value of an optional field at a path through", () => {
        const { convert } = caseconv.snakeToCamelPath(["optional_pair"], {
          schema: docZ,
        });
        expect(convert(null)).toBeNull();
      });

      it("Should throw a parse error for a null value of a required field", () => {
        const { convert } = caseconv.snakeToCamelPath(["nested", "inner_pair"], {
          schema: docZ,
        });
        expect(() => convert(null)).toThrow(zod.ParseError);
      });

      it("Should decode a marked value inside an object set at a path", () => {
        const { convert } = caseconv.snakeToCamelPath(["nested"], { schema: docZ });
        expect(convert({ inner_pair: "1:2" })).toEqual({ innerPair: [1, 2] });
      });

      it("Should decode each marked value of a list set at a path", () => {
        const { convert } = caseconv.snakeToCamelPath(["pair_list"], { schema: docZ });
        expect(convert(["1:2", "3:4"])).toEqual([
          [1, 2],
          [3, 4],
        ]);
      });
    });

    describe("discriminated unions", () => {
      const pairZ = caseconv.encodeWith(
        z
          .union([z.tuple([z.number(), z.number()]), z.string()])
          .transform((v) => (typeof v === "string" ? v.split(":").map(Number) : v)),
        ([a, b]) => `${a}:${b}`,
      );
      const plainZ = z.object({ variant: z.literal("plain"), fillColor: pairZ });
      const refZ = z.object({
        variant: z.literal("ref"),
        fillColor: z.object({ type: z.string(), value: z.string() }),
      });
      const docZ = z.object({
        config: z.discriminatedUnion("variant", [refZ, z.lazy(() => plainZ)]),
      });
      const ref = { type: "fixed", value: "#ff0000" };

      it("Should decode a field at a path by the option the data selects", () => {
        const { convert } = caseconv.snakeToCamelPath(["config", "fill_color"], {
          schema: docZ,
          data: { config: { variant: "ref" } },
        });
        expect(convert(ref)).toEqual(ref);
      });

      it("Should decode a marked field at a path of the option that marks it", () => {
        const { convert } = caseconv.snakeToCamelPath(["config", "fill_color"], {
          schema: docZ,
          data: { config: { variant: "plain" } },
        });
        expect(convert("1:2")).toEqual([1, 2]);
      });

      it("Should select an option by a discriminator ahead of the data", () => {
        const { convert } = caseconv.snakeToCamelPath(["config", "fill_color"], {
          schema: docZ,
          data: { config: { variant: "plain" } },
          discriminators: [{ path: ["config", "variant"], value: "ref" }],
        });
        expect(convert(ref)).toEqual(ref);
      });

      it("Should match a discriminator path in the case of the input path", () => {
        const nestedZ = z.object({ nodeConfig: docZ.shape.config });
        const { convert } = caseconv.snakeToCamelPath(["node_config", "fill_color"], {
          schema: nestedZ,
          data: { nodeConfig: { variant: "plain" } },
          discriminators: [{ path: ["node_config", "variant"], value: "ref" }],
        });
        expect(convert(ref)).toEqual(ref);
      });

      it("Should select an option by a boolean discriminator", () => {
        const flagZ = z.object({
          config: z.discriminatedUnion("plain", [
            refZ.omit({ variant: true }).extend({ plain: z.literal(false) }),
            plainZ.omit({ variant: true }).extend({ plain: z.literal(true) }),
          ]),
        });
        const { convert } = caseconv.snakeToCamelPath(["config", "fill_color"], {
          schema: flagZ,
          data: { config: { plain: true } },
        });
        expect(convert("1:2")).toEqual([1, 2]);
      });

      it("Should encode only the marked fields of the option an object selects", () => {
        expect(
          caseconv.camelToSnake(
            { config: { variant: "ref", fillColor: { type: "fixed", value: [1, 2] } } },
            { schema: docZ },
          ),
        ).toEqual({
          config: { variant: "ref", fill_color: { type: "fixed", value: [1, 2] } },
        });
        expect(
          caseconv.camelToSnake(
            { config: { variant: "plain", fillColor: [1, 2] } },
            { schema: docZ },
          ),
        ).toEqual({ config: { variant: "plain", fill_color: "1:2" } });
      });
    });

    it("Should decode a marked value at the end of a camel case path", () => {
      const decodablePairZ = caseconv.encodeWith(
        z
          .union([z.tuple([z.number(), z.number()]), z.string()])
          .transform((v) => (typeof v === "string" ? v.split(":").map(Number) : v)),
        ([a, b]) => `${a}:${b}`,
      );
      const { convert } = caseconv.snakeToCamelPath(["nested", "inner_pair"], {
        schema: z.object({ nested: z.object({ innerPair: decodablePairZ }) }),
      });
      expect(convert("1:2")).toEqual([1, 2]);
      expect(convert([3, 4])).toEqual([3, 4]);
    });
  });

  describe("preserveCase", () => {
    it("should resolve a key two union options share to the earlier option", () => {
      const schema = z.union([
        z.object({ channels: caseconv.preserveCase(z.record(z.string(), z.number())) }),
        z.object({
          channels: z.record(z.string(), z.number()),
          sample_rate: z.number(),
        }),
      ]);
      const input = { channels: { my_channel: 1 }, sample_rate: 2 };
      const result = caseconv.snakeToCamel(input, { schema }) as R;
      expect(result.channels).toEqual({ my_channel: 1 });
      expect(result.sampleRate).toBe(2);
    });

    describe("with ZodRecord", () => {
      it("should preserve case for record keys marked with preserveCase", () => {
        const schema = z.object({
          read: z.object({
            index: z.number(),
            channels: caseconv.preserveCase(z.record(z.string(), z.number())),
          }),
        });

        const input = {
          read: {
            index: 0,
            channels: {
              "ns=2;s=Temperature": 123,
              "i=2258": 456,
              holding_register_input: 789,
            },
          },
        };

        const result = caseconv.snakeToCamel(input, { schema }) as R;

        expect(result).toEqual(input);
      });

      it("should preserve case inside the objects of an unmarked record", () => {
        const schema = z.object({
          devices: z.record(
            z.string(),
            z.object({
              channels: caseconv.preserveCase(z.record(z.string(), z.number())),
            }),
          ),
        });
        const input = { devices: { a: { channels: { my_node: 1 } } } };
        const expected = { devices: { a: { channels: { my_node: 1 } } } };
        expect(caseconv.snakeToCamel(input, { schema })).toEqual(expected);
        const { convert } = caseconv.snakeToCamelPath(["devices", "a", "channels"], {
          schema,
        });
        expect(convert({ my_node: 1 })).toEqual({ my_node: 1 });
      });

      it("should not snake-case the keys that the objects of a record preserve", () => {
        const schema = z.object({
          devices: z.record(
            z.string(),
            z.object({
              nodeIds: caseconv.preserveCase(z.record(z.string(), z.number())),
            }),
          ),
        });
        expect(
          caseconv.camelToSnake(
            { devices: { a: { nodeIds: { myNode: 1 } } } },
            { schema },
          ),
        ).toEqual({ devices: { a: { node_ids: { myNode: 1 } } } });
      });

      it("should keep the keys of a preserveKeys record in the objects of a record", () => {
        const schema = z.object({
          devices: z.record(
            z.string(),
            z.object({
              configs: caseconv.preserveKeys(
                z.record(z.string(), z.object({ sampleRate: z.number() })),
              ),
            }),
          ),
        });
        // Each key is one that the conversion would change.
        expect(
          caseconv.snakeToCamel(
            { devices: { a: { configs: { my_node: { sample_rate: 1 } } } } },
            { schema },
          ),
        ).toEqual({ devices: { a: { configs: { my_node: { sampleRate: 1 } } } } });
        expect(
          caseconv.camelToSnake(
            { devices: { a: { configs: { myNode: { sampleRate: 1 } } } } },
            { schema },
          ),
        ).toEqual({ devices: { a: { configs: { myNode: { sample_rate: 1 } } } } });
      });

      it("should preserve case for nested objects in marked records", () => {
        const schema = z.object({
          data: caseconv.preserveCase(
            z.record(z.string(), z.object({ value_name: z.number() })),
          ),
        });

        const input = {
          data: {
            "ns=2;s=Test": { value_name: 42 },
          },
        };

        const result = caseconv.snakeToCamel(input, { schema }) as R;

        expect(result).toEqual(input);
      });
    });

    describe("with ZodObject", () => {
      it("should preserve case for nested properties marked with preserveCase", () => {
        const schema = z.object({
          normalProp: z.string(),
          preservedProp: caseconv.preserveCase(
            z.object({
              nested_key: z.number(),
              another_nested: z.string(),
            }),
          ),
        });

        const input = {
          normal_prop: "test",
          preserved_prop: {
            nested_key: 123,
            another_nested: "value",
          },
        };

        const result = caseconv.snakeToCamel(input, { schema }) as R;

        expect(result.normalProp).toBe("test");
        expect(result.normal_prop).toBeUndefined();
        expect(result.preservedProp.nested_key).toBe(123);
        expect(result.preservedProp.another_nested).toBe("value");
        expect(result.preservedProp.nestedKey).toBeUndefined();
        expect(result.preservedProp.anotherNested).toBeUndefined();
      });
    });

    describe("without schema", () => {
      it("should convert normally when no schema is provided", () => {
        const input = {
          read: {
            channels: {
              "ns=2;s=Temperature": 123,
              holding_register_input: 456,
            },
          },
        };

        const result = caseconv.snakeToCamel(input) as R;

        expect(result.read.channels["ns=2;s=Temperature"]).toBe(123);
        expect(result.read.channels.holdingRegisterInput).toBe(456);
        expect(result.read.channels.holding_register_input).toBeUndefined();
      });
    });

    describe("camelToSnake with preserveCase", () => {
      it("should preserve case when encoding with camelToSnake", () => {
        const schema = z.object({
          read: z.object({
            channels: caseconv.preserveCase(z.record(z.string(), z.number())),
          }),
        });

        const input = {
          read: {
            channels: {
              "ns=2;s=Temperature": 123,
              "i=2258": 456,
            },
          },
        };

        const result = caseconv.camelToSnake(input, { schema });

        // Record keys should NOT be converted
        expect(result.read.channels["ns=2;s=Temperature"]).toBe(123);
        expect(result.read.channels["i=2258"]).toBe(456);
      });
    });

    describe("comprehensive edge cases", () => {
      it("should handle empty preserved records", () => {
        const schema = z.object({
          channels: caseconv.preserveCase(z.record(z.string(), z.number())),
        });

        const result = caseconv.snakeToCamel({ channels: {} }, { schema });
        expect(result.channels).toEqual({});
      });

      it("should handle arrays within preserved records", () => {
        const schema = z.object({
          channels: caseconv.preserveCase(z.record(z.string(), z.array(z.number()))),
        });

        const input = {
          channels: {
            "ns=2;s=ArrayChannel": [1, 2, 3],
          },
        };

        const result = caseconv.snakeToCamel(input, { schema }) as R;
        expect(result.channels["ns=2;s=ArrayChannel"]).toEqual([1, 2, 3]);
      });

      it("should handle deeply nested preserved objects", () => {
        const schema = z.object({
          outer: z.object({
            inner: caseconv.preserveCase(
              z.object({
                deep_value: z.number(),
              }),
            ),
          }),
        });

        const input = {
          outer: {
            inner: {
              deep_value: 42,
            },
          },
        };

        const result = caseconv.snakeToCamel(input, { schema }) as R;
        expect(result.outer.inner.deep_value).toBe(42);
        expect(result.outer.inner.deepValue).toBeUndefined();
      });

      it("should handle multiple preserved records at different levels", () => {
        const schema = z.object({
          read: z.object({
            channels: caseconv.preserveCase(z.record(z.string(), z.number())),
          }),
          write: z.object({
            channels: caseconv.preserveCase(z.record(z.string(), z.number())),
          }),
        });

        const input = {
          read: {
            channels: {
              holding_register_input: 123,
            },
          },
          write: {
            channels: {
              coil_output: 456,
            },
          },
        };

        const result = caseconv.snakeToCamel(input, { schema }) as R;
        expect(result.read.channels.holding_register_input).toBe(123);
        expect(result.write.channels.coil_output).toBe(456);
      });

      it("should handle Modbus channel keys with hyphens and underscores", () => {
        const schema = z.object({
          channels: caseconv.preserveCase(z.record(z.string(), z.number())),
        });

        const input = {
          channels: {
            "holding_register_input-100-float32": 123,
            "register_input-200": 456,
            "coil_input-5": 789,
          },
        };

        const result = caseconv.snakeToCamel(input, { schema }) as R;
        expect(result.channels["holding_register_input-100-float32"]).toBe(123);
        expect(result.channels["register_input-200"]).toBe(456);
        expect(result.channels["coil_input-5"]).toBe(789);
      });

      it("should handle odd schema types with arrays", () => {
        const dataZ = caseconv.preserveCase(z.record(z.string(), z.unknown()));
        const payloadZ = z.object({ data: dataZ });
        const schema = z.object({
          values: payloadZ.array(),
        });
        type Schema = z.infer<typeof schema>;
        const v: Schema = { values: [{ data: { One: 1 } }] };
        const result = caseconv.snakeToCamel(v, { schema });
        expect(result.values[0]?.data.One).toBe(1);
      });

      it("should resolve array element schema through wrapper schemas (default, optional, nullable)", () => {
        const elementZ = z.object({
          data: caseconv.preserveCase(z.record(z.string(), z.unknown())),
        });
        const input = {
          items: [{ data: { CamelKey: 1, snake_key: 2, PascalKey: { Inner_Key: 3 } } }],
        };
        const expectPreserved = (result: R) => {
          expect(result.items[0].data.CamelKey).toBe(1);
          expect(result.items[0].data.snake_key).toBe(2);
          expect(result.items[0].data.PascalKey.Inner_Key).toBe(3);
        };
        expectPreserved(
          caseconv.snakeToCamel(input, {
            schema: z.object({ items: elementZ.array().default(() => []) }),
          }),
        );
        expectPreserved(
          caseconv.snakeToCamel(input, {
            schema: z.object({ items: elementZ.array().optional() }),
          }),
        );
        expectPreserved(
          caseconv.snakeToCamel(input, {
            schema: z.object({ items: elementZ.array().nullable() }),
          }),
        );
      });

      it("should handle a defaulted array with preserveCase on element field", () => {
        const result = caseconv.snakeToCamel(PRESERVED_INPUT, {
          schema: PRESERVED_SCHEMA,
        }) as R;
        expect(result.items[0].data.camelCaseKey).toBe("value1");
        expect(result.items[0].data.PascalCaseKey).toBe("value2");
        expect(result.items[0].data.snake_case_key).toBe("value3");
      });
    });

    describe("complex schema compositions (regression tests)", () => {
      it("should case-convert record keys through record.nullishToEmpty", () => {
        const schema = z.object({
          channels: record.nullishToEmpty(),
        });

        const input = {
          channels: {
            "ns=2;s=Temperature": 123,
            holding_register_input: 456,
          },
        };

        const result = caseconv.snakeToCamel(input, { schema }) as R;
        expect(result.channels["ns=2;s=Temperature"]).toBe(123);
        expect(result.channels.holdingRegisterInput).toBe(456);
      });

      it("should preserve case through optional wrapper", () => {
        const schema = z.object({
          channels: caseconv.preserveCase(z.record(z.string(), z.number())).optional(),
        });

        const input = {
          channels: {
            "ns=2;s=Test": 123,
            snake_case_key: 456,
          },
        };

        const result = caseconv.snakeToCamel(input, { schema }) as R;
        expect(result.channels["ns=2;s=Test"]).toBe(123);
        expect(result.channels.snake_case_key).toBe(456);
        expect(result.channels.snakeCaseKey).toBeUndefined();
      });

      it("should preserve case through nullable wrapper", () => {
        const schema = z.object({
          channels: caseconv.preserveCase(z.record(z.string(), z.number())).nullable(),
        });

        const input = {
          channels: {
            my_channel_key: 789,
          },
        };

        const result = caseconv.snakeToCamel(input, { schema }) as R;
        expect(result.channels.my_channel_key).toBe(789);
        expect(result.channels.myChannelKey).toBeUndefined();
      });

      it("should preserve case through default wrapper", () => {
        const schema = z.object({
          channels: caseconv.preserveCase(z.record(z.string(), z.number())).default({}),
        });

        const input = {
          channels: {
            default_test_key: 100,
          },
        };

        const result = caseconv.snakeToCamel(input, { schema }) as R;
        expect(result.channels.default_test_key).toBe(100);
        expect(result.channels.defaultTestKey).toBeUndefined();
      });

      it("should preserve case through catch wrapper", () => {
        const schema = z.object({
          channels: caseconv.preserveCase(z.record(z.string(), z.number())).catch({}),
        });

        const input = {
          channels: {
            catch_test_key: 200,
          },
        };

        const result = caseconv.snakeToCamel(input, { schema }) as R;
        expect(result.channels.catch_test_key).toBe(200);
        expect(result.channels.catchTestKey).toBeUndefined();
      });

      it("should preserve case through transform/pipe wrapper", () => {
        const schema = z.object({
          channels: caseconv
            .preserveCase(z.record(z.string(), z.number()))
            .transform((v) => v),
        });

        const input = {
          channels: {
            transform_test_key: 300,
          },
        };

        const result = caseconv.snakeToCamel(input, { schema }) as R;
        expect(result.channels.transform_test_key).toBe(300);
        expect(result.channels.transformTestKey).toBeUndefined();
      });

      it("should preserve case through multiple nested wrappers", () => {
        const schema = z.object({
          channels: caseconv
            .preserveCase(z.record(z.string(), z.number()))
            .optional()
            .nullable()
            .default(null),
        });

        const input = {
          channels: {
            deeply_wrapped_key: 400,
          },
        };

        const result = caseconv.snakeToCamel(input, { schema }) as R;
        expect(result.channels.deeply_wrapped_key).toBe(400);
        expect(result.channels.deeplyWrappedKey).toBeUndefined();
      });

      it("should case-convert record keys with record.nullishToEmpty in nested object", () => {
        const schema = z.object({
          read: z.object({
            index: z.number(),
            channels: record.nullishToEmpty(),
          }),
          write: z.object({
            channels: record.nullishToEmpty(),
          }),
        });

        const input = {
          read: {
            index: 0,
            channels: {
              "ns=2;s=ReadChannel": 123,
              holding_register_input: 456,
            },
          },
          write: {
            channels: {
              coil_output: 789,
            },
          },
        };

        const result = caseconv.snakeToCamel(input, { schema }) as R;
        expect(result.read.index).toBe(0);
        expect(result.read.channels["ns=2;s=ReadChannel"]).toBe(123);
        expect(result.read.channels.holdingRegisterInput).toBe(456);
        expect(result.write.channels.coilOutput).toBe(789);
      });

      it("should handle null values with record.nullishToEmpty", () => {
        const schema = z.object({
          channels: record.nullishToEmpty(),
        });

        const inputNull = { channels: null };
        const inputUndefined = { channels: undefined };

        const resultNull = caseconv.snakeToCamel(inputNull, { schema });
        const resultUndefined = caseconv.snakeToCamel(inputUndefined, {
          schema,
        });

        // null/undefined should pass through (transform happens at validation time)
        expect(resultNull.channels).toBeNull();
        expect(resultUndefined.channels).toBeUndefined();
      });
    });

    describe("schema lookup with camelToSnake (regression)", () => {
      it("should find schema for preserveCase field when input has camelCase keys", () => {
        const result = caseconv.camelToSnake(PRESERVED_INPUT, {
          schema: PRESERVED_SCHEMA,
        }) as R;
        expect(result.items[0].data.camelCaseKey).toBe("value1");
        expect(result.items[0].data.PascalCaseKey).toBe("value2");
        expect(result.items[0].data.snake_case_key).toBe("value3");
        expect(result.items[0].data.camel_case_key).toBeUndefined();
      });

      it("should preserve case through create/encode cycle with a defaulted array", () => {
        const linePlotZ = z.object({
          key: z.string().optional(),
          name: z.string(),
          data: caseconv.preserveCase(z.record(z.string(), z.unknown())),
        });
        const createReqZ = z.object({
          workspace: z.string(),
          linePlots: linePlotZ.array(),
        });
        const input = {
          workspace: "ws-1",
          linePlots: [
            {
              name: "Test",
              data: {
                myCustomKey: 123,
                AnotherKey: { nested_value: 456 },
              },
            },
          ],
        };
        const encoded = caseconv.camelToSnake(input, { schema: createReqZ }) as R;
        expect(encoded.line_plots[0].data.myCustomKey).toBe(123);
        expect(encoded.line_plots[0].data.AnotherKey.nested_value).toBe(456);
        expect(encoded.line_plots[0].data.my_custom_key).toBeUndefined();
      });

      it("should preserve case through retrieve/decode cycle with a defaulted array", () => {
        const linePlotZ = z.object({
          key: z.string(),
          name: z.string(),
          data: caseconv.preserveCase(z.record(z.string(), z.unknown())),
        });
        const retrieveResZ = z.object({
          line_plots: linePlotZ.array().default(() => []),
        });
        const response = {
          line_plots: [
            {
              key: "lp-1",
              name: "Test",
              data: {
                myCustomKey: 123,
                AnotherKey: { nested_value: 456 },
              },
            },
          ],
        };
        const decoded = caseconv.snakeToCamel(response, {
          schema: retrieveResZ,
        }) as R;
        expect(decoded.linePlots[0].data.myCustomKey).toBe(123);
        expect(decoded.linePlots[0].data.AnotherKey.nested_value).toBe(456);
        expect(decoded.linePlots[0].data.my_custom_key).toBeUndefined();
      });
    });

    describe("discriminated union shape merging", () => {
      it("should resolve a per-variant field schema when walking a discriminated union", () => {
        const variantA = z.object({
          type: z.literal("a"),
          fieldA: caseconv.preserveCase(z.record(z.string(), z.unknown())),
        });
        const variantB = z.object({
          type: z.literal("b"),
          fieldB: caseconv.preserveCase(z.record(z.string(), z.unknown())),
        });
        const unionZ = z.discriminatedUnion("type", [variantA, variantB]);
        const wrapperZ = z.object({ envelope: unionZ });
        const inputB = {
          envelope: {
            type: "b",
            fieldB: { CamelKey: 1, snake_key: 2, PascalKey: { Inner_Key: 3 } },
          },
        };
        const encoded = caseconv.camelToSnake(inputB, { schema: wrapperZ }) as R;
        expect(encoded.envelope.field_b.CamelKey).toBe(1);
        expect(encoded.envelope.field_b.snake_key).toBe(2);
        expect(encoded.envelope.field_b.PascalKey.Inner_Key).toBe(3);
        expect(encoded.envelope.field_b.camel_key).toBeUndefined();
      });

      it("should preserve case through preserveCase wrapping a union (record.nullishToEmpty)", () => {
        const innerZ = caseconv.preserveCase(
          z
            .union([z.null().transform(() => ({})), z.record(z.string(), z.unknown())])
            .default(() => ({})),
        );
        const schema = z.object({ payload: innerZ });
        const input = {
          payload: { CamelKey: 1, snake_key: 2, PascalKey: { Inner_Key: 3 } },
        };
        const encoded = caseconv.camelToSnake(input, { schema }) as R;
        expect(encoded.payload.CamelKey).toBe(1);
        expect(encoded.payload.snake_key).toBe(2);
        expect(encoded.payload.PascalKey.Inner_Key).toBe(3);
      });
    });
  });

  describe("path converters", () => {
    const schema = z.object({
      sampleRate: z.number(),
      channels: z.array(
        z.object({
          key: z.string(),
          maxVal: z.number(),
          scaleConfig: z.object({ slopeValue: z.number() }),
        }),
      ),
      nodeProps: caseconv.preserveKeys(
        z.record(z.string(), z.object({ fillColor: z.string() })),
      ),
      rawArgs: caseconv.preserveCase(z.record(z.string(), z.unknown())),
      plainRecord: z.record(z.string(), z.object({ innerValue: z.number() })),
    });
    const camel = {
      sampleRate: 1,
      channels: [{ key: "ch_one", maxVal: 1, scaleConfig: { slopeValue: 2 } }],
      nodeProps: { node_a: { fillColor: "red" } },
      rawArgs: { someKey: { nestedKey: 1 } },
      plainRecord: { recordKey: { innerValue: 3 } },
    };
    const snake = caseconv.camelToSnake(camel, { schema });

    const get = (doc: unknown, path: string[]): unknown =>
      path.reduce<unknown>((node, seg) => {
        if (Array.isArray(node))
          return node.find((e: { key?: string }) => e.key === seg) as unknown;
        return (node as R)[seg];
      }, doc);

    const cases: Array<[string[], string[]]> = [
      [["sampleRate"], ["sample_rate"]],
      [["channels"], ["channels"]],
      [
        ["channels", "ch_one"],
        ["channels", "ch_one"],
      ],
      [
        ["channels", "ch_one", "maxVal"],
        ["channels", "ch_one", "max_val"],
      ],
      [
        ["channels", "ch_one", "scaleConfig"],
        ["channels", "ch_one", "scale_config"],
      ],
      [
        ["channels", "ch_one", "scaleConfig", "slopeValue"],
        ["channels", "ch_one", "scale_config", "slope_value"],
      ],
      [
        ["nodeProps", "node_a"],
        ["node_props", "node_a"],
      ],
      [
        ["nodeProps", "node_a", "fillColor"],
        ["node_props", "node_a", "fill_color"],
      ],
      [
        ["rawArgs", "someKey"],
        ["raw_args", "someKey"],
      ],
      [
        ["rawArgs", "someKey", "nestedKey"],
        ["raw_args", "someKey", "nestedKey"],
      ],
      [
        ["plainRecord", "recordKey"],
        ["plain_record", "record_key"],
      ],
      [
        ["plainRecord", "recordKey", "innerValue"],
        ["plain_record", "record_key", "inner_value"],
      ],
    ];

    describe("camelToSnakePath", () => {
      cases.forEach(([from, to]) => {
        it(`should convert ${from.join(".")} as the document converts`, () => {
          const { path, convert } = caseconv.camelToSnakePath(from, {
            schema,
            data: camel,
          });
          expect(path).toEqual(to);
          expect(convert(get(camel, from))).toEqual(get(snake, to));
        });
      });

      it("should treat a segment into an absent list as an entry key", () => {
        expect(
          caseconv.camelToSnakePath(["channels", "new_key", "maxVal"], {
            schema,
            data: {},
          }).path,
        ).toEqual(["channels", "new_key", "max_val"]);
      });

      it("should leave a string value unchanged", () => {
        const { convert } = caseconv.camelToSnakePath(["channels", "ch_one", "key"], {
          schema,
          data: camel,
        });
        expect(convert("someValue")).toEqual("someValue");
      });

      it("should convert every key without a schema", () => {
        const { path, convert } = caseconv.camelToSnakePath(["someField", "innerKey"]);
        expect(path).toEqual(["some_field", "inner_key"]);
        expect(convert({ deepKey: [{ listKey: 1 }] })).toEqual({
          deep_key: [{ list_key: 1 }],
        });
      });
    });

    describe("snakeToCamelPath", () => {
      cases.forEach(([to, from]) => {
        it(`should convert ${from.join(".")} as the document converts`, () => {
          const { path, convert } = caseconv.snakeToCamelPath(from, {
            schema,
            data: camel,
          });
          expect(path).toEqual(to);
          expect(convert(get(snake, from))).toEqual(get(camel, to));
        });
      });
    });
  });
});

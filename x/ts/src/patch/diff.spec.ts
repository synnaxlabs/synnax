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

import { patch } from "@/patch";

const schema = z.discriminatedUnion("variant", [
  z.object({
    variant: z.literal("valve"),
    color: z.string().optional(),
    size: z.number(),
    label: z.object({ text: z.string(), color: z.string() }).optional(),
    segments: z.array(z.object({ length: z.number() })).optional(),
    ports: z.array(z.object({ key: z.string(), rate: z.number() })).optional(),
    nozzles: z
      .record(z.string(), z.object({ at: z.number(), blind: z.boolean() }))
      .optional(),
  }),
  z.object({ variant: z.literal("tank"), size: z.number() }),
]);

const GUARDS = [{ path: ["variant"], value: "valve" }];

describe("diff", () => {
  it("should list no action when nothing differs", () => {
    const value = { variant: "valve", size: 1, label: { text: "a", color: "b" } };
    expect(patch.diff(schema, value, structuredClone(value))).toEqual([]);
  });

  it("should set only the fields that differ", () => {
    const base = { variant: "valve", size: 1, color: "red" };
    expect(patch.diff(schema, base, { ...base, size: 2 })).toEqual([
      { type: "set", set: { path: ["size"], value: 2, guards: GUARDS } },
    ]);
  });

  it("should reach into a nested object", () => {
    const base = { variant: "valve", size: 1, label: { text: "a", color: "b" } };
    const next = { ...base, label: { ...base.label, text: "c" } };
    expect(patch.diff(schema, base, next)).toEqual([
      { type: "set", set: { path: ["label", "text"], value: "c", guards: GUARDS } },
    ]);
  });

  it("should set a field that base does not hold", () => {
    const base = { variant: "valve", size: 1 };
    expect(patch.diff(schema, base, { ...base, color: "red" })).toEqual([
      { type: "set", set: { path: ["color"], value: "red", guards: GUARDS } },
    ]);
  });

  it("should remove a field that next does not hold", () => {
    const base = { variant: "valve", size: 1, color: "red" };
    const expected = [
      { type: "remove", remove: { path: [], key: "color", guards: GUARDS } },
    ];
    expect(patch.diff(schema, base, { variant: "valve", size: 1 })).toEqual(expected);
    expect(patch.diff(schema, base, { ...base, color: undefined })).toEqual(expected);
  });

  it("should set a list of entries without keys whole", () => {
    const base = { variant: "valve", size: 1, segments: [{ length: 1 }] };
    const segments = [{ length: 1 }, { length: 2 }];
    expect(patch.diff(schema, base, { ...base, segments })).toEqual([
      { type: "set", set: { path: ["segments"], value: segments, guards: GUARDS } },
    ]);
  });

  describe("keyed list", () => {
    const port = (key: string, rate = 1) => ({ key, rate });
    const base = {
      variant: "valve",
      size: 1,
      ports: [port("a"), port("b"), port("c")],
    };
    const at = (ports: unknown[]) => ({ ...base, ports });
    const expectRoundTrip = (next: unknown) => {
      const doc = structuredClone(base);
      for (const a of patch.diff(schema, base, next)) patch.apply(doc, a);
      expect(doc).toEqual(next);
    };

    it("should set only the changed field of an entry at its key", () => {
      const next = at([port("a"), port("b", 2), port("c")]);
      expect(patch.diff(schema, base, next)).toEqual([
        {
          type: "set",
          set: { path: ["ports", "b", "rate"], value: 2, guards: GUARDS },
        },
      ]);
      expectRoundTrip(next);
    });

    it("should remove an entry by its key", () => {
      const next = at([port("a"), port("c")]);
      expect(patch.diff(schema, base, next)).toEqual([
        { type: "remove", remove: { path: ["ports"], key: "b", guards: GUARDS } },
      ]);
      expectRoundTrip(next);
    });

    it("should insert an entry after the entry before it", () => {
      const next = at([port("d"), port("a"), port("b"), port("e"), port("c")]);
      expect(patch.diff(schema, base, next)).toEqual([
        {
          type: "insert",
          insert: {
            path: ["ports"],
            value: port("d"),
            after: undefined,
            guards: GUARDS,
          },
        },
        {
          type: "insert",
          insert: { path: ["ports"], value: port("e"), after: "b", guards: GUARDS },
        },
      ]);
      expectRoundTrip(next);
    });

    it("should move only the entries out of place", () => {
      const next = at([port("c"), port("a"), port("b")]);
      expect(patch.diff(schema, base, next)).toEqual([
        {
          type: "move",
          move: { path: ["ports"], key: "c", after: undefined, guards: GUARDS },
        },
      ]);
      expectRoundTrip(next);
    });

    it("should move only the entry that moves down", () => {
      const next = at([port("b"), port("c"), port("a")]);
      expect(patch.diff(schema, base, next)).toEqual([
        {
          type: "move",
          move: { path: ["ports"], key: "a", after: "c", guards: GUARDS },
        },
      ]);
      expectRoundTrip(next);
    });

    it("should turn base into every order of its entries", () => {
      const keys = ["a", "b", "c"];
      const orders = keys.flatMap((x) =>
        keys
          .filter((y) => y !== x)
          .map((y) => [x, y, keys.find((z) => z !== x && z !== y) ?? ""]),
      );
      for (const order of orders) expectRoundTrip(at(order.map((k) => port(k))));
    });

    it("should remove, insert, move, and set in one diff", () => {
      const next = at([port("c", 3), port("d"), port("a")]);
      expect(patch.diff(schema, base, next).map((a) => a.type)).toEqual([
        "remove",
        "move",
        "set",
        "insert",
      ]);
      expectRoundTrip(next);
    });

    it("should insert into a list that base holds empty", () => {
      const empty = { ...base, ports: [] };
      expect(patch.diff(schema, empty, base)).toEqual([
        {
          type: "insert",
          insert: {
            path: ["ports"],
            value: port("a"),
            after: undefined,
            guards: GUARDS,
          },
        },
        {
          type: "insert",
          insert: { path: ["ports"], value: port("b"), after: "a", guards: GUARDS },
        },
        {
          type: "insert",
          insert: { path: ["ports"], value: port("c"), after: "b", guards: GUARDS },
        },
      ]);
    });

    it("should set a list whole when two entries share a key", () => {
      const ports = [port("a"), port("a", 2)];
      expect(patch.diff(schema, base, at(ports))).toEqual([
        { type: "set", set: { path: ["ports"], value: ports, guards: GUARDS } },
      ]);
    });

    it("should turn base into a list with an entry that has an empty key", () => {
      expectRoundTrip(at([...base.ports, port("")]));
    });
  });

  describe("record", () => {
    const nozzle = (at: number, blind = false) => ({ at, blind });
    const base = { variant: "valve", size: 1, nozzles: { a: nozzle(0.5) } };

    it("should set a changed entry whole at its key", () => {
      const next = { ...base, nozzles: { a: nozzle(0.5, true) } };
      expect(patch.diff(schema, base, next)).toEqual([
        {
          type: "set",
          set: { path: ["nozzles", "a"], value: nozzle(0.5, true), guards: GUARDS },
        },
      ]);
    });

    it("should set an added entry and keep the others", () => {
      const next = { ...base, nozzles: { ...base.nozzles, b: nozzle(0.25) } };
      expect(patch.diff(schema, base, next)).toEqual([
        {
          type: "set",
          set: { path: ["nozzles", "b"], value: nozzle(0.25), guards: GUARDS },
        },
      ]);
    });

    it("should remove an entry by its key", () => {
      expect(patch.diff(schema, base, { ...base, nozzles: {} })).toEqual([
        { type: "remove", remove: { path: ["nozzles"], key: "a", guards: GUARDS } },
      ]);
    });

    it("should turn base into next", () => {
      const next = { ...base, nozzles: { b: nozzle(0.1), a: nozzle(0.9) } };
      const doc = structuredClone(base);
      for (const a of patch.diff(schema, base, next)) patch.apply(doc, a);
      expect(doc).toEqual(next);
    });
  });

  it("should set an object whole when its union changes member", () => {
    const base = { variant: "valve", size: 1, color: "red" };
    const next = { variant: "tank", size: 2 };
    expect(patch.diff(schema, base, next)).toEqual([
      { type: "set", set: { path: [], value: next, guards: [] } },
    ]);
  });

  it("should skip an equal object that is outside the schema", () => {
    const base = { variant: "valve", size: 1, extra: { a: 1 } };
    expect(patch.diff(schema, base, { ...base, size: 2, extra: { a: 1 } })).toEqual(
      patch.diff(schema, { variant: "valve", size: 1 }, { variant: "valve", size: 2 }),
    );
  });

  it("should throw when a path that differs is outside the schema", () => {
    const base = { variant: "valve", size: 1 };
    expect(() => patch.diff(schema, base, { ...base, weight: 2 })).toThrow(
      "Schema does not contain the path weight",
    );
  });
});

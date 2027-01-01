// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  caseconv,
  color,
  type patch,
  record,
  TimeSpan,
  TimeStamp,
  zod,
} from "@synnaxlabs/x";
import { type Draft, freeze, produce } from "immer";
import { describe, expect, it, vi } from "vitest";
import * as z from "zod";

import { actions } from "@/actions";

interface DemoState {
  name: string;
  items: { key: string; value: number }[];
}

type DemoAction =
  | { type: "rename"; payload: { name: string } }
  | { type: "set_item"; payload: { key: string; value: number } }
  | { type: "remove_item"; payload: { key: string } };

const renameAction = (name: string): DemoAction => ({
  type: "rename",
  payload: { name },
});
const setItemAction = (key: string, value: number): DemoAction => ({
  type: "set_item",
  payload: { key, value },
});
const removeItemAction = (key: string): DemoAction => ({
  type: "remove_item",
  payload: { key },
});

const reduceOne = (
  draft: Draft<DemoState>,
  action: DemoAction,
): actions.HandlerResult<DemoAction> => {
  switch (action.type) {
    case "rename": {
      const prev = draft.name;
      draft.name = action.payload.name;
      return { inverse: [renameAction(prev)], targets: ["name"] };
    }
    case "set_item": {
      const idx = draft.items.findIndex((i) => i.key === action.payload.key);
      if (idx === -1) {
        draft.items.push(action.payload);
        return {
          inverse: [removeItemAction(action.payload.key)],
          targets: [action.payload.key],
        };
      }
      const prevValue = draft.items[idx].value;
      draft.items[idx].value = action.payload.value;
      return {
        inverse: [setItemAction(action.payload.key, prevValue)],
        targets: [action.payload.key],
      };
    }
    case "remove_item": {
      const idx = draft.items.findIndex((i) => i.key === action.payload.key);
      if (idx === -1) return actions.NO_OP_RESULT;
      const removed = draft.items[idx];
      draft.items.splice(idx, 1);
      return {
        inverse: [setItemAction(removed.key, removed.value)],
        targets: [removed.key],
      };
    }
  }
};

const reduceAll = actions.createReduceAll(reduceOne);

describe("snapshotDraft", () => {
  it("Should return plain values unchanged", () => {
    const v = { a: 1, b: [2, 3] };
    expect(actions.snapshotDraft(v)).toBe(v);
  });

  it("Should freeze a draft into a plain object that survives the produce closure", () => {
    const original = { items: [{ key: "a", value: 1 }] };
    let captured: typeof original | undefined;
    const next = produce(original, (draft) => {
      captured = actions.snapshotDraft(draft.items[0]) as unknown as typeof original;
      draft.items[0].value = 99;
    });
    expect(next.items[0].value).toBe(99);
    expect(captured).toEqual({ key: "a", value: 1 });
  });

  it("Should preserve primitive values without wrapping", () => {
    expect(actions.snapshotDraft(42)).toBe(42);
    expect(actions.snapshotDraft("hello")).toBe("hello");
    expect(actions.snapshotDraft(null)).toBe(null);
  });
});

describe("applyPath", () => {
  const docZ = z.object({
    maxSize: z.number(),
    params: caseconv.preserveCase(z.record(z.string(), z.unknown())),
  });
  type Doc = z.infer<typeof docZ>;
  const apply = (doc: Doc, action: patch.Action) => {
    let result: actions.HandlerResult<patch.Action> = actions.NO_OP_RESULT;
    const next = produce(doc, (draft) => {
      result = actions.applyPath(draft, action, docZ);
    });
    return { next, result };
  };

  it("should apply a wire-form path to the camelCase document and target it", () => {
    const { next, result } = apply(
      { maxSize: 1, params: {} },
      { type: "set", set: { path: ["max_size"], value: 2, guards: [] } },
    );
    expect(next.maxSize).toBe(2);
    expect(result).toEqual({
      inverse: [{ type: "set", set: { path: ["max_size"], value: 1, guards: [] } }],
      targets: ["max_size"],
    });
  });

  it("should store a color edit as a tuple and invert it to hex", () => {
    const colorDocZ = z.object({ fillColor: color.colorZ });
    let inverse: patch.Action[] = [];
    const next = produce({ fillColor: color.construct("#000000ff") }, (draft) => {
      inverse = actions.applyPath(
        draft,
        { type: "set", set: { path: ["fill_color"], value: "#ff000080", guards: [] } },
        colorDocZ,
      ).inverse;
    });
    expect(next.fillColor).toEqual([255, 0, 0, 128]);
    expect(inverse).toEqual([
      { type: "set", set: { path: ["fill_color"], value: "#000000", guards: [] } },
    ]);
  });

  it("should store the colors of a value that an undo sets as tuples", () => {
    const bandZ = z.object({ fillColor: color.colorZ });
    const docZ = z.object({ bands: z.array(bandZ) });
    let inverse: patch.Action[] = [];
    const red = color.construct("#ff000080");
    const removed = produce({ bands: [{ fillColor: red }] }, (draft) => {
      inverse = actions.applyPath(
        draft,
        { type: "set", set: { path: ["bands"], value: [], guards: [] } },
        docZ,
      ).inverse;
    });
    expect(inverse).toEqual([
      {
        type: "set",
        set: { path: ["bands"], value: [{ fill_color: "#ff000080" }], guards: [] },
      },
    ]);
    const restored = produce(removed, (draft) => {
      actions.applyPath(draft, inverse[0], docZ);
    });
    expect(restored.bands[0].fillColor).toEqual(red);
  });

  it("should reject a bad wire color instead of storing it", () => {
    const colorDocZ = z.object({ fillColor: color.colorZ });
    expect(() =>
      produce({ fillColor: color.construct("#000000ff") }, (draft) => {
        actions.applyPath(
          draft,
          { type: "set", set: { path: ["fill_color"], value: "#zz", guards: [] } },
          colorDocZ,
        );
      }),
    ).toThrow(zod.ParseError);
  });

  describe("decoding", () => {
    const fieldZ = z.discriminatedUnion("type", [
      z.object({
        key: z.string(),
        name: z.string().min(1),
        type: z.literal("number"),
        default: z.number(),
      }),
      z.object({
        key: z.string(),
        name: z.string().min(1),
        type: z.literal("timestamp"),
        default: TimeStamp.z,
      }),
    ]);
    const decodedZ = z.object({
      name: z.string().min(1),
      fields: fieldZ.array(),
      timing: z.object({ timeout: TimeSpan.z }),
    });
    type Decoded = z.infer<typeof decodedZ>;
    const DOC: Decoded = {
      name: "icd",
      fields: [
        { key: "f1", name: "start", type: "timestamp", default: TimeStamp.seconds(1) },
      ],
      timing: { timeout: TimeSpan.seconds(1) },
    };
    const applyTo = (doc: Decoded, action: patch.Action) => {
      let inverse: patch.Action[] = [];
      const next = produce(doc, (draft) => {
        inverse = actions.applyPath(draft, action, decodedZ).inverse;
      });
      return { next, inverse };
    };
    const setAt = (path: string[], value: unknown): patch.Action => ({
      type: "set",
      set: { path, value, guards: [] },
    });

    it("should remove an optional field that a set of null clears", () => {
      const optionalZ = decodedZ.extend({ note: z.string().optional() });
      let next: z.infer<typeof optionalZ> = { ...DOC, note: "draft" };
      next = produce(next, (draft) => {
        actions.applyPath(draft, setAt(["note"], null), optionalZ);
      });
      expect(next).not.toHaveProperty("note");
    });

    it("should keep a null that a set places in a required field", () => {
      const { next } = applyTo(DOC, setAt(["name"], null));
      expect(next.name).toBeNull();
    });

    it("should decode a nested timestamp that a set places", () => {
      const { next } = applyTo(
        DOC,
        setAt(["fields", "f1", "default"], TimeStamp.seconds(5).valueOf()),
      );
      expect(next.fields[0].default).toBeInstanceOf(TimeStamp);
      expect(next.fields[0].default).toEqual(TimeStamp.seconds(5));
    });

    it("should decode a timestamp inside an entry that an insert places", () => {
      const { next } = applyTo(DOC, {
        type: "insert",
        insert: {
          path: ["fields"],
          value: { key: "f2", name: "end", type: "timestamp", default: "2000000000" },
          after: "f1",
          guards: [],
        },
      });
      expect(next.fields[1].default).toBeInstanceOf(TimeStamp);
      expect(next.fields[1].default).toEqual(TimeStamp.seconds(2));
    });

    it("should place a string that an insert adds to a list of strings", () => {
      const tagsZ = z.object({ tags: z.string().array() });
      const next = produce({ tags: ["a"] }, (draft) => {
        actions.applyPath(
          draft,
          {
            type: "insert",
            insert: { path: ["tags"], value: "b", after: "a", guards: [] },
          },
          tagsZ,
        );
      });
      expect(next.tags).toEqual(["a", "b"]);
      expect(Object.keys(next.tags)).toEqual(["0", "1"]);
    });

    it("should decode a nested time span that a set places", () => {
      const { next } = applyTo(
        DOC,
        setAt(["timing", "timeout"], TimeSpan.seconds(3).valueOf()),
      );
      expect(next.timing.timeout).toBeInstanceOf(TimeSpan);
      expect(next.timing.timeout).toEqual(TimeSpan.seconds(3));
    });

    it("should restore the decoded timestamp when the inverse applies", () => {
      const { next, inverse } = applyTo(
        DOC,
        setAt(["fields", "f1", "default"], TimeStamp.seconds(5).valueOf()),
      );
      expect(inverse).toEqual([
        setAt(["fields", "f1", "default"], TimeStamp.seconds(1).valueOf()),
      ]);
      const restored = applyTo(next, inverse[0]).next;
      expect(restored.fields[0].default).toBeInstanceOf(TimeStamp);
      expect(restored).toEqual(DOC);
    });

    it("should decode the fields that pass next to a field that fails", () => {
      const { next } = applyTo(
        DOC,
        setAt(
          ["fields"],
          [
            { key: "f1", name: "", type: "timestamp", default: "5000000000" },
            { key: "f2", name: "end", type: "timestamp", default: "6000000000" },
          ],
        ),
      );
      expect(next.fields[0].name).toBe("");
      expect(next.fields[0].default).toBeInstanceOf(TimeStamp);
      expect(next.fields[0].default).toEqual(TimeStamp.seconds(5));
      expect(next.fields[1].default).toBeInstanceOf(TimeStamp);
      expect(next.fields[1].default).toEqual(TimeStamp.seconds(6));
    });

    it("should place a value that fails its schema as it is", () => {
      const { next } = applyTo(DOC, setAt(["name"], ""));
      expect(next.name).toBe("");
    });
  });

  it("should keep the case of a key the schema preserves", () => {
    const { next } = apply(
      { maxSize: 1, params: {} },
      { type: "set", set: { path: ["params", "minValue"], value: 2, guards: [] } },
    );
    expect(next.params).toEqual({ minValue: 2 });
  });

  it("should target the key that a remove clears", () => {
    const { next, result } = apply(
      { maxSize: 1, params: { a: 1 } },
      { type: "remove", remove: { path: ["params"], key: "a", guards: [] } },
    );
    expect(next.params).toEqual({});
    expect(result).toEqual({
      inverse: [{ type: "set", set: { path: ["params", "a"], value: 1, guards: [] } }],
      targets: ["params.a"],
    });
  });

  it("should return NO_OP_RESULT when a guard fails", () => {
    const doc = { maxSize: 1, params: {} };
    const { next, result } = apply(doc, {
      type: "set",
      set: { path: ["max_size"], value: 2, guards: [{ path: ["kind"], value: "a" }] },
    });
    expect(next).toBe(doc);
    expect(result).toBe(actions.NO_OP_RESULT);
  });
});

describe("applyEntryPath", () => {
  const docZ = z.object({
    name: z.string(),
    graph: z.object({ inputs: z.record(z.string(), z.record(z.string(), z.number())) }),
  });
  type Doc = z.infer<typeof docZ>;
  const DOC: Doc = { name: "a", graph: { inputs: { n1: { value: 1 } } } };
  const ROOT = ["graph", "inputs"];
  const setAt = (path: string[], value: unknown, guards: patch.Guard[] = []) => ({
    type: "set" as const,
    set: { path, value, guards },
  });
  const apply = (action: patch.Action) => {
    let result: actions.HandlerResult<patch.Action> = actions.NO_OP_RESULT;
    const next = produce(DOC, (draft) => {
      result = actions.applyEntryPath(draft, action, ROOT, docZ);
    });
    return { next, result };
  };

  it("should apply an action inside an entry and target that entry", () => {
    const { next, result } = apply(setAt(["graph", "inputs", "n1", "value"], 2));
    expect(next.graph.inputs.n1.value).toBe(2);
    expect(result).toEqual({
      inverse: [setAt(["graph", "inputs", "n1", "value"], 1)],
      targets: ["n1"],
    });
  });

  it.each([
    [["name"]],
    [["graph"]],
    [["graph", "inputs"]],
    [["graph", "outputs", "n1"]],
  ])("should throw on an action at %j", (path) => {
    expect(() => apply(setAt(path, 2))).toThrow(
      `${path.join(".")} is not inside an entry of graph.inputs`,
    );
  });

  it("should return NO_OP_RESULT when a guard fails", () => {
    const { next, result } = apply(
      setAt(["graph", "inputs", "n1", "value"], 2, [{ path: ["kind"], value: "a" }]),
    );
    expect(next).toBe(DOC);
    expect(result).toBe(actions.NO_OP_RESULT);
  });
});

describe("applyField", () => {
  const documentZ = z.object({
    maxSize: z.number(),
    group: zod.nullToUndefined(z.string()),
  });
  interface Doc {
    key: string;
    maxSize: number;
    group?: string;
  }
  const DOC: Doc = { key: "a", maxSize: 1, group: "g" };
  const setAt = (path: string[], value: unknown, guards: patch.Guard[] = []) => ({
    type: "set" as const,
    set: { path, value, guards },
  });
  const apply = (action: patch.Action) => {
    let result: actions.HandlerResult<patch.Action> = actions.NO_OP_RESULT;
    const next = produce(DOC, (draft) => {
      result = actions.applyField(draft, action, documentZ);
    });
    return { next, result };
  };

  it("should apply a wire-form path to a field of the document", () => {
    const { next, result } = apply(setAt(["max_size"], 2));
    expect(next.maxSize).toBe(2);
    expect(result).toEqual({
      inverse: [setAt(["max_size"], 1)],
      targets: ["max_size"],
    });
  });

  it("should remove a field that parses to undefined", () => {
    const { next } = apply(setAt(["group"], null));
    expect(next).toEqual({ key: "a", maxSize: 1 });
  });

  it("should throw when a required field is set to null", () => {
    expect(() => apply(setAt(["max_size"], null))).toThrow(
      "Failed to parse maxSize (1 issue)",
    );
  });

  it.each([[["key"]], [["missing"]], [["constructor"]], [["__proto__"]], [[]]])(
    "should throw on a set at %j",
    (path) => {
      expect(() => apply(setAt(path, 2))).toThrow(
        `no editable field at "${path.join(".")}"`,
      );
    },
  );

  it("should throw when the field does not parse after the action", () => {
    expect(() => apply(setAt(["max_size"], "big"))).toThrow(
      "Failed to parse maxSize (1 issue)",
    );
  });

  it("should return NO_OP_RESULT when a guard fails", () => {
    const { next, result } = apply(
      setAt(["max_size"], 2, [{ path: ["kind"], value: "a" }]),
    );
    expect(next).toBe(DOC);
    expect(result).toBe(actions.NO_OP_RESULT);
  });

  it("should apply two actions to one field of a frozen document", () => {
    const documentZ = z.object({ props: record.unknownZ() });
    const doc = freeze({ key: "a", props: { a: { b: {} }, c: 1 } }, true);
    const next = produce(doc, (draft) => {
      actions.applyField(draft, setAt(["props", "c"], 2), documentZ);
      actions.applyField(draft, setAt(["props", "a", "b", "d"], 3), documentZ);
    });
    expect(next).toEqual({ key: "a", props: { a: { b: { d: 3 } }, c: 2 } });
  });
});

describe("replace", () => {
  it("should replace a draft with a created record", () => {
    let result: actions.HandlerResult<never> = actions.NO_OP_RESULT;
    const prev: { key: number; name: string; group?: string } = {
      key: 1,
      name: "a",
      group: "g",
    };
    const next = produce(prev, (draft) => {
      result = actions.replace(draft, { key: 1, name: "b" });
    });
    expect(next).toEqual({ key: 1, name: "b" });
    expect(result).toEqual({ inverse: [], targets: ["1"] });
  });
});

describe("diffFields", () => {
  const schema = z.object({
    name: z.string(),
    sampleRate: z.number(),
    props: z.object({
      portCount: z.number(),
      channels: z.record(z.string(), z.number()),
    }),
    nodes: caseconv.preserveCase(z.record(z.string(), z.number())),
  });
  const BASE = {
    name: "dev",
    sampleRate: 10,
    props: { portCount: 1, channels: {} },
    nodes: { "ns=1;nodeId": 1 },
  };

  it("should list no action when no field differs", () => {
    expect(
      actions.diffFields(schema, BASE, structuredClone(BASE), ["name", "props"]),
    ).toEqual([]);
  });

  it("should set only the fields that differ", () => {
    expect(
      actions.diffFields(schema, BASE, { ...BASE, name: "renamed" }, ["name", "props"]),
    ).toEqual([{ type: "set", set: { path: ["name"], value: "renamed", guards: [] } }]);
  });

  it("should set each listed field that next holds when there is no base", () => {
    const next = { name: "dev", sampleRate: 10 };
    expect(actions.diffFields(schema, undefined, next, ["name", "props"])).toEqual([
      { type: "set", set: { path: ["name"], value: "dev", guards: [] } },
    ]);
  });

  it("should skip a field that differs but is not listed", () => {
    const next = { ...BASE, name: "renamed" };
    expect(actions.diffFields(schema, BASE, next, ["props"])).toEqual([]);
  });

  it("should convert the path and the keys of the value to snake_case", () => {
    const next = {
      ...BASE,
      sampleRate: 20,
      props: { portCount: 2, channels: { portA: 3 } },
    };
    expect(actions.diffFields(schema, BASE, next, ["sampleRate", "props"])).toEqual([
      { type: "set", set: { path: ["sample_rate"], value: 20, guards: [] } },
      {
        type: "set",
        set: {
          path: ["props"],
          value: { port_count: 2, channels: { port_a: 3 } },
          guards: [],
        },
      },
    ]);
  });

  it("should keep the case of keys that the schema preserves", () => {
    const next = { ...BASE, nodes: { "ns=1;nodeId": 2 } };
    expect(actions.diffFields(schema, BASE, next, ["nodes"])).toEqual([
      {
        type: "set",
        set: { path: ["nodes"], value: { "ns=1;nodeId": 2 }, guards: [] },
      },
    ]);
  });
});

describe("createPathHandlers", () => {
  const set: patch.Set = { path: ["a"], value: 1, guards: [] };
  const remove: patch.Remove = { path: [], key: "a", guards: [] };
  const insert: patch.Insert = { path: ["a"], value: 1, after: "", guards: [] };
  const move: patch.Move = { path: ["a"], key: "b", after: "", guards: [] };

  it.each<patch.Action>([
    { type: "set", set },
    { type: "remove", remove },
    { type: "insert", insert },
    { type: "move", move },
  ])("should pass a $type payload to apply as a $type action", (action) => {
    const received: patch.Action[] = [];
    const result = { inverse: [action], targets: ["t"] };
    const handlers = actions.createPathHandlers((_: null, a: patch.Action) => {
      received.push(a);
      return result;
    });
    const payload = (action as Record<string, unknown>)[action.type];
    const handler = handlers[action.type] as (s: null, p: unknown) => unknown;
    expect(handler(null, payload)).toBe(result);
    expect(received).toEqual([action]);
  });
});

describe("changesField", () => {
  const fields = ["name"];

  it.each<[string, patch.Action | { type: "rename" }, boolean]>([
    [
      "a set of a field",
      { type: "set", set: { path: ["name"], value: "a", guards: [] } },
      true,
    ],
    [
      "a set inside a field",
      { type: "set", set: { path: ["name", "x"], value: 1, guards: [] } },
      true,
    ],
    [
      "a remove of a field",
      { type: "remove", remove: { path: [], key: "name", guards: [] } },
      true,
    ],
    [
      "a set of another field",
      { type: "set", set: { path: ["data"], value: 1, guards: [] } },
      false,
    ],
    ["an action that is not a path action", { type: "rename" }, false],
  ])("should classify %s", (_, action, expected) => {
    expect(actions.changesField(action, fields)).toBe(expected);
  });
});

describe("NO_OP_RESULT", () => {
  it("Should expose empty inverse and targets", () => {
    expect(actions.NO_OP_RESULT.inverse).toHaveLength(0);
    expect(actions.NO_OP_RESULT.targets).toHaveLength(0);
  });
});

describe("createReduceAll", () => {
  const initial: DemoState = { name: "before", items: [{ key: "a", value: 1 }] };

  it("Should apply a single action and return the new state", () => {
    const { next } = reduceAll(initial, [renameAction("after")]);
    expect(next.name).toBe("after");
    expect(initial.name).toBe("before");
  });

  it("Should accumulate inverses in reverse application order", () => {
    const { inverse } = reduceAll(initial, [
      renameAction("step-1"),
      setItemAction("a", 2),
      setItemAction("b", 7),
    ]);
    expect(inverse).toEqual([
      removeItemAction("b"),
      setItemAction("a", 1),
      renameAction("before"),
    ]);
  });

  it("Should round-trip state through forward then inverse application", () => {
    const forward = [
      renameAction("after"),
      setItemAction("a", 2),
      setItemAction("b", 7),
    ];
    const { next, inverse } = reduceAll(initial, forward);
    const { next: roundtripped } = reduceAll(next, inverse);
    expect(roundtripped).toEqual(initial);
  });

  it("Should de-duplicate targets across actions", () => {
    const { targets } = reduceAll(initial, [
      setItemAction("a", 5),
      setItemAction("a", 6),
      setItemAction("b", 7),
    ]);
    expect(targets).toHaveLength(2);
    expect(targets).toEqual(expect.arrayContaining(["a", "b"]));
  });

  it("Should drop NO_OP_RESULT entries from the inverse list", () => {
    const { inverse } = reduceAll(initial, [removeItemAction("missing")]);
    expect(inverse).toHaveLength(0);
  });

  it("Should edit an item that an earlier action with a frozen payload added", () => {
    const add = freeze(setItemAction("b", 7), true);
    const { next } = reduceAll(initial, [add, setItemAction("b", 8)]);
    expect(next.items).toEqual([
      { key: "a", value: 1 },
      { key: "b", value: 8 },
    ]);
  });

  it("Should copy the plain values of an action, and share the others", () => {
    const own = new Map([["a", 1]]);
    // A parsed text can hold a field with this name, which an assignment would lose.
    const nested: unknown = JSON.parse('{"__proto__": {"list": [{"n": 1}]}}');
    const action = { payload: { own, nested } };
    let seen = action;
    const reduce = actions.createReduceAll<object, typeof action>((_, given) => {
      seen = given;
      return actions.NO_OP_RESULT;
    });
    reduce({}, [action]);
    expect(JSON.stringify(seen.payload.nested)).toBe(JSON.stringify(nested));
    expect(seen.payload.nested).not.toBe(nested);
    expect(seen.payload.own).toBe(own);
  });

  it("Should leave the source state untouched after produce", () => {
    const before = JSON.parse(JSON.stringify(initial));
    reduceAll(initial, [
      renameAction("x"),
      setItemAction("a", 99),
      setItemAction("c", 3),
    ]);
    expect(initial).toEqual(before);
  });
});

describe("createEncodeAll", () => {
  interface Doc {
    values: Record<string, number>;
  }

  type Action =
    { type: "set"; key: string; value: number } | { type: "add"; key: string };

  const set = (key: string, value: number): Action => ({ type: "set", key, value });
  const add = (key: string): Action => ({ type: "add", key });

  const START: Doc = { values: { a: 0 } };

  const setup = () => {
    const reduce = vi.fn(
      actions.createReduceAll<Doc, Action>((draft, action) => {
        draft.values[action.key] = action.type === "set" ? action.value : 0;
        return actions.NO_OP_RESULT;
      }),
    );
    /** The values of the doc that each action encodes against. */
    const seen: Doc["values"][] = [];
    const encodeAll = actions.createEncodeAll(reduce, (doc: Doc, action: Action) => {
      seen.push({ ...doc.values });
      return { ...action, key: action.key.toLowerCase() };
    });
    return { reduce, seen, encodeAll };
  };

  it("should encode a path action against the doc that the ones before it make", () => {
    const { seen, encodeAll } = setup();
    const encoded = encodeAll(START, [add("B"), set("A", 1), set("B", 2)]);
    expect(encoded).toEqual([add("b"), set("a", 1), set("b", 2)]);
    expect(seen).toEqual([{ a: 0 }, { a: 0, b: 0 }, { a: 1, b: 0 }]);
    expect(START).toEqual({ values: { a: 0 } });
  });

  it("should reduce a batch once, however many path actions it has", () => {
    const { reduce, encodeAll } = setup();
    const batch = Array.from({ length: 50 }, (_, i) => [add(`k${i}`), set(`k${i}`, i)]);
    expect(encodeAll(START, batch.flat())).toEqual(batch.flat());
    expect(reduce).toHaveBeenCalledTimes(1);
  });

  it.each([
    ["one path action", [set("a", 1)]],
    ["no path action", [add("b"), add("c")]],
    ["a path action only at the start", [set("a", 1), add("b")]],
    ["no action", []],
  ])("should not reduce a batch with %s", (_, batch) => {
    const { reduce, encodeAll } = setup();
    expect(encodeAll(START, batch)).toEqual(batch);
    expect(reduce).not.toHaveBeenCalled();
  });
});

describe("scopedZ", () => {
  const schema = actions.scopedZ(z.string(), z.object({ kind: z.string() }));

  it("Should parse a fully-populated envelope", () => {
    const parsed = schema.parse({
      key: "abc",
      dispatchKey: "dk",
      seq: 42,
      actions: [{ kind: "rename" }],
    });
    expect(parsed.key).toBe("abc");
    expect(parsed.seq).toBe(42);
    expect(parsed.actions).toEqual([{ kind: "rename" }]);
  });

  it("Should default seq to 0 when missing", () => {
    const parsed = schema.parse({ key: "abc", dispatchKey: "dk", actions: [] });
    expect(parsed.seq).toBe(0);
  });

  it("Should reject negative seq", () => {
    expect(() =>
      schema.parse({ key: "abc", dispatchKey: "dk", seq: -1, actions: [] }),
    ).toThrow(z.ZodError);
  });

  it("Should reject non-integer seq", () => {
    expect(() =>
      schema.parse({ key: "abc", dispatchKey: "dk", seq: 1.5, actions: [] }),
    ).toThrow(z.ZodError);
  });

  it("Should reject envelopes whose actions fail the inner schema", () => {
    expect(() =>
      schema.parse({
        key: "abc",
        dispatchKey: "dk",
        actions: [{ kind: 7 }],
      }),
    ).toThrow(z.ZodError);
  });
});

describe("dispatchReqZ", () => {
  const schema = actions.dispatchReqZ(z.string(), z.object({ kind: z.string() }));

  it("Should parse a camelCase dispatchKey body", () => {
    const parsed = schema.parse({
      key: "abc",
      dispatchKey: "dk",
      actions: [{ kind: "x" }],
    });
    expect(parsed.dispatchKey).toBe("dk");
    expect(parsed.actions).toEqual([{ kind: "x" }]);
  });

  it("Should reject a body missing dispatchKey", () => {
    expect(() => schema.parse({ key: "abc", actions: [] })).toThrow(z.ZodError);
  });
});

describe("dispatchResZ", () => {
  const schema = actions.dispatchResZ(z.object({ kind: z.string() }));

  it("Should parse the actions the Core added", () => {
    expect(schema.parse({ actions: [{ kind: "x" }] })).toEqual({
      actions: [{ kind: "x" }],
    });
  });

  it("Should parse an empty body as no actions", () => {
    expect(schema.parse({})).toEqual({ actions: [] });
  });
});

describe("createBuilder", () => {
  type Action =
    | { type: "rename"; rename: { name: string } }
    | { type: "set_item"; setItem: { key: string; value: number } };
  const actionZ: z.ZodType<Action> = z.discriminatedUnion("type", [
    z.object({ type: z.literal("rename"), rename: z.object({ name: z.string() }) }),
    z.object({
      type: z.literal("set_item"),
      setItem: z.object({ key: z.string(), value: z.number() }),
    }),
  ]);
  const build = actions.createBuilder("demo", actionZ);

  it("should hold the payload in the field of the action type", () => {
    expect(build("set_item", "setItem")({ key: "a", value: 1 })).toEqual({
      type: "set_item",
      setItem: { key: "a", value: 1 },
    });
  });

  it("should drop the fields that the payload does not hold", () => {
    expect(build("rename", "rename")({ name: "a", extra: true })).toEqual({
      type: "rename",
      rename: { name: "a" },
    });
  });

  it("should throw a parse error that names the action for a bad payload", () => {
    let caught: unknown;
    try {
      build("rename", "rename")({ name: 1 });
    } catch (e) {
      caught = e;
    }
    expect(zod.ParseError.matches(caught)).toBe(true);
    expect(String(caught)).toMatch(/demo rename action/);
  });

  it("should not read the schemas of the other action types", () => {
    const keyZ = vi.fn(() => z.string());
    const lazyZ: z.ZodType<Action> = z.discriminatedUnion("type", [
      z.object({ type: z.literal("rename"), rename: z.object({ name: z.string() }) }),
      z.object({
        type: z.literal("set_item"),
        setItem: z.object({ key: z.lazy(keyZ), value: z.number() }),
      }),
    ]);
    const buildLazy = actions.createBuilder("demo", lazyZ);
    buildLazy("rename", "rename")({ name: "a" });
    expect(keyZ).not.toHaveBeenCalled();
    buildLazy("set_item", "setItem")({ key: "a", value: 1 });
    expect(keyZ).toHaveBeenCalled();
  });

  it("should not build an action type that the union does not hold", () => {
    // @ts-expect-error - the union holds no rname action.
    expect(() => build("rname", "rename")({ name: "a" })).toThrow(zod.ParseError);
  });

  it("should not hold the payload in the field of another action type", () => {
    // @ts-expect-error - a rename action holds its payload in rename.
    expect(() => build("rename", "setItem")({ name: "a" })).toThrow(zod.ParseError);
  });
});

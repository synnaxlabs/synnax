// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, observe, Series } from "@synnaxlabs/x";
import { describe, expect, it, test } from "vitest";

import { actions } from "@/actions";
import { query } from "@/query";
import { table } from "@/table";

describe("table action wire decode", () => {
  test("decodes the cells of each row through the set-channel schema", () => {
    const wire = {
      key: "c211c9f3-0b3c-4f5a-9185-e9cabc09a091",
      dispatch_key: "abc",
      seq: 1,
      actions: [
        {
          type: "create",
          create: {
            table: {
              key: "c211c9f3-0b3c-4f5a-9185-e9cabc09a091",
              name: "Metrics Table",
              rows: [
                {
                  size: 36,
                  cells: [
                    { key: "UnSv19BHjPB", config: { variant: "value" } },
                    { key: "SMm7XhRkCJM", config: { variant: "text" } },
                  ],
                },
              ],
              columns: [{ size: 72 }, { size: 72 }],
            },
          },
        },
      ],
    };
    const raw = new TextEncoder().encode(JSON.stringify(wire));
    const buf = new ArrayBuffer(4 + raw.byteLength);
    new DataView(buf).setUint32(0, raw.byteLength, true);
    new Uint8Array(buf).set(raw, 4);
    const s = new Series({ data: buf, dataType: DataType.JSON });
    const [parsed] = s.parseJSON(table.scopedActionZ);
    const action = parsed.actions[0];
    expect(action.type).toEqual("create");
    if (action.type !== "create") return;
    const [row] = action.create.table.rows;
    expect(row.cells.map(({ key, config }) => [key, config.variant])).toEqual([
      ["UnSv19BHjPB", "value"],
      ["SMm7XhRkCJM", "text"],
    ]);
  });
});

describe("table path actions", () => {
  const create = (): table.Table =>
    table.tableZ.parse({
      name: "Readings",
      rows: [
        {
          key: "r0",
          cells: [
            { key: "a", config: { variant: "text", value: "Pressure" } },
            { key: "b", config: { variant: "text", value: "Flow" } },
          ],
        },
      ],
    });
  const configPath = (key: string, ...fields: string[]) => [
    "rows",
    "r0",
    "cells",
    key,
    "config",
    ...fields,
  ];
  const set = (path: string[], value: unknown) => table.set({ path, value });

  it("should set a field of a cell config from its wire form", () => {
    const state = create();
    const { next, targets } = table.reduceAll(state, [
      set(configPath("a", "fill_color"), { type: "fixed", value: "#ff0000" }),
    ]);
    expect(next.rows[0].cells[0].config).toMatchObject({
      variant: "text",
      fillColor: { type: "fixed", value: [255, 0, 0, 255] },
    });
    expect(next.rows[0].cells[1]).toBe(state.rows[0].cells[1]);
    expect(targets).toEqual(["a"]);
  });

  it("should return a wire-form inverse that restores the cell", () => {
    const state = create();
    const { next, inverse } = table.reduceAll(state, [
      set(configPath("a", "value"), "Temperature"),
    ]);
    expect(inverse).toEqual([
      table.set({ path: configPath("a", "value"), value: "Pressure" }),
    ]);
    expect(table.reduceAll(next, inverse).next).toEqual(state);
  });

  it("should do nothing when no row holds the cell", () => {
    const state = create();
    const { next, inverse } = table.reduceAll(state, [
      set(["rows", "ghost", "cells", "a", "config", "value"], "Temperature"),
    ]);
    expect(next).toBe(state);
    expect(inverse).toEqual([]);
  });

  it.each([
    ["the rows", ["rows"]],
    ["the size of a row", ["rows", "r0", "size"]],
    ["the key of a cell", ["rows", "r0", "cells", "a", "key"]],
  ])("should throw for a path to %s", (_, path) => {
    expect(() => table.reduceAll(create(), [set(path, 1)])).toThrow(
      "[Table] - a path into rows must go into the config of one cell",
    );
  });

  it("should set the name and return an inverse that restores it", () => {
    const state = create();
    const { next, inverse, targets } = table.reduceAll(state, [set(["name"], "Other")]);
    expect(next.name).toEqual("Other");
    expect(targets).toEqual(["name"]);
    expect(table.reduceAll(next, inverse).next).toEqual(state);
  });

  it("should not classify a set of the name as a cell edit", () => {
    expect(table.kindOf([set(["name"], "Other")])).toEqual("set");
  });

  it("should not classify a nested set outside the rows as a cell edit", () => {
    expect(table.kindOf([set(["layout", "a"], 1)])).toEqual("set");
  });
});

describe("table edits after an insert in one batch", () => {
  const text = (value: string): table.CellConfig =>
    table.cellConfigZ.parse({ variant: "text", value });
  const create = (): table.Table =>
    table.tableZ.parse({
      name: "Readings",
      columns: [{ key: "k0" }, { key: "k1" }],
      rows: [
        {
          key: "r0",
          cells: [
            { key: "a", config: text("A") },
            { key: "b", config: text("B") },
          ],
        },
        {
          key: "r1",
          cells: [
            { key: "c", config: text("C") },
            { key: "d", config: text("D") },
          ],
        },
      ],
    });
  const setValue = (row: string, key: string, value: string) =>
    table.set({ path: ["rows", row, "cells", key, "config", "value"], value });

  it("should edit a cell of a row inserted earlier in the batch", () => {
    const insert = table.addRow({
      index: 2,
      key: "r2",
      size: 36,
      cells: [{ key: "e", config: text("Old") }],
    });
    // A dispatch applies the actions before the last one alone to encode the batch.
    table.reduceAll(create(), [insert]);
    const { next } = table.reduceAll(create(), [insert, setValue("r2", "e", "New")]);
    expect(next.rows[2].cells[0].config).toEqual(text("New"));
  });

  it("should edit one replica of a cell template without changing the others", () => {
    const { next } = table.reduceAll(create(), [
      table.addRow({
        index: 2,
        key: "r2",
        size: 36,
        cellTemplate: { key: "t", config: text("Old") },
      }),
      setValue("r2", "t-0000", "New"),
    ]);
    expect(next.rows[2].cells.map((c) => c.config)).toEqual([text("New"), text("Old")]);
  });

  it("should edit one erased cell without changing the others", () => {
    const { next } = table.reduceAll(create(), [
      table.eraseCells({ cells: ["a", "d"], template: text("") }),
      setValue("r0", "a", "New"),
    ]);
    expect(next.rows[0].cells[0].config).toEqual(text("New"));
    expect(next.rows[1].cells[1].config).toEqual(text(""));
  });
});

describe("table setChanged", () => {
  const RED = { type: "fixed", value: "#ff0000" };
  const text = (value: string, extra: object = {}): table.CellConfig =>
    table.cellConfigZ.parse({ variant: "text", value, ...extra });

  it("should keep an edit to another field that base does not hold", () => {
    const state = table.tableZ.parse({
      name: "Readings",
      rows: [
        {
          key: "r0",
          cells: [{ key: "a", config: text("Pressure", { fillColor: RED }) }],
        },
      ],
    });
    const actions = table.setChanged({
      row: "r0",
      key: "a",
      base: text("Pressure"),
      next: text("Flow"),
    });
    const { next } = table.reduceAll(
      state,
      actions.map((a) => table.encode(state, a)),
    );
    expect(next.rows[0].cells[0].config).toEqual(text("Flow", { fillColor: RED }));
  });

  it("should list no action when nothing differs", () => {
    const base = text("Pressure");
    expect(
      table.setChanged({ row: "r0", key: "a", base, next: text("Pressure") }),
    ).toEqual([]);
  });

  it("should classify edits to one cell as one kind", () => {
    const base = text("Pressure");
    const single = table.setChanged({ row: "r0", key: "a", base, next: text("Flow") });
    const both = table.setChanged({
      row: "r0",
      key: "a",
      base,
      next: text("Flow", { fillColor: RED }),
    });
    const whole = table.setCell({ cell: { key: "a", config: base } });
    expect(table.kindOf(single)).toEqual("set_cell:a");
    expect(table.kindOf(both)).toEqual("set_cell:a");
    expect(table.kindOf([whole])).toEqual("set_cell:a");
  });

  it("should not classify edits to two cells as one kind", () => {
    const base = text("Pressure");
    const a = table.setChanged({ row: "r0", key: "a", base, next: text("Flow") });
    const b = table.setChanged({ row: "r0", key: "b", base, next: text("Flow") });
    expect(table.kindOf([...a, ...b])).toEqual("transaction");
  });
});

describe("group and project patches", () => {
  const G1 = "11111111-1111-4111-8111-111111111111";
  const G2 = "22222222-2222-4222-8222-222222222222";
  it("should move the document into the group", () => {
    const doc = table.tableZ.parse({ name: "Readings" });
    expect(
      table.reduceAll(doc, [table.set({ path: ["group"], value: G1 })]).next.group,
    ).toEqual(G1);
  });
  it("should move the document out of its group", () => {
    const doc = table.tableZ.parse({ name: "Readings", group: G1 });
    expect(
      table.reduceAll(doc, [table.remove({ key: "group" })]).next.group,
    ).toBeUndefined();
  });
  it("should restore the previous group through its inverse", () => {
    const doc = table.tableZ.parse({ name: "Readings", group: G1 });
    const { next, inverse } = table.reduceAll(doc, [
      table.set({ path: ["group"], value: G2 }),
    ]);
    expect(table.reduceAll(next, inverse).next.group).toEqual(G1);
  });
  it("should move the document into the project", () => {
    const doc = table.tableZ.parse({ name: "Readings", project: G1 });
    expect(
      table.reduceAll(doc, [table.set({ path: ["project"], value: G2 })]).next.project,
    ).toEqual(G2);
  });
});

describe("table undo with another session", () => {
  const KEY = "00000000-0000-0000-0000-000000000001";
  const text = (): table.CellConfig => table.cellConfigZ.parse({ variant: "text" });
  const cell = (key: string): table.Cell => ({ key, config: text() });

  // createSessions builds two sessions on one table. Each dispatch goes to the Core,
  // which sends it to both sessions as a frame.
  const createSessions = (doc: table.Table) => {
    let seq = 0;
    const sessions: Array<actions.Controller<string, table.Table, table.Action>> = [];
    const send: actions.SendDispatch<string, table.Action> = async (
      key,
      acts,
      dispatchKey,
    ) => {
      const at = ++seq;
      for (const s of sessions) s.applyRemote(key, at, dispatchKey, acts);
      return [];
    };
    const create = () => {
      const store = new query.Table<string, table.Table>({
        name: "tables",
        onError: (err) => {
          throw err;
        },
      });
      store.set(KEY, doc);
      const epochs = new observe.Observer<number>();
      const controller = new actions.Controller<string, table.Table, table.Action>({
        store,
        onError: (err) => {
          throw err;
        },
        onEpoch: (callback) => epochs.onChange(callback),
        onStreamDown: () => () => {},
        applied: async () => {},
        reduce: table.reduceAll,
        send,
        encode: table.encode,
        kindOf: table.kindOf,
        createOf: table.createOf,
      });
      epochs.notify(1);
      sessions.push(controller);
      return { store, controller };
    };
    return { a: create(), b: create() };
  };

  const oneByOne = (): table.Table => ({
    key: KEY,
    name: "t",
    rows: [{ key: "r0", size: 36, cells: [cell("a")] }],
    columns: [{ key: "c0", size: 72 }],
  });

  const empty = (): table.Table => ({ key: KEY, name: "t", rows: [], columns: [] });

  const rowKeys = (t?: table.Table) => t?.rows.map((r) => r.key);

  test.for<{ name: string; edit: table.Action }>([
    {
      name: "adds a column",
      edit: table.addCol({
        index: 1,
        key: "c1",
        size: 72,
        cells: [cell("x"), cell("y")],
      }),
    },
    { name: "resizes a column", edit: table.resizeCol({ key: "c0", size: 100 }) },
    {
      name: "adds a row",
      edit: table.addRow({ index: 2, key: "r2", size: 36, cells: [cell("z")] }),
    },
  ])("should undo an added row after the other session $name", async ({ edit }) => {
    const { a, b } = createSessions(oneByOne());
    await a.controller.dispatch(KEY, [
      table.addRow({ index: 1, key: "r1", size: 36, cells: [cell("b")] }),
    ]);
    await b.controller.dispatch(KEY, [edit]);
    expect(await a.controller.undo(KEY)).toBe(true);
    expect(rowKeys(a.store.get(KEY))).not.toContain("r1");
    expect(b.store.get(KEY)).toEqual(a.store.get(KEY));
  });

  const twoByTwo = (): table.Table => ({
    key: KEY,
    name: "t",
    rows: [
      { key: "r0", size: 36, cells: [cell("a"), cell("b")] },
      { key: "r1", size: 36, cells: [cell("c"), cell("d")] },
    ],
    columns: [
      { key: "c0", size: 72 },
      { key: "c1", size: 72 },
    ],
  });

  const value = () => table.cellConfigZ.parse({ variant: "value" });

  // Each case adds a row or a column in A, then edits in B. A's undo, and then a redo
  // of what the undo took back, must leave the table as B's edits left it.
  test.for<{ name: string; add: table.Action; edits: table.Action[] }>([
    {
      name: "a row, and B edits a cell that its column put in the row",
      add: table.addRow({
        index: 2,
        key: "n",
        size: 36,
        cells: [cell("x"), cell("y")],
      }),
      edits: [
        table.addCol({
          index: 2,
          key: "m",
          size: 72,
          cells: [cell("p"), cell("q"), cell("z")],
        }),
        table.setCell({ cell: { key: "z", config: value() } }),
      ],
    },
    {
      name: "a column, and B edits a cell that its row put in the column",
      add: table.addCol({
        index: 2,
        key: "n",
        size: 72,
        cells: [cell("x"), cell("y")],
      }),
      edits: [
        table.addRow({
          index: 2,
          key: "m",
          size: 36,
          cells: [cell("p"), cell("q"), cell("z")],
        }),
        table.setCell({ cell: { key: "z", config: value() } }),
      ],
    },
    {
      name: "a row, and B inserts a column before the others",
      add: table.addRow({
        index: 2,
        key: "n",
        size: 36,
        cells: [cell("x"), cell("y")],
      }),
      edits: [table.addCol({ index: 0, key: "m", size: 72, cells: [] })],
    },
    {
      name: "a column, and B inserts a row before the others",
      add: table.addCol({
        index: 2,
        key: "n",
        size: 72,
        cells: [cell("x"), cell("y")],
      }),
      edits: [table.addRow({ index: 0, key: "m", size: 36, cells: [] })],
    },
    {
      name: "a row, and B removes a column",
      add: table.addRow({
        index: 2,
        key: "n",
        size: 36,
        cells: [cell("x"), cell("y")],
      }),
      edits: [table.removeCol({ key: "c0" })],
    },
    {
      name: "a column, and B removes a row",
      add: table.addCol({
        index: 2,
        key: "n",
        size: 72,
        cells: [cell("x"), cell("y")],
      }),
      edits: [table.removeRow({ key: "r0" })],
    },
    {
      name: "a row, and B moves a column",
      add: table.addRow({
        index: 2,
        key: "n",
        size: 36,
        cells: [cell("x"), cell("y")],
      }),
      edits: [table.moveCol({ key: "c0", to: 1 })],
    },
    {
      name: "a column, and B moves a row",
      add: table.addCol({
        index: 2,
        key: "n",
        size: 72,
        cells: [cell("x"), cell("y")],
      }),
      edits: [table.moveRow({ key: "r0", to: 1 })],
    },
  ])("should skip the undo of $name", async ({ add, edits }) => {
    const { a, b } = createSessions(twoByTwo());
    await a.controller.dispatch(KEY, [add]);
    for (const edit of edits) await b.controller.dispatch(KEY, [edit]);
    const before = a.store.get(KEY);
    await a.controller.undo(KEY);
    expect(a.store.get(KEY)).toEqual(before);
  });

  test.for<{ name: string; add: table.Action; edit: table.Action }>([
    {
      name: "a row after B inserts a column before the others",
      add: table.addRow({
        index: 2,
        key: "n",
        size: 36,
        cells: [cell("x"), cell("y")],
      }),
      edit: table.addCol({ index: 0, key: "m", size: 72, cells: [] }),
    },
    {
      name: "a column after B inserts a row before the others",
      add: table.addCol({
        index: 2,
        key: "n",
        size: 72,
        cells: [cell("x"), cell("y")],
      }),
      edit: table.addRow({ index: 0, key: "m", size: 36, cells: [] }),
    },
    {
      name: "a row after B removes a column",
      add: table.addRow({
        index: 2,
        key: "n",
        size: 36,
        cells: [cell("x"), cell("y")],
      }),
      edit: table.removeCol({ key: "c0" }),
    },
    {
      name: "a column after B removes a row",
      add: table.addCol({
        index: 2,
        key: "n",
        size: 72,
        cells: [cell("x"), cell("y")],
      }),
      edit: table.removeRow({ key: "r0" }),
    },
    {
      name: "a row after B moves a column",
      add: table.addRow({
        index: 2,
        key: "n",
        size: 36,
        cells: [cell("x"), cell("y")],
      }),
      edit: table.moveCol({ key: "c0", to: 1 }),
    },
    {
      name: "a column after B moves a row",
      add: table.addCol({
        index: 2,
        key: "n",
        size: 72,
        cells: [cell("x"), cell("y")],
      }),
      edit: table.moveRow({ key: "r0", to: 1 }),
    },
  ])("should skip the redo of $name", async ({ add, edit }) => {
    const { a, b } = createSessions(twoByTwo());
    await a.controller.dispatch(KEY, [add]);
    expect(await a.controller.undo(KEY)).toBe(true);
    await b.controller.dispatch(KEY, [edit]);
    const before = a.store.get(KEY);
    await a.controller.redo(KEY);
    expect(a.store.get(KEY)).toEqual(before);
    expect(a.controller.hasRedo(KEY)).toBe(false);
  });

  it("should skip the undo of a bootstrap after the other session adds a row", async () => {
    const { a, b } = createSessions(empty());
    await a.controller.dispatch(KEY, [
      table.addRow({ index: 0, key: "n", size: 36, cells: [cell("a")] }),
    ]);
    await b.controller.dispatch(KEY, [
      table.addRow({ index: 1, key: "r", size: 36, cells: [cell("b")] }),
    ]);
    const before = a.store.get(KEY);
    await a.controller.undo(KEY);
    expect(a.store.get(KEY)).toEqual(before);
    expect(a.controller.hasUndo(KEY)).toBe(false);
  });

  it("should skip the undo of a bootstrap after undo drops a row that fills it", async () => {
    const { a, b } = createSessions(empty());
    await a.controller.dispatch(KEY, [
      table.addRow({ index: 0, key: "n", size: 36, cells: [cell("a")] }),
    ]);
    await a.controller.dispatch(KEY, [
      table.addRow({ index: 1, key: "r", size: 36, cells: [cell("b")] }),
    ]);
    await b.controller.dispatch(KEY, [
      table.setCell({
        cell: { key: "b", config: table.cellConfigZ.parse({ variant: "value" }) },
      }),
    ]);
    const before = a.store.get(KEY);
    await a.controller.undo(KEY);
    expect(a.store.get(KEY)).toEqual(before);
    expect(a.controller.hasUndo(KEY)).toBe(false);
  });

  const setA = () =>
    table.setCell({
      cell: { key: "a", config: table.cellConfigZ.parse({ variant: "value" }) },
    });

  test.for<{ name: string; edit: table.Action }>([
    { name: "resizes a row", edit: table.resizeRow({ key: "r0", size: 100 }) },
    { name: "resizes a column", edit: table.resizeCol({ key: "c0", size: 100 }) },
  ])(
    "should undo a session that $name after the other session edits a cell in it",
    async ({ edit }) => {
      const { a, b } = createSessions(oneByOne());
      await a.controller.dispatch(KEY, [edit]);
      await b.controller.dispatch(KEY, [setA()]);
      expect(await a.controller.undo(KEY)).toBe(true);
      expect(a.store.get(KEY)?.rows[0].size).toEqual(36);
      expect(a.store.get(KEY)?.columns[0].size).toEqual(72);
      expect(b.store.get(KEY)).toEqual(a.store.get(KEY));
    },
  );

  it("should undo a move after the other session edits a cell in the column", async () => {
    const { a, b } = createSessions({
      ...oneByOne(),
      rows: [{ key: "r0", size: 36, cells: [cell("a"), cell("b")] }],
      columns: [
        { key: "c0", size: 72 },
        { key: "c1", size: 72 },
      ],
    });
    await a.controller.dispatch(KEY, [table.moveCol({ key: "c0", to: 1 })]);
    await b.controller.dispatch(KEY, [setA()]);
    expect(await a.controller.undo(KEY)).toBe(true);
    expect(a.store.get(KEY)?.columns.map((c) => c.key)).toEqual(["c0", "c1"]);
    expect(b.store.get(KEY)).toEqual(a.store.get(KEY));
  });

  it("should undo a resize after undo drops a stale edit of a cell in the row", async () => {
    const { a, b } = createSessions(oneByOne());
    await a.controller.dispatch(KEY, [table.resizeRow({ key: "r0", size: 100 })]);
    await a.controller.dispatch(KEY, [setA()]);
    await b.controller.dispatch(KEY, [
      table.setCell({ cell: { key: "a", config: text() } }),
    ]);
    expect(await a.controller.undo(KEY)).toBe(true);
    expect(a.store.get(KEY)?.rows[0].size).toEqual(36);
    expect(b.store.get(KEY)).toEqual(a.store.get(KEY));
  });
});

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { binary, DataType, Series } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { describe, expect, it, test } from "vitest";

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
                    { key: "UnSv19BHjPB", config: { variant: "readout" } },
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
    const parsed = mustAt(
      s
        .toStrings()
        .map((str) => binary.JSON_CODEC.decodeString(str, table.scopedActionZ)),
      0,
    );
    const action = mustAt(parsed.actions, 0);
    expect(action.type).toEqual("create");
    if (action.type !== "create") return;
    const row = mustAt(action.create.table.rows, 0);
    expect(row.cells.map(({ key, config }) => [key, config.variant])).toEqual([
      ["UnSv19BHjPB", "readout"],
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
  const cellPath = (key: string, ...fields: string[]) => [
    "rows",
    "r0",
    "cells",
    key,
    ...fields,
  ];
  const configPath = (key: string, ...fields: string[]) =>
    cellPath(key, "config", ...fields);
  const set = (path: string[], value: unknown) => table.set({ path, value });

  it("should set a field of a cell config from its wire form", () => {
    const state = create();
    const { next, targets } = table.reduceAll(state, [
      set(configPath("a", "text_color"), { type: "fixed", value: "#ff0000" }),
    ]);
    expect(mustAt(mustAt(next.rows, 0).cells, 0).config).toMatchObject({
      variant: "text",
      textColor: { type: "fixed", value: [255, 0, 0, 255] },
    });
    expect(mustAt(mustAt(next.rows, 0).cells, 1)).toBe(
      mustAt(mustAt(state.rows, 0).cells, 1),
    );
    expect(targets).toEqual(["a"]);
  });

  it.each([null, undefined])(
    "should clear the precision of a value cell with a set of %s",
    (value) => {
      const state = table.tableZ.parse({
        name: "Readings",
        rows: [{ key: "r0", cells: [{ key: "a", config: { variant: "readout" } }] }],
      });
      const precise = table.reduceAll(state, [
        set(configPath("a", "precision"), 2),
      ]).next;
      expect(mustAt(mustAt(precise.rows, 0).cells, 0).config).toMatchObject({
        precision: 2,
      });
      const { next } = table.reduceAll(precise, [
        set(configPath("a", "precision"), value),
      ]);
      expect(mustAt(mustAt(next.rows, 0).cells, 0).config).toHaveProperty(
        "precision",
        undefined,
      );
    },
  );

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

  it("should set the fill of a cell and return an inverse that restores it", () => {
    const state = create();
    const { next, inverse, targets } = table.reduceAll(state, [
      set(cellPath("a", "fill_color"), { type: "fixed", value: "#ff0000" }),
    ]);
    expect(mustAt(mustAt(next.rows, 0).cells, 0).fillColor).toEqual({
      type: "fixed",
      value: [255, 0, 0, 255],
    });
    expect(mustAt(mustAt(next.rows, 0).cells, 0).config).toBe(
      mustAt(mustAt(state.rows, 0).cells, 0).config,
    );
    expect(targets).toEqual(["a"]);
    expect(table.reduceAll(next, inverse).next).toEqual(state);
  });

  it("should set one line of a cell and keep the others", () => {
    const { next: base } = table.reduceAll(create(), [
      set(cellPath("a", "borders", "bottom"), { style: "solid", width: 2 }),
    ]);
    const { next, inverse } = table.reduceAll(base, [
      set(cellPath("a", "borders", "top"), { style: "none" }),
    ]);
    expect(mustAt(mustAt(next.rows, 0).cells, 0).borders).toEqual({
      bottom: { style: "solid", width: 2 },
      top: { style: "none", width: 1 },
    });
    expect(table.reduceAll(next, inverse).next).toEqual(base);
  });

  it("should set and clear the alignment of a cell", () => {
    const state = create();
    const { next, inverse, targets } = table.reduceAll(state, [
      set(cellPath("a", "align"), { x: "right", y: "center" }),
    ]);
    expect(mustAt(mustAt(next.rows, 0).cells, 0).align).toEqual({
      x: "right",
      y: "center",
    });
    expect(targets).toEqual(["a"]);
    expect(table.reduceAll(next, inverse).next).toEqual(state);
    const { next: cleared } = table.reduceAll(next, [
      table.remove({ path: cellPath("a"), key: "align" }),
    ]);
    expect(mustAt(mustAt(cleared.rows, 0).cells, 0).align).toBeUndefined();
  });

  it("should set the gridlines", () => {
    const { next } = table.reduceAll(create(), [set(["gridlines"], "editing")]);
    expect(next.gridlines).toEqual("editing");
  });

  it("should classify edits to the fill and a line of one cell as one kind", () => {
    const actions = [
      set(cellPath("a", "fill_color"), { type: "fixed", value: "#ff0000" }),
      set(cellPath("a", "borders", "top"), { style: "none" }),
    ];
    expect(table.kindOf(actions)).toEqual("edit_cell:a");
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
      "[Table] - a path into rows must go into the config or format of one cell",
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
      cells: { k0: { key: "e", config: text("Old") } },
      cellTemplate: { key: "t", config: text("") },
    });
    // A dispatch applies the actions before the last one alone to encode the batch.
    table.reduceAll(create(), [insert]);
    const { next } = table.reduceAll(create(), [insert, setValue("r2", "e", "New")]);
    expect(mustAt(mustAt(next.rows, 2).cells, 0).config).toEqual(text("New"));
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
    expect(mustAt(next.rows, 2).cells.map((c) => c.config)).toEqual([
      text("New"),
      text("Old"),
    ]);
  });

  it("should put each given cell in its own column, and fill the others", () => {
    const { next } = table.reduceAll(create(), [
      table.addRow({
        index: 2,
        key: "r2",
        size: 36,
        cells: {
          k1: { key: "x", config: text("X") },
          gone: { key: "y", config: text("Y") },
        },
        cellTemplate: { key: "t", config: text("") },
      }),
    ]);
    expect(mustAt(next.rows, 2).cells.map(({ key }) => key)).toEqual(["t-0000", "x"]);
  });

  it("should put each given cell in its own row, and fill the others", () => {
    const { next } = table.reduceAll(create(), [
      table.addCol({
        index: 0,
        key: "k2",
        size: 72,
        cells: {
          r1: { key: "x", config: text("X") },
          gone: { key: "y", config: text("Y") },
        },
        cellTemplate: { key: "t", config: text("") },
      }),
    ]);
    expect(next.rows.map(({ cells }) => mustAt(cells, 0).key)).toEqual(["t-0000", "x"]);
  });

  it("should give each replica of a cell template its own format", () => {
    const template: table.Cell = table.cellZ.parse({
      key: "t",
      config: text(""),
      fillColor: { type: "fixed", value: "#ff0000" },
      borders: { top: { width: 2 } },
      align: { x: "right", y: "top" },
    });
    const { next } = table.reduceAll(create(), [
      table.addRow({ index: 2, key: "r2", size: 36, cellTemplate: template }),
      table.set({
        path: ["rows", "r2", "cells", "t-0000", "borders", "top", "width"],
        value: 4,
      }),
    ]);
    const { cells } = mustAt(next.rows, 2);
    expect(mustAt(cells, 0).borders.top?.width).toEqual(4);
    expect(mustAt(cells, 1)).toEqual({ ...template, key: "t-0001" });
  });

  it("should keep the format of a cell that is set or erased", () => {
    const line = { style: "solid", width: 2 };
    const { next } = table.reduceAll(create(), [
      ...["a", "b"].map((key) =>
        table.set({
          path: ["rows", "r0", "cells", key, "borders", "top"],
          value: line,
        }),
      ),
      table.setCell({ cell: { key: "a", config: text("New") } }),
      table.eraseCells({ cells: ["b"], template: text("") }),
    ]);
    const { cells } = mustAt(next.rows, 0);
    const a = mustAt(cells, 0);
    const b = mustAt(cells, 1);
    expect([a.config, a.borders.top]).toEqual([text("New"), line]);
    expect([b.config, b.borders.top]).toEqual([text(""), line]);
  });

  it("should edit one erased cell without changing the others", () => {
    const { next } = table.reduceAll(create(), [
      table.eraseCells({ cells: ["a", "d"], template: text("") }),
      setValue("r0", "a", "New"),
    ]);
    expect(mustAt(mustAt(next.rows, 0).cells, 0).config).toEqual(text("New"));
    expect(mustAt(mustAt(next.rows, 1).cells, 1).config).toEqual(text(""));
  });
});

describe("table batches", () => {
  const text = (value: string): table.CellConfig =>
    table.cellConfigZ.parse({ variant: "text", value });
  const setCell = (key: string, value: string) =>
    table.setCell({ cell: { key, config: text(value) } });
  // Makes a table with the cells c0 to c<n - 1>, in rows of three.
  const create = (n: number): table.Table =>
    table.tableZ.parse({
      name: "Readings",
      columns: [{ key: "k0" }, { key: "k1" }, { key: "k2" }],
      rows: Array.from({ length: n / 3 }, (_, r) => ({
        key: `r${r}`,
        cells: [0, 1, 2].map((c) => ({ key: `c${3 * r + c}`, config: text("") })),
      })),
    });
  const template = { key: "t", config: text("") };
  const x = { key: "x", config: text("X") };

  const CASES: [string, table.Action[]][] = [
    ["nothing", []],
    [
      "an added row",
      [
        table.addRow({
          index: 0,
          key: "r3",
          size: 36,
          cells: { k1: x },
          cellTemplate: template,
        }),
      ],
    ],
    ["a removed row", [table.removeRow({ key: "r0" })]],
    [
      "an added column",
      [
        table.addCol({
          index: 0,
          key: "k3",
          size: 80,
          cells: { r1: x },
          cellTemplate: template,
        }),
      ],
    ],
    ["a removed column", [table.removeCol({ key: "k1" })]],
    ["a moved row", [table.moveRow({ key: "r0", to: 2 })]],
    ["a moved column", [table.moveCol({ key: "k0", to: 2 })]],
    [
      "a resized row and column",
      [
        table.resizeRow({ key: "r0", size: 90 }),
        table.resizeCol({ key: "k0", size: 90 }),
      ],
    ],
    [
      "an erase that removes a row and a column",
      [
        table.eraseCells({
          cells: ["c0", "c1", "c2", "c3", "c6", "c8"],
          template: text("erased"),
        }),
      ],
    ],
    [
      "a path edit of a cell",
      [
        table.set({
          path: ["rows", "r1", "cells", "c4", "config", "value"],
          value: "path",
        }),
      ],
    ],
    ["a new table", [table.create({ table: { ...create(6), name: "New" } })]],
    [
      "a row that holds a key twice for a moment",
      [
        table.addRow({
          index: 0,
          key: "r3",
          size: 36,
          cells: { k0: { key: "c0", config: text("") } },
          cellTemplate: template,
        }),
        setCell("c0", "copy"),
        table.removeRow({ key: "r3" }),
      ],
    ],
  ];

  it.each(CASES)(
    "should give what the same actions give one at a time around %s",
    (_, between) => {
      const keys = ["c0", "c4", "c8", "x", "ghost"];
      const batch = [
        ...keys.map((key) => setCell(key, `before ${key}`)),
        ...between,
        ...keys.map((key) => setCell(key, `after ${key}`)),
      ];
      const state = create(9);
      let expected = state;
      const inverses: table.Action[][] = [];
      const targets = new Set<string>();
      for (const action of batch) {
        const result = table.reduceAll(expected, [action]);
        expected = result.next;
        inverses.unshift(result.inverse);
        for (const t of result.targets) targets.add(t);
      }
      const result = table.reduceAll(state, batch);
      expect(result.next).toEqual(expected);
      // The template of an inverse gets a new key each time.
      const known = (inverse: table.Action[]) =>
        JSON.parse(
          JSON.stringify(inverse, (k, v) => (k === "cellTemplate" ? undefined : v)),
        );
      expect(known(result.inverse)).toEqual(known(inverses.flat()));
      expect(result.targets).toEqual([...targets]);
    },
  );

  it("should read each cell a fixed number of times, whatever the batch size", () => {
    const N = 300;
    let reads = 0;
    const state = create(N);
    for (const { cells } of state.rows)
      for (const cell of cells) {
        const { key } = cell;
        Object.defineProperty(cell, "key", {
          enumerable: true,
          get: () => {
            reads++;
            return key;
          },
        });
      }
    // An edit replaces the counter of its cell, so the last cells come first.
    const batch = Array.from({ length: N }, (_, i) => setCell(`c${N - 1 - i}`, "new"));
    const { next } = table.reduceAll(state, batch);
    const total = reads;
    expect(next.rows.flatMap((r) => r.cells.map((c) => c.config))).toEqual(
      Array.from({ length: N }, () => text("new")),
    );
    expect(total).toBeGreaterThan(0);
    expect(total).toBeLessThan(10 * N);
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
    expect(mustAt(mustAt(next.rows, 0).cells, 0).config).toEqual(
      text("Flow", { fillColor: RED }),
    );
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
    expect(table.kindOf(single)).toEqual("edit_cell:a");
    expect(table.kindOf(both)).toEqual("edit_cell:a");
  });

  it("should classify an action that replaces a cell apart from edits to it", () => {
    const base = text("Pressure");
    const whole = table.setCell({ cell: { key: "a", config: base } });
    const edit = table.setChanged({ row: "r0", key: "a", base, next: text("Flow") });
    expect(table.kindOf([whole])).toEqual("set_cell");
    expect(table.kindOf([whole, ...edit])).toEqual("transaction");
    expect(table.kindOf([...edit, whole])).toEqual("transaction");
  });

  it("should not classify edits to two cells as one kind", () => {
    const base = text("Pressure");
    const a = table.setChanged({ row: "r0", key: "a", base, next: text("Flow") });
    const b = table.setChanged({ row: "r0", key: "b", base, next: text("Flow") });
    expect(table.kindOf([...a, ...b])).toEqual("transaction");
  });
});

describe("the undo of a move in a table with frozen rows and columns", () => {
  const KEYS = ["a", "b", "c", "d"];
  const doc = table.tableZ.parse({
    name: "Readings",
    rows: KEYS.map((key) => ({
      key,
      size: 36,
      cells: KEYS.map((col) => ({ key: `${key}-${col}`, config: { variant: "text" } })),
    })),
    columns: KEYS.map((key) => ({ key, size: 72 })),
    frozenRow: "b",
    frozenColumn: "b",
  });
  const MOVES = [
    ["frozenRow", "frozen_row", table.moveRow],
    ["frozenColumn", "frozen_column", table.moveCol],
  ] as const;

  it.each(MOVES)("should keep a %s that someone set after it", (field, path, move) => {
    const { next, inverse } = table.reduceAll(doc, [move({ key: "d", to: 2 })]);
    const frozen = table.reduceAll(next, [table.set({ path: [path], value: "a" })]);
    expect(table.reduceAll(frozen.next, inverse).next[field]).toEqual("a");
  });

  it.each(MOVES)("should bring back the %s that the move changed", (field, _, move) => {
    const { next, inverse } = table.reduceAll(doc, [move({ key: "b", to: 3 })]);
    expect(next[field]).toEqual("a");
    expect(table.reduceAll(next, inverse).next[field]).toEqual("b");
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

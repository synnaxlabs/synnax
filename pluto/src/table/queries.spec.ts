// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { NotFoundError, table } from "@synnaxlabs/client";
import {
  createTestClient,
  dispatchesTo,
  spyOnSend,
  waitForStreamLive,
} from "@synnaxlabs/client/testutil";
import { id, color, deep, uuid } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Table } from "@/table";
import {
  createAsyncSynnaxWrapper,
  expectMultiple,
  expectMultipleRename,
  expectNoSuspend,
  expectRename,
  renderHookSuspended,
  renderResolved,
} from "@/testutil";

const path = deep.path<table.TextCellConfig>();

const client = createTestClient();

const mkText = (value?: string): table.CellConfig =>
  table.cellConfigZ.parse(
    value == null ? { variant: "text" } : { variant: "text", value },
  );
const mkValue = (units?: string): table.CellConfig =>
  table.cellConfigZ.parse(
    units == null ? { variant: "readout" } : { variant: "readout", units },
  );

const textCell = (key: string, value: string): table.Cell => ({
  key,
  config: mkText(value),
  borders: {},
});

// configOf returns the config of the cell with the given key, if a row holds it.
const configOf = (t: table.Table | null | undefined, key: string) =>
  t?.rows.flatMap((r) => r.cells).find((c) => c.key === key)?.config;

describe("table queries", () => {
  let wrapper: React.FC<PropsWithChildren>;
  beforeEach(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
  });

  describe("use", () => {
    it("should retrieve a table by key", async () => {
      const project = await client.projects.create({
        name: `test_project ${id.create()}`,
      });
      const created = await client.tables.create({
        project: project.key,
        name: "retrieve_test",
      });

      const { result } = await renderHookSuspended(
        () => Table.use({ key: created.key }),
        {
          wrapper,
        },
      );
      await waitFor(() => {
        expect(result.current).not.toBeNull();
      });
      expect(result.current?.key).toEqual(created.key);
      expect(result.current?.name).toEqual("retrieve_test");
    });

    it("should cache retrieved tables", async () => {
      const project = await client.projects.create({
        name: `cache_project ${id.create()}`,
      });
      const created = await client.tables.create({
        project: project.key,
        name: "cached_table",
      });

      const { result: result1 } = await renderHookSuspended(
        () => Table.use({ key: created.key }),
        { wrapper },
      );
      await waitFor(() => expect(result1.current).not.toBeNull());

      const { result: result2 } = await renderHookSuspended(
        () => Table.use({ key: created.key }),
        { wrapper },
      );
      await waitFor(() => expect(result2.current).not.toBeNull());
      expect(result2.current).toEqual(result1.current);
    });
  });

  describe("useMultiple", () => {
    const createTable = async () => {
      const project = await client.projects.create({
        name: `test_project ${id.create()}`,
      });
      return await client.tables.create({
        project: project.key,
        name: `table_${uuid.create()}`,
      });
    };

    it("should retrieve the tables with the keys", async () => {
      const [a, b] = await Promise.all([createTable(), createTable()]);
      await expectMultiple(Table.useMultiple, [a.key, b.key], wrapper);
    });

    it("should update when one of the tables is renamed", async () => {
      const [a, b] = await Promise.all([createTable(), createTable()]);
      await expectMultipleRename(
        Table.useMultiple,
        [a.key, b.key],
        async (key, name) => await client.tables.rename(key, name),
        wrapper,
      );
    });
  });

  describe("useCreate", () => {
    it("should create a new table", async () => {
      const project = await client.projects.create({
        name: `create_project ${id.create()}`,
      });

      const { result } = renderHook(() => Table.useCreate(), { wrapper });

      const key = uuid.create();
      await act(async () => {
        await result.current.updateAsync({
          key,
          project: project.key,
          name: "created_table",
        });
      });

      expect(result.current.variant).toEqual("success");
      expect(result.current.data?.name).toEqual("created_table");
      expect(result.current.data?.project).toEqual(project.key);

      const retrieved = await client.tables.retrieve(key);
      expect(retrieved.name).toEqual("created_table");
    });

    it("should cache the created table for subsequent retrieves", async () => {
      const project = await client.projects.create({
        name: `store_project ${id.create()}`,
      });

      const { result: createResult } = renderHook(() => Table.useCreate(), {
        wrapper,
      });

      const key = uuid.create();
      await act(async () => {
        await createResult.current.updateAsync({
          key,
          project: project.key,
          name: "stored_table",
        });
      });

      const { result: retrieveResult } = await renderHookSuspended(
        () => Table.use({ key }),
        {
          wrapper,
        },
      );
      await waitFor(() => expect(retrieveResult.current).not.toBeNull());
      expect(retrieveResult.current?.name).toEqual("stored_table");
    });

    it("should initialize a 2x2 layout of empty text cells when rows and columns are empty", async () => {
      const project = await client.projects.create({
        name: `default_layout_project ${id.create()}`,
      });

      const { result } = renderHook(() => Table.useCreate(), { wrapper });

      const key = uuid.create();
      await act(async () => {
        await result.current.updateAsync({
          key,
          project: project.key,
          name: "default_layout_table",
        });
      });
      expect(result.current.variant).toEqual("success");

      const retrieved = await client.tables.retrieve(key);
      expect(retrieved.rows).toHaveLength(2);
      expect(retrieved.columns).toHaveLength(2);
      expect(retrieved.rows[0].cells).toHaveLength(2);
      expect(retrieved.rows[1].cells).toHaveLength(2);
      for (const { config: cell } of retrieved.rows.flatMap((r) => r.cells)) {
        expect(cell.variant).toEqual("text");
        if (cell.variant !== "text") continue;
        expect(cell.value).toEqual("");
        expect(cell.level).toEqual("h5");
      }
    });

    it("should not apply defaults when rows are provided", async () => {
      const project = await client.projects.create({
        name: `explicit_layout_project ${id.create()}`,
      });

      const { result } = renderHook(() => Table.useCreate(), { wrapper });

      const key = uuid.create();
      await act(async () => {
        await result.current.updateAsync({
          key,
          project: project.key,
          name: "explicit_layout",
          rows: [{ size: 40, cells: [{ key: "x", config: mkValue("psi") }] }],
          columns: [{ size: 80 }],
        });
      });
      expect(result.current.variant).toEqual("success");

      const retrieved = await client.tables.retrieve(key);
      expect(retrieved.rows).toHaveLength(1);
      expect(retrieved.columns).toHaveLength(1);
      expect(retrieved.rows[0].cells.map((c) => c.key)).toEqual(["x"]);
      expect(retrieved.rows[0].cells[0].config.variant).toEqual("readout");
    });

    it("should not commit the table when the server rejects the create", async () => {
      const key = uuid.create();
      const { result } = renderHook(() => Table.useCreate(), { wrapper });

      // A project key that names no project fails the create on the Core.
      await act(async () => {
        await result.current.updateAsync({
          key,
          project: uuid.create(),
          name: "rollback_table",
        });
      });
      expect(result.current.variant).toEqual("error");
      await expect(client.tables.retrieve(key)).rejects.toThrow(NotFoundError);
    });
  });

  describe("useRename", () => {
    it("should rename a table", async () => {
      const project = await client.projects.create({
        name: `rename_project ${id.create()}`,
      });
      const created = await client.tables.create({
        project: project.key,
        name: "original_name",
      });

      await expectRename(Table, wrapper, created.key, "original_name", "renamed_table");

      const retrieved = await client.tables.retrieve(created.key);
      expect(retrieved.name).toEqual("renamed_table");
    });

    it("should update cached table after rename", async () => {
      const project = await client.projects.create({
        name: `rename_cache_project ${id.create()}`,
      });
      const created = await client.tables.create({
        project: project.key,
        name: "cache_original",
      });

      const { result } = await renderHookSuspended(
        () => ({
          retrieve: Table.use({ key: created.key }),
          rename: Table.useRename(),
        }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.retrieve).not.toBeNull());

      await act(async () => {
        await result.current.rename.updateAsync({
          key: created.key,
          name: "cache_renamed",
        });
      });

      await waitFor(() => {
        expect(result.current.retrieve?.name).toEqual("cache_renamed");
      });
    });
  });

  describe("useDelete", () => {
    it("should delete a single table", async () => {
      const project = await client.projects.create({
        name: `delete_project ${id.create()}`,
      });
      const created = await client.tables.create({
        project: project.key,
        name: "delete_single",
      });

      const { result } = renderHook(() => Table.useDelete(), { wrapper });

      await act(async () => {
        await result.current.updateAsync(created.key);
      });
      expect(result.current.variant).toEqual("success");
      await expect(client.tables.retrieve(created.key)).rejects.toThrow(NotFoundError);
    });

    it("should delete multiple tables", async () => {
      const project = await client.projects.create({
        name: `delete_multi_project ${id.create()}`,
      });
      const created1 = await client.tables.create({
        project: project.key,
        name: "delete_multi_1",
      });
      const created2 = await client.tables.create({
        project: project.key,
        name: "delete_multi_2",
      });

      const { result } = renderHook(() => Table.useDelete(), { wrapper });

      await act(async () => {
        await result.current.updateAsync([created1.key, created2.key]);
      });

      expect(result.current.variant).toEqual("success");

      await expect(client.tables.retrieve(created1.key)).rejects.toThrow(NotFoundError);
      await expect(client.tables.retrieve(created2.key)).rejects.toThrow(NotFoundError);
    });
  });

  describe("useDispatch", () => {
    const createTable = async () => {
      const proj = await client.projects.create({
        name: `dispatch_ws_${uuid.create()}`,
      });
      return await client.tables.create({
        project: proj.key,
        name: "dispatch_test",
        rows: [
          { key: "r0", size: 36, cells: [textCell("a", "A"), textCell("b", "B")] },
        ],
        columns: [
          { key: "c0", size: 80 },
          { key: "c1", size: 100 },
        ],
      });
    };

    // Renders a new table with its dispatch, undo, and redo hooks, and waits for it.
    const renderDispatch = async () => {
      const created = await createTable();
      const { result } = await renderHookSuspended(
        () => ({
          retrieve: Table.use({ key: created.key }),
          dispatch: Table.useDispatch(),
          undo: Table.useUndo({ key: created.key }),
          redo: Table.useRedo({ key: created.key }),
        }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.retrieve).not.toBeNull());
      return { created, result };
    };

    it("should apply a dispatched action and update the cached table", async () => {
      const created = await createTable();
      const { result } = await renderHookSuspended(
        () => ({
          retrieve: Table.use({ key: created.key }),
          dispatch: Table.useDispatch(),
        }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.retrieve).not.toBeNull());
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [table.set({ path: ["name"], value: "after_dispatch" })],
        });
      });
      await waitFor(() =>
        expect(result.current.retrieve?.name).toEqual("after_dispatch"),
      );
    });

    it("should restore prior state after a set_cell dispatch is undone", async () => {
      const { created, result } = await renderDispatch();
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [
            table.setCell({
              cell: { key: "a", config: mkValue("psi") },
            }),
          ],
        });
      });
      await waitFor(() =>
        expect(configOf(result.current.retrieve, "a")?.variant).toEqual("readout"),
      );
      await act(async () => result.current.undo.undo());
      await waitFor(() => {
        expect(configOf(result.current.retrieve, "a")).toMatchObject({
          variant: "text",
          value: "A",
        });
      });
    });

    it("should undo and redo a line drawn over a neighbor's in one step", async () => {
      const { created, result } = await renderDispatch();
      const thin = table.lineZ.parse({});
      const thick = table.lineZ.parse({ width: 4 });
      const lines = () =>
        result.current.retrieve?.rows[0].cells.map(({ borders }) => borders);
      const draw = async (actions: table.Action[]) =>
        await act(async () => {
          await result.current.dispatch.dispatchAsync({ key: created.key, actions });
        });
      const path = (cell: string) => ["rows", "r0", "cells", cell, "borders"];
      await draw([table.set({ path: [...path("b"), "left"], value: thin })]);
      await waitFor(() => expect(lines()).toEqual([{}, { left: thin }]));
      await draw([
        table.set({ path: [...path("a"), "right"], value: thick }),
        table.remove({ path: path("b"), key: "left" }),
      ]);
      await waitFor(() => expect(lines()).toEqual([{ right: thick }, {}]));
      await act(async () => result.current.undo.undo());
      await waitFor(() => expect(lines()).toEqual([{}, { left: thin }]));
      await act(async () => result.current.redo.redo());
      await waitFor(() => expect(lines()).toEqual([{ right: thick }, {}]));
    });

    it("should keep what two people change in one cell at the same time", async () => {
      const { created, result } = await renderDispatch();
      const path = ["rows", "r0", "cells", "a"];
      const line = table.lineZ.parse({ width: 2 });
      const other = createTestClient();
      await other.tables.retrieve({ key: created.key });
      await act(async () => {
        await Promise.all([
          result.current.dispatch.dispatchAsync({
            key: created.key,
            actions: [table.set({ path: [...path, "borders", "top"], value: line })],
          }),
          other.tables.dispatch(created.key, [
            table.set({
              path: [...path, "fill_color"],
              value: { type: "fixed", value: "#ff0000" },
            }),
            table.set({ path: [...path, "config", "value"], value: "Theirs" }),
          ]),
        ]);
      });
      await waitFor(() => {
        const [cell] = result.current.retrieve?.rows[0].cells ?? [];
        expect(cell).toMatchObject({
          config: { value: "Theirs" },
          fillColor: { type: "fixed" },
          borders: { top: line },
        });
      });
    });

    it("should re-apply a set_cell dispatch after undo and redo", async () => {
      const { created, result } = await renderDispatch();
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [
            table.setCell({
              cell: { key: "a", config: mkValue("psi") },
            }),
          ],
        });
      });
      await waitFor(() =>
        expect(configOf(result.current.retrieve, "a")?.variant).toEqual("readout"),
      );
      await act(async () => result.current.undo.undo());
      await waitFor(() =>
        expect(configOf(result.current.retrieve, "a")?.variant).toEqual("text"),
      );
      await act(async () => result.current.redo.redo());
      await waitFor(() => {
        expect(configOf(result.current.retrieve, "a")).toMatchObject({
          variant: "readout",
          units: "psi",
        });
      });
    });

    it("should coalesce successive set_cell dispatches on the same cell into one undo step", async () => {
      const { created, result } = await renderDispatch();
      // Sent at once: a wait for each round trip can outlast the coalesce window.
      await act(async () => {
        await Promise.all(
          ["A1", "A2", "A3"].map((value) =>
            result.current.dispatch.dispatchAsync({
              key: created.key,
              actions: [table.setCell({ cell: { key: "a", config: mkText(value) } })],
            }),
          ),
        );
      });
      await waitFor(() =>
        expect(configOf(result.current.retrieve, "a")).toMatchObject({ value: "A3" }),
      );
      await act(async () => result.current.undo.undo());
      await waitFor(() =>
        expect(configOf(result.current.retrieve, "a")).toMatchObject({ value: "A" }),
      );
    });

    it("should not coalesce set_cell dispatches across different cells", async () => {
      const { created, result } = await renderDispatch();
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [
            table.setCell({
              cell: { key: "a", config: mkText("A1") },
            }),
          ],
        });
      });
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [
            table.setCell({
              cell: { key: "b", config: mkText("B1") },
            }),
          ],
        });
      });
      await waitFor(() => {
        expect(configOf(result.current.retrieve, "a")).toMatchObject({ value: "A1" });
        expect(configOf(result.current.retrieve, "b")).toMatchObject({ value: "B1" });
      });
      await act(async () => result.current.undo.undo());
      await waitFor(() => {
        expect(configOf(result.current.retrieve, "a")).toMatchObject({ value: "A1" });
        expect(configOf(result.current.retrieve, "b")).toMatchObject({ value: "B" });
      });
    });

    it("should coalesce successive resize_row dispatches under the resize kind", async () => {
      const { created, result } = await renderDispatch();
      // Sent at once: a wait for each round trip can outlast the coalesce window.
      await act(async () => {
        await Promise.all(
          [40, 50, 60].map((size) =>
            result.current.dispatch.dispatchAsync({
              key: created.key,
              actions: [table.resizeRow({ key: "r0", size })],
            }),
          ),
        );
      });
      await waitFor(() => expect(result.current.retrieve?.rows[0].size).toEqual(60));
      await act(async () => result.current.undo.undo());
      await waitFor(() => expect(result.current.retrieve?.rows[0].size).toEqual(36));
    });
  });

  describe("useEnsure", () => {
    const loadTable = async (
      Wrapper: FC<PropsWithChildren>,
      key: table.Key,
    ): Promise<void> => {
      await renderResolved(() => Table.useEnsure({ key }), Wrapper);
    };

    it("populates the cache so downstream selectors resolve", async () => {
      const proj = await client.projects.create({
        name: `ensure_ws_${uuid.create()}`,
      });
      const created = await client.tables.create({
        project: proj.key,
        name: "ensure_test",
        rows: [{ size: 30, cells: [textCell("a", "A")] }],
        columns: [{ size: 80 }],
      });
      await loadTable(wrapper, created.key);
      const { result } = renderHook(() => Table.useName({ key: created.key }), {
        wrapper,
      });
      expect(result.current).toEqual("ensure_test");
    });

    it("does not suspend when the table is already in the store", async () => {
      const proj = await client.projects.create({
        name: `fastpath_ws_${uuid.create()}`,
      });
      const created = await client.tables.create({
        project: proj.key,
        name: "fastpath_test",
        rows: [{ size: 30, cells: [textCell("a", "A")] }],
        columns: [{ size: 80 }],
      });
      await loadTable(wrapper, created.key);

      // With the store warm, the fast-path resolves without suspending.
      await expectNoSuspend(() => Table.useEnsure({ key: created.key }), wrapper);
    });
  });

  describe("selectors", () => {
    const createTable = async () => {
      const proj = await client.projects.create({
        name: `selector_ws_${uuid.create()}`,
      });
      return await client.tables.create({
        project: proj.key,
        name: "selector_test",
        rows: [
          { key: "r0", size: 30, cells: [textCell("a", "A"), textCell("b", "B")] },
          { key: "r1", size: 40, cells: [textCell("c", "C"), textCell("d", "D")] },
        ],
        columns: [
          { key: "c0", size: 80 },
          { key: "c1", size: 100 },
        ],
      });
    };

    const loadAndSelect = async <T>(
      key: table.Key,
      hook: () => T,
    ): Promise<ReturnType<typeof renderHook<T, unknown>>> => {
      const retrieve = await renderHookSuspended(() => Table.use({ key }), {
        wrapper,
      });
      await waitFor(() => expect(retrieve.result.current).toBeDefined());
      return renderHook(hook, { wrapper });
    };

    it("useName returns the table's name and updates after a rename", async () => {
      const created = await createTable();
      const { result } = await loadAndSelect(created.key, () => ({
        name: Table.useName({ key: created.key }),
        rename: Table.useRename(),
      }));
      expect(result.current.name).toEqual("selector_test");
      await act(async () => {
        await result.current.rename.updateAsync({
          key: created.key,
          name: "selector_renamed",
        });
      });
      await waitFor(() => expect(result.current.name).toEqual("selector_renamed"));
    });

    it("useRows returns the table's rows and updates after addRow", async () => {
      const created = await createTable();
      const { result } = await loadAndSelect(created.key, () => ({
        rows: Table.useRows({ key: created.key }),
        dispatch: Table.useDispatch(),
      }));
      expect(result.current.rows).toHaveLength(2);
      expect(result.current.rows[0].cells).toEqual(["a", "b"]);
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [
            table.addRow({
              index: 2,
              size: 50,
              cells: [
                { key: "e", config: mkText("E") },
                { key: "f", config: mkText("F") },
              ],
            }),
          ],
        });
      });
      await waitFor(() => {
        expect(result.current.rows).toHaveLength(3);
        expect(result.current.rows[2].cells).toEqual(["e", "f"]);
      });
    });

    it("useRows keeps its reference when only a cell config changes", async () => {
      const created = await createTable();
      const { result } = await loadAndSelect(created.key, () => ({
        rows: Table.useRows({ key: created.key }),
        cell: Table.useCell({ key: created.key, row: "r0", cellKey: "a" }),
        dispatch: Table.useDispatch(),
      }));
      const initial = result.current.rows;
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [table.setCell({ cell: { key: "a", config: mkValue("psi") } })],
        });
      });
      await waitFor(() => expect(result.current.cell?.config.variant).toBe("readout"));
      expect(result.current.rows).toBe(initial);
    });

    it("useColumns returns the table's columns and updates after a resize", async () => {
      const created = await createTable();
      const { result } = await loadAndSelect(created.key, () => ({
        columns: Table.useColumns({ key: created.key }),
        dispatch: Table.useDispatch(),
      }));
      expect(result.current.columns).toHaveLength(2);
      expect(result.current.columns[0].size).toEqual(80);
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [table.resizeCol({ key: "c0", size: 200 })],
        });
      });
      await waitFor(() => expect(result.current.columns[0].size).toEqual(200));
    });

    it("useCell returns the cell for a known key and updates after setCell", async () => {
      const created = await createTable();
      const { result } = await loadAndSelect(created.key, () => ({
        cell: Table.useCell({ key: created.key, row: "r0", cellKey: "a" }),
        dispatch: Table.useDispatch(),
      }));
      const initial = result.current.cell?.config;
      expect(initial?.variant).toEqual("text");
      if (initial?.variant === "text") expect(initial.value).toEqual("A");
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [
            table.setCell({
              cell: { key: "a", config: mkValue("psi") },
            }),
          ],
        });
      });
      await waitFor(() => {
        const next = result.current.cell?.config;
        expect(next?.variant).toEqual("readout");
        if (next?.variant === "readout") expect(next.units).toEqual("psi");
      });
    });

    it("useFormats keeps its reference when only a cell config changes", async () => {
      const created = await createTable();
      const { result } = await loadAndSelect(created.key, () => ({
        formats: Table.useFormats({ key: created.key }),
        cell: Table.useCell({ key: created.key, row: "r0", cellKey: "a" }),
        dispatch: Table.useDispatch(),
      }));
      const write = async (actions: table.Action[]) =>
        await act(
          async () =>
            await result.current.dispatch.dispatchAsync({ key: created.key, actions }),
        );
      const initial = result.current.formats;
      await write([table.setCell({ cell: { key: "a", config: mkValue("psi") } })]);
      await waitFor(() => expect(result.current.cell?.config.variant).toBe("readout"));
      expect(result.current.formats).toBe(initial);
      const fill = { type: "fixed", value: color.construct("#ff0000") } as const;
      await write(Table.setFill(initial, ["a", "d"], fill));
      await waitFor(() =>
        expect(
          result.current.formats.map((r) => r.cells.map((c) => c.fillColor)),
        ).toEqual([
          [fill, undefined],
          [undefined, fill],
        ]),
      );
      expect(result.current.cell?.fillColor).toEqual(fill);
      await write(Table.setFill(result.current.formats, ["a", "b"]));
      await waitFor(() => expect(result.current.cell?.fillColor).toBeUndefined());
      expect(Table.setFill(result.current.formats, ["a", "b"])).toEqual([]);
    });

    it("useGridlines returns the setting and updates after an edit", async () => {
      const created = await createTable();
      const { result } = await loadAndSelect(created.key, () => ({
        gridlines: Table.useGridlines({ key: created.key }),
        dispatch: Table.useDispatch(),
      }));
      expect(result.current.gridlines).toBe("always");
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [Table.setGridlines("never")],
        });
      });
      await waitFor(() => expect(result.current.gridlines).toBe("never"));
    });

    it("useCell returns undefined for an unknown cell key", async () => {
      const created = await createTable();
      const { result } = await loadAndSelect(created.key, () =>
        Table.useCell({ key: created.key, row: "r0", cellKey: "ghost" }),
      );
      expect(result.current).toBeUndefined();
    });

    it("useCells returns the requested cells keyed by id", async () => {
      const created = await createTable();
      const { result } = await loadAndSelect(created.key, () =>
        Table.useCells({ key: created.key, cellKeys: ["a", "c"] }),
      );
      expect(Array.from(result.current.keys())).toEqual(["a", "c"]);
      const a = result.current.get("a");
      const c = result.current.get("c");
      if (a?.variant === "text") expect(a.value).toEqual("A");
      if (c?.variant === "text") expect(c.value).toEqual("C");
    });

    it("useCells omits missing keys without throwing", async () => {
      const created = await createTable();
      const { result } = await loadAndSelect(created.key, () =>
        Table.useCells({ key: created.key, cellKeys: ["a", "ghost", "c"] }),
      );
      expect(Array.from(result.current.keys())).toEqual(["a", "c"]);
      expect(result.current.has("ghost")).toBe(false);
    });

    it("useCells returns an empty map when cellKeys is empty", async () => {
      const created = await createTable();
      const { result } = await loadAndSelect(created.key, () =>
        Table.useCells({ key: created.key, cellKeys: [] }),
      );
      expect(result.current.size).toBe(0);
    });

    it("useCells keeps its reference when an unrelated cell changes", async () => {
      const created = await createTable();
      const { result } = await loadAndSelect(created.key, () => ({
        cells: Table.useCells({ key: created.key, cellKeys: ["a", "b"] }),
        dispatch: Table.useDispatch(),
      }));
      const initial = result.current.cells;
      expect(initial.size).toBe(2);
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [
            table.setCell({
              cell: { key: "c", config: mkValue("psi") },
            }),
          ],
        });
      });
      expect(result.current.cells).toBe(initial);
    });

    it("useCells returns a new map when one of the requested cells changes", async () => {
      const created = await createTable();
      const { result } = await loadAndSelect(created.key, () => ({
        cells: Table.useCells({ key: created.key, cellKeys: ["a", "b"] }),
        dispatch: Table.useDispatch(),
      }));
      const initial = result.current.cells;
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [
            table.setCell({
              cell: { key: "a", config: mkValue("psi") },
            }),
          ],
        });
      });
      await waitFor(() => {
        expect(result.current.cells).not.toBe(initial);
        expect(result.current.cells.get("a")?.variant).toEqual("readout");
      });
    });

    it("useCellPosition returns the grid coordinates of a known cell and null for an unknown one", async () => {
      const created = await createTable();
      const { result } = await loadAndSelect(created.key, () => ({
        a: Table.useCellPosition({ key: created.key, cellKey: "a" }),
        d: Table.useCellPosition({ key: created.key, cellKey: "d" }),
        ghost: Table.useCellPosition({ key: created.key, cellKey: "ghost" }),
      }));
      expect(result.current.a).toEqual({ x: 0, y: 0 });
      expect(result.current.d).toEqual({ x: 1, y: 1 });
      expect(result.current.ghost).toBeNull();
    });

    it("useCellPosition updates when a row is inserted above the cell", async () => {
      const created = await createTable();
      const { result } = await loadAndSelect(created.key, () => ({
        a: Table.useCellPosition({ key: created.key, cellKey: "a" }),
        dispatch: Table.useDispatch(),
      }));
      expect(result.current.a).toEqual({ x: 0, y: 0 });
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [
            table.addRow({
              index: 0,
              size: 30,
              cells: [
                { key: "x", config: mkText() },
                { key: "y", config: mkText() },
              ],
            }),
          ],
        });
      });
      await waitFor(() => expect(result.current.a).toEqual({ x: 0, y: 1 }));
    });
  });

  describe("useCellForm", () => {
    const remote = createTestClient();

    beforeEach(async () => await waitForStreamLive(client.connection));

    afterEach(() => {
      vi.restoreAllMocks();
    });

    const createTable = async () => {
      const proj = await client.projects.create({ name: `cell_form_${uuid.create()}` });
      return await client.tables.create({
        project: proj.key,
        name: "cell_form_test",
        rows: [
          { key: "r0", size: 36, cells: [textCell("a", "A"), textCell("b", "B")] },
        ],
        columns: [
          { key: "c0", size: 80 },
          { key: "c1", size: 100 },
        ],
      });
    };

    const renderForm = async (key: table.Key) =>
      await renderHookSuspended(
        ({ cellKey }: { cellKey: string }) => Table.useCellForm({ key, cellKey }),
        { wrapper, initialProps: { cellKey: "a" } },
      );

    // A fresh client reads the Core. A streaming client's cache can lag a dispatch.
    const fetchStoredCell = async (
      key: table.Key,
      cellKey: string,
    ): Promise<table.CellConfig | undefined> =>
      configOf(await createTestClient().tables.retrieve({ key }), cellKey);

    it("should show the cell's config", async () => {
      const created = await createTable();
      const { result } = await renderForm(created.key);
      expect(result.current.form.value()).toMatchObject({
        variant: "text",
        value: "A",
      });
    });

    it("should send an edit as a path action into the cell's config", async () => {
      const created = await createTable();
      const { result } = await renderForm(created.key);
      const send = spyOnSend(client);
      act(() => result.current.form.set(path.value, "Pressure"));
      await act(async () => expect(await result.current.flush()).toBe(true));
      const [req] = dispatchesTo(send, "/table/dispatch", created.key);
      expect(req).toMatchObject({
        actions: [
          {
            type: "set",
            set: {
              path: ["rows", "r0", "cells", "a", "config", "value"],
              value: "Pressure",
            },
          },
        ],
      });
      expect(await fetchStoredCell(created.key, "a")).toMatchObject({
        value: "Pressure",
      });
    });

    it("should show a remote edit to the cell", async () => {
      const created = await createTable();
      const { result } = await renderForm(created.key);
      await remote.tables.retrieve({ key: created.key });
      await act(async () => {
        await remote.tables.dispatch(
          created.key,
          table.set({
            path: ["rows", "r0", "cells", "a", "config", "value"],
            value: "Remote",
          }),
        );
      });
      await waitFor(() =>
        expect(result.current.form.get(path.value).value).toBe("Remote"),
      );
    });

    it("should edit the new cell when the cell key changes", async () => {
      const created = await createTable();
      const { result, rerender } = await renderForm(created.key);
      rerender({ cellKey: "b" });
      expect(result.current.form.get(path.value).value).toBe("B");
      act(() => result.current.form.set(path.value, "Temperature"));
      await act(async () => expect(await result.current.flush()).toBe(true));
      expect(await fetchStoredCell(created.key, "b")).toMatchObject({
        value: "Temperature",
      });
      expect(await fetchStoredCell(created.key, "a")).toMatchObject({ value: "A" });
    });
  });
});

describe("findCellPosition", () => {
  const rows: Table.RowLayout[] = [
    { key: "r0", size: 30, cells: ["a", "b", "c"] },
    { key: "r1", size: 30, cells: ["d", "e", "f"] },
  ];

  it("returns the (x, y) coordinates of a known cell", () => {
    expect(Table.findCellPosition(rows, "a")).toEqual({ x: 0, y: 0 });
    expect(Table.findCellPosition(rows, "e")).toEqual({ x: 1, y: 1 });
    expect(Table.findCellPosition(rows, "f")).toEqual({ x: 2, y: 1 });
  });

  it("returns null when the cell is absent from every row", () => {
    expect(Table.findCellPosition(rows, "ghost")).toBeNull();
  });

  it("returns null for empty rows", () => {
    expect(Table.findCellPosition([], "a")).toBeNull();
  });
});

describe("nextCellPosition", () => {
  const rows: Table.RowLayout[] = [
    { key: "r0", size: 30, cells: ["a", "b"] },
    { key: "r1", size: 30, cells: ["c", "d"] },
  ];

  it("steps forward within a row", () => {
    expect(Table.nextCellPosition(rows, { x: 0, y: 0 }, 1)).toEqual({ x: 1, y: 0 });
  });

  it("wraps forward to the start of the next row at row-end", () => {
    expect(Table.nextCellPosition(rows, { x: 1, y: 0 }, 1)).toEqual({ x: 0, y: 1 });
  });

  it("returns null when stepping forward past the last cell", () => {
    expect(Table.nextCellPosition(rows, { x: 1, y: 1 }, 1)).toBeNull();
  });

  it("steps backward within a row", () => {
    expect(Table.nextCellPosition(rows, { x: 1, y: 1 }, -1)).toEqual({ x: 0, y: 1 });
  });

  it("wraps backward to the end of the previous row at row-start", () => {
    expect(Table.nextCellPosition(rows, { x: 0, y: 1 }, -1)).toEqual({ x: 1, y: 0 });
  });

  it("returns null when stepping backward past the first cell", () => {
    expect(Table.nextCellPosition(rows, { x: 0, y: 0 }, -1)).toBeNull();
  });

  it("returns null when pos's row is out of range", () => {
    expect(Table.nextCellPosition(rows, { x: 0, y: 5 }, 1)).toBeNull();
  });

  it("skips empty neighbor rows when wrapping", () => {
    const ragged: Table.RowLayout[] = [
      { key: "r0", size: 30, cells: ["a"] },
      { key: "r1", size: 30, cells: [] },
    ];
    expect(Table.nextCellPosition(ragged, { x: 0, y: 0 }, 1)).toBeNull();
  });
});

describe("blockOf", () => {
  const rows = [
    { key: "r0", size: 0, cells: ["a", "b", "c"] },
    { key: "r1", size: 0, cells: ["d", "e", "f"] },
  ];

  it("returns the corners of cells that fill a block, in any order", () => {
    expect(Table.blockOf(rows, ["f", "b", "e", "c"])).toEqual({
      start: { x: 1, y: 0 },
      end: { x: 2, y: 1 },
    });
  });

  it("returns one cell as a block", () => {
    expect(Table.blockOf(rows, ["e"])).toEqual({
      start: { x: 1, y: 1 },
      end: { x: 1, y: 1 },
    });
  });

  it.each([
    ["cells with a gap", ["a", "c"]],
    ["cells with a corner missing", ["a", "b", "d"]],
    ["no cells", []],
    ["cells that the table does not have", ["z"]],
  ])("returns null for %s", (_, cells) => {
    expect(Table.blockOf(rows, cells)).toBeNull();
  });
});

describe("cellsInRegion", () => {
  const rows: Table.RowLayout[] = [
    { key: "r0", size: 30, cells: ["a", "b", "c"] },
    { key: "r1", size: 30, cells: ["d", "e", "f"] },
    { key: "r2", size: 30, cells: ["g", "h", "i"] },
  ];

  it("returns the inclusive rectangle of cell keys", () => {
    expect(Table.cellsInRegion(rows, { x: 0, y: 0 }, { x: 1, y: 1 })).toEqual([
      "a",
      "b",
      "d",
      "e",
    ]);
  });

  it("normalizes start and end so order does not matter", () => {
    expect(Table.cellsInRegion(rows, { x: 2, y: 2 }, { x: 1, y: 1 })).toEqual([
      "e",
      "f",
      "h",
      "i",
    ]);
  });

  it("returns a single cell when start equals end", () => {
    expect(Table.cellsInRegion(rows, { x: 1, y: 1 }, { x: 1, y: 1 })).toEqual(["e"]);
  });

  it("skips rows past the bottom of the table", () => {
    expect(Table.cellsInRegion(rows, { x: 0, y: 0 }, { x: 0, y: 10 })).toEqual([
      "a",
      "d",
      "g",
    ]);
  });

  it("skips column slots past the right of a ragged row", () => {
    const ragged: Table.RowLayout[] = [
      { key: "r0", size: 30, cells: ["a", "b"] },
      { key: "r1", size: 30, cells: ["c"] },
    ];
    expect(Table.cellsInRegion(ragged, { x: 0, y: 0 }, { x: 1, y: 1 })).toEqual([
      "a",
      "b",
      "c",
    ]);
  });
});

// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import {
  createTestClient,
  dispatchesTo,
  spyOnSend,
  waitForStreamLive,
} from "@synnaxlabs/client/testutil";
import { deep, uuid } from "@synnaxlabs/x";
import { act, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Table } from "@/table";
import { createAsyncSynnaxWrapper, renderHookSuspended } from "@/testutil";

const client = createTestClient();

const path = deep.path<table.TextCellConfig>();

const textCell = (key: string, value: string): table.Cell => ({
  key,
  config: table.cellConfigZ.parse({ variant: "text", value }),
  borders: {},
});

describe("useCellForm", () => {
  const remote = createTestClient();
  let wrapper: FC<PropsWithChildren>;

  beforeEach(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
    await waitForStreamLive(client.connection);
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  const createTable = async () => {
    const proj = await client.projects.create({ name: `cell_form_${uuid.create()}` });
    return await client.tables.create({
      project: proj.key,
      name: "cell_form_test",
      rows: [{ key: "r0", size: 36, cells: [textCell("a", "A"), textCell("b", "B")] }],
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
  ): Promise<table.CellConfig | undefined> => {
    const { rows } = await createTestClient().tables.retrieve({ key });
    return rows[0].cells.find((c) => c.key === cellKey)?.config;
  };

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

  describe("the room of a setpoint", () => {
    const stepPath = deep.path<table.SetpointCellConfig>().step;
    const setpoint = (step?: number): table.SetpointCellConfig =>
      table.CELL_CONFIG_SCHEMAS.setpoint.parse({ variant: "setpoint", step });
    const WITH_STEP = Table.Cell.minWidthOf(setpoint(10));

    const renderSetpoint = async (size: number, step?: number) => {
      const { key } = await createTable();
      // An edit of this client would join the undo step under test.
      await remote.tables.retrieve({ key });
      await remote.tables.dispatch(key, [
        table.setCell({ cell: { key: "a", config: setpoint(step) } }),
        table.resizeCol({ key: "c0", size }),
      ]);
      return await renderHookSuspended(
        () => ({
          cell: Table.useCellForm({ key, cellKey: "a" }),
          columns: Table.useColumns({ key }),
          undo: Table.useUndo({ key }),
        }),
        { wrapper },
      );
    };

    it("should widen a column too narrow for the step buttons, as one undo step", async () => {
      const narrow = Table.Cell.minWidthOf(setpoint());
      const { result } = await renderSetpoint(narrow);
      act(() => result.current.cell.form.set(stepPath, 10));
      await waitFor(() => expect(result.current.columns[0].size).toBe(WITH_STEP));
      expect(result.current.columns[1].size).toBe(100);
      await act(async () => expect(await result.current.cell.flush()).toBe(true));
      await act(async () => result.current.undo.undo());
      await waitFor(() => expect(result.current.columns[0].size).toBe(narrow));
      expect(result.current.cell.form.get(stepPath, { optional: true })?.value).toBe(
        undefined,
      );
    });

    it("should widen a column too narrow for a larger size", async () => {
      const { result } = await renderSetpoint(WITH_STEP, 10);
      const { level } = deep.path<table.SetpointCellConfig>();
      act(() => result.current.cell.form.set(level, "h2"));
      const size = Table.Cell.minWidthOf({ ...setpoint(10), level: "h2" });
      expect(size).toBeGreaterThan(WITH_STEP);
      await waitFor(() => expect(result.current.columns[0].size).toBe(size));
    });

    it("should keep the width of a column with room for them", async () => {
      const { result } = await renderSetpoint(WITH_STEP + 1);
      act(() => result.current.cell.form.set(stepPath, 10));
      await act(async () => expect(await result.current.cell.flush()).toBe(true));
      expect(result.current.columns[0].size).toBe(WITH_STEP + 1);
    });

    it("should keep the width of a narrow column when the step goes", async () => {
      const narrow = Table.Cell.minWidthOf(setpoint()) - 100;
      const { result } = await renderSetpoint(narrow, 10);
      act(() => result.current.cell.form.set(stepPath, undefined));
      await act(async () => expect(await result.current.cell.flush()).toBe(true));
      expect(result.current.cell.form.get(stepPath, { optional: true })?.value).toBe(
        undefined,
      );
      expect(result.current.columns[0].size).toBe(narrow);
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

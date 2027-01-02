// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, waitFor } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Table } from "@/table";
import { createAsyncSynnaxWrapper, renderHookSuspended } from "@/testutil";

const client = createTestClient();

describe("useSingleDispatch", () => {
  it("should keep a merged cell whole when a column goes inside it", async () => {
    const { key: project } = await client.projects.create({ name: uniqueName("p") });
    const template = Table.Cell.defaultConfig("text");
    const { key } = await client.tables.create({
      project,
      name: "Merged",
      rows: [
        { cells: ["a", "b"].map((key) => ({ key, merge: "title", config: template })) },
      ],
      columns: [{}, {}],
    });
    const Synnax = await createAsyncSynnaxWrapper({ client });
    const wrapper = ({ children }: PropsWithChildren): ReactElement => (
      <Synnax>
        <Table.Suspended tableKey={key}>{children}</Table.Suspended>
      </Synnax>
    );
    const { result } = await renderHookSuspended(
      () => ({ read: Table.useRead(), dispatch: Table.useSingleDispatch() }),
      { wrapper },
    );
    const cellTemplate = { key: "new", config: template, borders: {} };
    act(() =>
      result.current.dispatch(table.addCol({ index: 1, size: 100, cellTemplate })),
    );
    const cells = result.current.read()?.rows[0].cells ?? [];
    expect(cells.map(({ merge }) => merge)).toEqual(["title", "title", "title"]);
  });

  it("should widen the columns too narrow for the steps that cells get, as one undo step", async () => {
    const setpoint = (step?: number): table.CellConfig =>
      table.cellConfigZ.parse({ variant: "setpoint", step });
    const { minWidthOf } = Table.Cell;
    const [narrow, wide] = [minWidthOf(setpoint()), minWidthOf(setpoint(10)) + 1];
    const { key: project } = await client.projects.create({ name: uniqueName("p") });
    const { key } = await client.tables.create({
      project,
      name: "Steps",
      rows: [{ cells: ["a", "b", "c"].map((key) => ({ key, config: setpoint() })) }],
      columns: [narrow, wide, narrow].map((size) => ({ size })),
    });
    const Synnax = await createAsyncSynnaxWrapper({ client });
    const wrapper = ({ children }: PropsWithChildren): ReactElement => (
      <Synnax>
        <Table.Suspended tableKey={key}>{children}</Table.Suspended>
      </Synnax>
    );
    const { result } = await renderHookSuspended(
      () => ({
        sizes: Table.useColumns({}).map(({ size }) => size),
        setChanged: Table.useSetChanged(),
        dispatch: Table.useSingleDispatch(),
        undo: Table.useUndo({}),
      }),
      { wrapper },
    );
    act(() => {
      const { dispatch, setChanged } = result.current;
      const change = { base: setpoint(), next: setpoint(10) };
      dispatch(setChanged(["a", "b"].map((key) => ({ key, ...change }))));
    });
    expect(result.current.sizes).toEqual([minWidthOf(setpoint(10)), wide, narrow]);
    await waitFor(() => expect(result.current.undo.canUndo).toBe(true));
    act(() => result.current.undo.undo());
    await waitFor(() => expect(result.current.sizes).toEqual([narrow, wide, narrow]));
  });
});

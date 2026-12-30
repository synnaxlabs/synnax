// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { table } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { type direction, id } from "@synnaxlabs/x";
import { act, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Table } from "@/table";
import { createAsyncSynnaxWrapper, renderHookSuspended } from "@/testutil";

const client = createTestClient();

describe("useFreeze", () => {
  // Four rows, "r0" to "r3", and three columns, "c0" to "c2".
  const setup = async (frozen: Partial<table.New> = {}) => {
    const project = await client.projects.create({ name: `freeze ${id.create()}` });
    const { key } = await client.tables.create({
      project: project.key,
      name: "freeze",
      rows: [0, 1, 2, 3].map((y) => ({
        key: `r${y}`,
        size: 36,
        cells: [0, 1, 2].map((x) => ({
          key: `${y}-${x}`,
          config: { variant: "text" as const },
        })),
      })),
      columns: [0, 1, 2].map((x) => ({ key: `c${x}`, size: 100 })),
      ...frozen,
    });
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = await renderHookSuspended(
      () => ({
        stored: Table.use({ key }),
        freeze: Table.useFreeze({ key }),
        undo: Table.useUndo({ key }),
      }),
      { wrapper },
    );
    await waitFor(() => expect(result.current.stored).toBeDefined());
    return {
      counts: () => result.current.freeze.count,
      most: () => result.current.freeze.most,
      stored: () => {
        const { frozenRow, frozenColumn } = result.current.stored ?? {};
        return { frozenRow, frozenColumn };
      },
      freeze: async (dir: direction.Direction, count: number) =>
        await act(async () => result.current.freeze.freeze(dir, count)),
      undo: async () => await act(async () => result.current.undo.undo()),
    };
  };

  it("should count up to the last frozen row and column", async () => {
    const { counts, most } = await setup({ frozenRow: "r1", frozenColumn: "c0" });
    expect(counts()).toEqual({ x: 1, y: 2 });
    expect(most()).toEqual({ x: 2, y: 3 });
  });

  it("should count none for a table with nothing frozen, or with a key that is gone", async () => {
    expect((await setup()).counts()).toEqual({ x: 0, y: 0 });
    const gone = await setup({ frozenRow: "gone", frozenColumn: "gone" });
    expect(gone.counts()).toEqual({ x: 0, y: 0 });
  });

  it("should store the last frozen row, and leave the columns", async () => {
    const { freeze, counts, stored } = await setup({ frozenColumn: "c1" });
    await freeze("y", 3);
    await waitFor(() => expect(counts()).toEqual({ x: 2, y: 3 }));
    expect(stored()).toEqual({ frozenRow: "r2", frozenColumn: "c1" });
  });

  it("should let every column scroll at zero, and undo that", async () => {
    const { freeze, stored, undo } = await setup({
      frozenRow: "r0",
      frozenColumn: "c1",
    });
    await freeze("x", 0);
    await waitFor(() =>
      expect(stored()).toEqual({ frozenRow: "r0", frozenColumn: undefined }),
    );
    await undo();
    await waitFor(() =>
      expect(stored()).toEqual({ frozenRow: "r0", frozenColumn: "c1" }),
    );
  });
});

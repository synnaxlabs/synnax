// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, table } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { DataType, id, location } from "@synnaxlabs/x";
import { act, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Table } from "@/table";
import { createAsyncSynnaxWrapper, renderHookSuspended } from "@/testutil";

const client = createTestClient();

const TOP_RIGHT: location.XY = { x: "right", y: "top" };

describe("useAlign", () => {
  // A row with a text, a number, a number beside its sparkline, and a button.
  const setup = async (cellKeys: string[], channel: channel.Key = 0) => {
    const project = await client.projects.create({ name: `align ${id.create()}` });
    const configs = {
      text: { variant: "text" },
      number: { variant: "readout" },
      spark: { variant: "readout", channel, sparkline: { visible: true } },
      button: { variant: "button" },
    };
    const { key } = await client.tables.create({
      project: project.key,
      name: "align",
      rows: [
        {
          key: "r0",
          size: 36,
          cells: Object.entries(configs).map(([key, config]) => ({
            key,
            config: table.cellConfigZ.parse(config),
            borders: {},
          })),
        },
      ],
      columns: Object.keys(configs).map((key) => ({ key, size: 100 })),
    });
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = await renderHookSuspended(
      () => ({
        stored: Table.use({ key }),
        align: Table.useAlign({ key, cellKeys }),
        undo: Table.useUndo({ key }),
      }),
      { wrapper },
    );
    await waitFor(() => expect(result.current.stored).toBeDefined());
    return {
      places: () => result.current.align.places,
      stored: () => result.current.stored?.rows[0].cells.map(({ align }) => align),
      align: async (change: Partial<location.XY>) =>
        await act(async () => result.current.align.align(change)),
      undo: async () => await act(async () => result.current.undo.undo()),
    };
  };

  it("should give the place that a cell with no alignment shows", async () => {
    const { places, stored } = await setup(["text", "number", "spark"]);
    expect(places()).toEqual([location.CENTER, location.CENTER, location.CENTER_LEFT]);
    expect(stored()).toEqual([undefined, undefined, undefined, undefined]);
  });

  it("should give the center for text, which hides its sparkline", async () => {
    const { key: channel } = await client.channels.create({
      name: id.create(),
      dataType: DataType.STRING,
      virtual: true,
    });
    const { places } = await setup(["spark"], channel);
    await waitFor(() => expect(places()).toEqual([location.CENTER]));
  });

  it("should keep the place of each cell on the other axis", async () => {
    const { places, align } = await setup(["text", "spark"]);
    await align({ y: "top" });
    const top = [
      { x: "center", y: "top" },
      { x: "left", y: "top" },
    ];
    await waitFor(() => expect(places()).toEqual(top));
    await align({ x: "right" });
    await waitFor(() => expect(places()).toEqual([TOP_RIGHT, TOP_RIGHT]));
  });

  it("should leave controls and the cells beside them alone", async () => {
    const { places, stored, align } = await setup(["text", "button"]);
    expect(places()).toHaveLength(1);
    await align(TOP_RIGHT);
    await waitFor(() =>
      expect(stored()).toEqual([TOP_RIGHT, undefined, undefined, undefined]),
    );
  });

  it("should come back in one undo", async () => {
    const { stored, align, undo } = await setup(["text", "number"]);
    await align(TOP_RIGHT);
    await waitFor(() =>
      expect(stored()).toEqual([TOP_RIGHT, TOP_RIGHT, undefined, undefined]),
    );
    await undo();
    await waitFor(() =>
      expect(stored()).toEqual([undefined, undefined, undefined, undefined]),
    );
  });
});

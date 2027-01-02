// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, table } from "@synnaxlabs/client";
import { Readout } from "@synnaxlabs/pluto";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Table } from "@/feature/table";
import { client, createCellRow, project } from "@/feature/table/testutil";
import { describeOpenTab, describePath, renderPane } from "@/platform/search/testutil";
import { createResource } from "@/platform/tree/testutil";

describeOpenTab({
  type: "table",
  noun: "table",
  resourceID: table.resourceID,
  listItems: Table.SEARCH_LIST_ITEMS,
});

describe("the pane of a table", () => {
  const createChannel = async (): Promise<channel.Channel> =>
    await client.channels.create({
      name: uniqueName("ch"),
      dataType: DataType.FLOAT32,
      virtual: true,
    });

  // Renders the pane of a table with one readout cell, whose sparkline draws the extra
  // channels.
  const renderCell = async (visible: boolean, count: number = 1) => {
    const value = await createChannel();
    const extras = await Promise.all(Array.from({ length: count }, createChannel));
    const { key, name } = await client.tables.create({
      project: await project(),
      name: uniqueName("table"),
      ...createCellRow({
        a: {
          variant: "readout",
          channel: value.key,
          sparkline: { visible, channels: extras.map(({ key }) => key) },
        },
      }),
    });
    await renderPane({
      client,
      listItem: Table.SEARCH_LIST_ITEMS.table,
      item: createResource(table.resourceID(key), name),
    });
    expect(await screen.findByText(value.name)).toBeTruthy();
    return extras.map(({ name }) => name);
  };

  it("should name the extra channels of a sparkline", async () => {
    const [extra] = await renderCell(true);
    expect(await screen.findByText(extra)).toBeTruthy();
  });

  it("should leave out the extra channels of a hidden sparkline", async () => {
    const [extra] = await renderCell(false);
    expect(screen.queryByText(extra)).toBeNull();
  });

  it("should leave out the extra channels that the sparkline does not draw", async () => {
    await renderCell(true, Readout.MAX_SPARKLINE_CHANNELS + 1);
    // The cell shows its own channel and four extra ones. The pane names four of them.
    expect(await screen.findByText("and 1 more")).toBeTruthy();
  });

  it("should name the channels that a control cell commands and shows", async () => {
    const [command, state] = await Promise.all([createChannel(), createChannel()]);
    const { key, name } = await client.tables.create({
      project: await project(),
      name: uniqueName("table"),
      ...createCellRow({
        a: {
          variant: "switch",
          commandChannel: command.key,
          stateChannel: state.key,
        },
      }),
    });
    await renderPane({
      client,
      listItem: Table.SEARCH_LIST_ITEMS.table,
      item: createResource(table.resourceID(key), name),
    });
    const controls = await screen.findByText("Controls");
    const reads = await screen.findByText("Reads");
    expect(await screen.findByText(command.name)).toBeTruthy();
    expect(await screen.findByText(state.name)).toBeTruthy();
    expect(controls.parentElement?.textContent).toContain(command.name);
    expect(reads.parentElement?.textContent).toContain(state.name);
  });
});

describePath({
  type: "table",
  resourceID: table.resourceID,
  listItems: Table.SEARCH_LIST_ITEMS,
  create: async (client, args, project) =>
    await client.tables.create({ ...args, project }),
});

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, table } from "@synnaxlabs/client";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Table } from "@/feature/table";
import { client, createCellRow, project } from "@/feature/table/testutil";
import { describeOpenTab, renderPane } from "@/platform/search/testutil";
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

  // Renders the pane of a table with one value cell, whose sparkline draws an extra
  // channel.
  const renderCell = async (visible: boolean) => {
    const [value, extra] = await Promise.all([createChannel(), createChannel()]);
    const { key, name } = await client.tables.create({
      project: await project(),
      name: uniqueName("table"),
      ...createCellRow({
        a: {
          variant: "value",
          channel: value.key,
          sparkline: { visible, channels: [extra.key] },
        },
      }),
    });
    await renderPane({
      client,
      listItem: Table.SEARCH_LIST_ITEMS.table,
      item: createResource(table.resourceID(key), name),
    });
    expect(await screen.findByText(value.name)).toBeTruthy();
    return extra;
  };

  it("should name the extra channels of a sparkline", async () => {
    const extra = await renderCell(true);
    expect(await screen.findByText(extra.name)).toBeTruthy();
  });

  it("should leave out the extra channels of a hidden sparkline", async () => {
    const extra = await renderCell(false);
    expect(screen.queryByText(extra.name)).toBeNull();
  });
});

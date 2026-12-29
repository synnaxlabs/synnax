// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";

import { aether } from "@/aether/aether";
import { Table } from "@/table";
import { table } from "@/table/aether";
import { createAsyncSynnaxWrapper, renderResolved } from "@/testutil";

// Stands in for the worker-side table, which needs a canvas to draw on.
class TableStub extends aether.Composite<typeof table.tableStateZ> {
  static readonly TYPE = table.Table.TYPE;
  override schema = table.tableStateZ;
}

const client = createTestClient();

const renderTable = async () => {
  const project = await client.projects.create({ name: uniqueName("project") });
  const { key } = await client.tables.create({
    project: project.key,
    name: uniqueName("table"),
  });
  const wrapper = await createAsyncSynnaxWrapper({
    client,
    additionalRegistry: { [TableStub.TYPE]: TableStub },
  });
  await renderResolved(() => Table.useEnsure({ key }), wrapper);
  render(
    <Table.Suspended tableKey={key}>
      <Table.Table editable visible />
    </Table.Suspended>,
    { wrapper },
  );
  await screen.findAllByRole("textbox");
};

describe("Table", () => {
  it.each([
    { index: 0, limit: "Up to 100 columns" },
    { index: 1, limit: "Up to 100 rows" },
  ])("should show '$limit' on a hover of the count field", async ({ index, limit }) => {
    const project = await client.projects.create({ name: uniqueName("project") });
    const { key } = await client.tables.create({
      project: project.key,
      name: uniqueName("table"),
    });
    const wrapper = await createAsyncSynnaxWrapper({
      client,
      additionalRegistry: { [TableStub.TYPE]: TableStub },
    });
    await renderResolved(() => Table.useEnsure({ key }), wrapper);
    render(
      <Table.Suspended tableKey={key}>
        <Table.Table editable visible />
      </Table.Suspended>,
      { wrapper },
    );
    const fields = await screen.findAllByRole("textbox");
    fireEvent.pointerOver(fields[index], { pointerType: "mouse" });
    expect((await screen.findByRole("tooltip")).textContent).toBe(limit);
  });
});

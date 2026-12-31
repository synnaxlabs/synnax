// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { query, table } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { waitFor } from "@testing-library/react";
import { assert, describe, expect, it } from "vitest";

import { Table } from "@/feature/table";

const client = createTestClient();

describe("Table.TABS restore", () => {
  it("should restore a deleted table into its own project", async () => {
    const { restore } = Table.TABS[table.TYPE_RESOURCE_ID.type];
    assert(restore != null);
    const { key: project } = await client.projects.create({
      name: uniqueName("project"),
    });
    const created = await client.tables.create({
      project,
      name: uniqueName("table"),
    });
    await client.tables.retrieve(created.key);
    await client.tables.delete(created.key);
    await waitFor(() =>
      expect(query.Deleted.matches(client.tables.watch(created.key).getCached())).toBe(
        true,
      ),
    );
    await restore({ client, resource: table.resourceID(created.key) });
    const restored = await createTestClient().tables.retrieve(created.key);
    expect(restored.project).toEqual(project);
  });

  it("should restore a deleted table of more than 4 MiB", async () => {
    const { restore } = Table.TABS[table.TYPE_RESOURCE_ID.type];
    assert(restore != null);
    // The connection check brings the limits of the Core.
    await client.connect();
    const { key: project } = await client.projects.create({
      name: uniqueName("project"),
    });
    const value = "x".repeat(5 << 20);
    const { key } = await client.tables.create({
      project,
      name: uniqueName("table"),
      rows: [
        {
          key: id.create(),
          size: 36,
          cells: [{ key: id.create(), config: { variant: "text", value } }],
        },
      ],
      columns: [{ key: id.create(), size: 80 }],
    });
    await client.tables.retrieve(key);
    await client.tables.delete(key);
    await waitFor(() =>
      expect(query.Deleted.matches(client.tables.watch(key).getCached())).toBe(true),
    );
    await restore({ client, resource: table.resourceID(key) });
    const { rows } = await createTestClient().tables.retrieve(key);
    expect(rows[0].cells[0].config).toMatchObject({ variant: "text", value });
  });

  it("should number a restored table whose name another one took", async () => {
    const { restore } = Table.TABS[table.TYPE_RESOURCE_ID.type];
    assert(restore != null);
    const { key: project } = await client.projects.create({ name: uniqueName("to") });
    const { key } = await client.tables.create({ project, name: "taken" });
    await client.tables.retrieve(key);
    await client.tables.delete(key);
    await waitFor(() =>
      expect(query.Deleted.matches(client.tables.watch(key).getCached())).toBe(true),
    );
    await client.tables.create({ project, name: "taken" });
    await restore({ client, resource: table.resourceID(key) });
    const restored = await createTestClient().tables.retrieve(key);
    expect(restored.name).toEqual("taken (1)");
  });
});

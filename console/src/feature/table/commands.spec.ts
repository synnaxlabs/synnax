// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { RoleClients } from "@synnaxlabs/client/testutil";
import { describe, expect, it } from "vitest";

import { renderPalette } from "@/feature/command/testutil";
import { Table } from "@/feature/table";
import { client, project } from "@/feature/table/testutil";
import { expectOffered, expectWithheld } from "@/platform/command/testutil";
import { createActiveState } from "@/platform/project/testutil";
import { Session } from "@/session";
import { resolveFocusedTab } from "@/testutil";

const roles = new RoleClients(client);

describe("Table Commands", () => {
  it("creates a table on the server and opens it as a tab", async () => {
    const proj = await client.projects.retrieve(await project());
    const { store, openCommandPalette, selectCommand } = await renderPalette({
      commands: Table.COMMANDS,
      client,
      preloadedState: { [Session.Project.SLICE_NAME]: createActiveState(proj) },
    });
    await openCommandPalette();
    await selectCommand("Create table");
    const tab = await resolveFocusedTab(store, client);
    if (tab.variant !== "resource") throw new Error("expected a resource tab");
    expect(tab.resource.type).toBe(table.TYPE_RESOURCE_ID.type);
    const created = await client.tables.retrieve(tab.resource.key);
    expect(created.name).toBe("Table");
  });
});

describe("Table Commands permissions", () => {
  it("should offer Create a table to an engineer", async () => {
    await expectOffered(Table.COMMANDS, "Create table", await roles.get("Engineer"));
  });

  it("should withhold Create a table from a viewer", async () => {
    await expectWithheld(
      Table.COMMANDS,
      "Create table",
      await roles.get("Viewer"),
      table.TYPE_RESOURCE_ID,
    );
  });
});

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
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { render, screen } from "@testing-library/react";
import { createElement, type ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";

import { renderPalette } from "@/feature/command/testutil";
import { Table } from "@/feature/table";
import { client, project } from "@/feature/table/testutil";
import type { Command } from "@/platform/command";
import {
  expectOffered,
  expectWithheld,
  findCommand,
} from "@/platform/command/testutil";
import { createActiveState } from "@/platform/project/testutil";
import { Session } from "@/session";
import { createConsoleWrapper, resolveFocusedTab } from "@/testutil";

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

describe("Edit cell text", () => {
  const run = vi.fn();
  const edit = findCommand(Table.COMMANDS, "Edit cell text");
  const erase = findCommand(Table.COMMANDS, "Erase selected cells");

  // Stands in for a table with one text cell selected.
  const Provides = (): null => {
    Shortcut.useCommand(edit.key, run);
    Shortcut.useCommand(erase.key, run);
    return null;
  };

  const Listed = ({ command }: { command: Command.Command }): ReactElement | null =>
    command.useVisible?.() ? createElement("p", null, command.commandName) : null;

  it("should stay out of the palette, which takes the focus from the text", async () => {
    const { wrapper } = await createConsoleWrapper({ client: null });
    const provides = createElement(Provides, { key: "provides" });
    const { rerender } = render([provides], { wrapper });
    rerender([
      provides,
      createElement(Listed, { key: "edit", command: edit }),
      createElement(Listed, { key: "erase", command: erase }),
    ]);
    expect(await screen.findByText("Erase selected cells")).toBeDefined();
    expect(screen.queryByText("Edit cell text")).toBeNull();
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

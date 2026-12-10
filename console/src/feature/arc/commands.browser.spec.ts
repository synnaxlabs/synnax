// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { arc } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Arc } from "@/feature/arc";
import { renderPalette } from "@/feature/command/testutil";
import { expectOffered, expectWithheld } from "@/platform/command/testutil";
import { Session } from "@/session";
import { resolveFocusedTab } from "@/testutil";

const client = createTestClient();
const roles = new RoleClients(client);

describe("Arc Commands", () => {
  it("creates an arc through the create command's modal", async () => {
    const proj = await client.projects.create({
      name: uniqueName("project"),
    });
    const { store, openCommandPalette } = await renderPalette({
      commands: Arc.COMMANDS,
      client,
    });
    store.dispatch(Session.Project.select(proj.key));
    await openCommandPalette();
    const item = await screen.findByText("Create Arc automation");
    await act(async () => {
      fireEvent.click(item);
    });
    const inputs = await screen.findAllByPlaceholderText("Arc name");
    const input = inputs[inputs.length - 1];
    const name = uniqueName("arc");
    fireEvent.change(input, { target: { value: name } });
    const buttons = screen.getAllByRole("button", { name: "Create" });
    const create = buttons[buttons.length - 1];
    await waitFor(() => expect(create.className).not.toContain("lyra--disabled"));
    await act(async () => {
      fireEvent.click(create);
    });
    const tab = await resolveFocusedTab(store, client);
    if (tab.variant !== "resource") throw new Error("expected a resource tab");
    expect(tab.resource.type).toBe(arc.TYPE_RESOURCE_ID.type);
    const created = await client.arcs.retrieve(tab.resource.key);
    expect(created.name).toBe(name);
  });
});

describe("Arc Commands permissions", () => {
  it("should offer Create an Arc automation to an engineer", async () => {
    await expectOffered(
      Arc.COMMANDS,
      "Create Arc automation",
      await roles.get("Engineer"),
    );
  });

  it("should withhold Create an Arc automation from a viewer", async () => {
    await expectWithheld(
      Arc.COMMANDS,
      "Create Arc automation",
      await roles.get("Viewer"),
      arc.TYPE_RESOURCE_ID,
    );
  });
});

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Channel } from "@/feature/channel";
import { renderPalette } from "@/feature/command/testutil";
import { expectOffered, expectWithheld } from "@/platform/command/testutil";
import { Session } from "@/session";
import { resolveFocusedTab } from "@/testutil";

const client = createTestClient();
const roles = new RoleClients(client);

const NAMES = ["Create channel", "Create virtual channel", "Create calculated channel"];

describe("Channel Commands", () => {
  it.each(NAMES)("should offer %s to an engineer", async (name) => {
    await expectOffered(Channel.COMMANDS, name, await roles.get("Engineer"));
  });

  it.each(NAMES)("should withhold %s from a viewer", async (name) => {
    await expectWithheld(
      Channel.COMMANDS,
      name,
      await roles.get("Viewer"),
      channel.TYPE_RESOURCE_ID,
    );
  });

  it.each([
    { name: "Create channel", kind: "Data" },
    { name: "Create virtual channel", kind: "Virtual" },
    { name: "Create calculated channel", kind: "Calculated" },
  ])("should open the channel dialog as $kind from $name", async ({ name, kind }) => {
    const { openCommandPalette, selectCommand } = await renderPalette({
      commands: Channel.COMMANDS,
      client,
    });
    await openCommandPalette(name);
    await selectCommand(name);
    const button = await screen.findByRole("button", { name: kind });
    expect(button.getAttribute("aria-pressed")).toBe("true");
  });

  it("should offer Open channel explorer to a viewer", async () => {
    await expectOffered(
      Channel.COMMANDS,
      "Open channel explorer",
      await roles.get("Viewer"),
    );
  });

  it("should open the channel explorer as a tab", async () => {
    const proj = await client.projects.create({ name: uniqueName("proj") });
    const { store, openCommandPalette, selectCommand } = await renderPalette({
      commands: Channel.COMMANDS,
      client,
    });
    store.dispatch(Session.Project.select(proj.key));
    await openCommandPalette();
    await selectCommand("Open channel explorer");
    const tab = await resolveFocusedTab(store, client);
    if (tab.variant !== "view") throw new Error("expected a view tab");
    expect(tab.type).toBe(Channel.Explorer.TAB_TYPE);
  });
});

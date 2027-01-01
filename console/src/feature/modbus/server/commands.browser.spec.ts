// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { modbus } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { renderPalette } from "@/feature/command/testutil";
import { Modbus } from "@/feature/modbus";
import { expectOffered, expectWithheld } from "@/platform/command/testutil";

const client = createTestClient();
const roles = new RoleClients(client);

describe("Modbus.Server commands", () => {
  it("should open the typed connect form", async () => {
    const { openCommandPalette, selectCommand } = await renderPalette({
      commands: Modbus.Server.COMMANDS,
      client,
    });
    await openCommandPalette("Connect Modbus");
    await selectCommand("Connect Modbus server");
    expect(await screen.findByPlaceholderText("502")).toBeTruthy();
  });

  it("should offer the connect command to an engineer", async () => {
    await expectOffered(
      Modbus.Server.COMMANDS,
      "Connect Modbus server",
      await roles.get("Engineer"),
    );
  });

  it("should withhold the connect command from a viewer", async () => {
    await expectWithheld(
      Modbus.Server.COMMANDS,
      "Connect Modbus server",
      await roles.get("Viewer"),
      modbus.server.TYPE_RESOURCE_ID,
    );
  });
});

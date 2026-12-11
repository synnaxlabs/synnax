// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { can } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { CAN } from "@/feature/can";
import { renderPalette } from "@/feature/command/testutil";
import { expectOffered, expectWithheld } from "@/platform/command/testutil";

const client = createTestClient();
const roles = new RoleClients(client);

describe("CAN.Bus commands", () => {
  it("should open the typed connect form", async () => {
    const { openCommandPalette, selectCommand } = await renderPalette({
      commands: CAN.Bus.COMMANDS,
      client,
    });
    await openCommandPalette("Connect CAN");
    await selectCommand("Connect CAN bus");
    expect(await screen.findByPlaceholderText("can0")).toBeTruthy();
  });

  it("should offer the connect command to an engineer", async () => {
    await expectOffered(
      CAN.Bus.COMMANDS,
      "Connect CAN bus",
      await roles.get("Engineer"),
    );
  });

  it("should withhold the connect command from a viewer", async () => {
    await expectWithheld(
      CAN.Bus.COMMANDS,
      "Connect CAN bus",
      await roles.get("Viewer"),
      can.bus.TYPE_RESOURCE_ID,
    );
  });
});

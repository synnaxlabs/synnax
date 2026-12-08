// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { tcp } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { renderPalette } from "@/feature/command/testutil";
import { TCP } from "@/feature/tcp";
import { expectOffered, expectWithheld } from "@/platform/command/testutil";

const client = createTestClient();
const roles = new RoleClients(client);

describe("TCP.Server commands", () => {
  it("should open the typed connect form", async () => {
    const { openCommandPalette, selectCommand } = await renderPalette({
      commands: TCP.Server.COMMANDS,
      client,
    });
    await openCommandPalette("Connect TCP");
    await selectCommand("Connect TCP device");
    expect(await screen.findByPlaceholderText("192.168.1.20")).toBeTruthy();
  });

  it("should offer the connect command to an engineer", async () => {
    await expectOffered(
      TCP.Server.COMMANDS,
      "Connect TCP device",
      await roles.get("Engineer"),
    );
  });

  it("should withhold the connect command from a viewer", async () => {
    await expectWithheld(
      TCP.Server.COMMANDS,
      "Connect TCP device",
      await roles.get("Viewer"),
      tcp.server.TYPE_RESOURCE_ID,
    );
  });
});

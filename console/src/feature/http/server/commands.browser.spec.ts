// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { http } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { renderPalette } from "@/feature/command/testutil";
import { HTTP } from "@/feature/http";
import { expectOffered, expectWithheld } from "@/platform/command/testutil";

const client = createTestClient();
const roles = new RoleClients(client);

describe("HTTP.Server Commands", () => {
  it("should open the typed connect form from the connect server command", async () => {
    const { openCommandPalette, selectCommand } = await renderPalette({
      commands: HTTP.Server.COMMANDS,
      client,
    });
    await openCommandPalette("Connect HTTP");
    await selectCommand("Connect HTTP server");
    expect(await screen.findByLabelText(/^Host/)).toBeTruthy();
    expect(screen.getByText("Max concurrent requests")).toBeTruthy();
  });

  it("should offer Connect HTTP server to an engineer", async () => {
    await expectOffered(
      HTTP.Server.COMMANDS,
      "Connect HTTP server",
      await roles.get("Engineer"),
    );
  });

  it("should withhold Connect HTTP server from a viewer", async () => {
    await expectWithheld(
      HTTP.Server.COMMANDS,
      "Connect HTTP server",
      await roles.get("Viewer"),
      http.server.TYPE_RESOURCE_ID,
    );
  });
});

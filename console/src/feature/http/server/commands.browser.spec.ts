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
import { Access } from "@synnaxlabs/pluto";
import { assertDefined } from "@synnaxlabs/x/testutil";
import { screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { renderPalette } from "@/feature/command/testutil";
import { HTTP } from "@/feature/http";
import { findCommand } from "@/platform/command/testutil";
import { renderHookWithConsole } from "@/testutil";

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
    expect(await screen.findByPlaceholderText("www.example.com")).toBeTruthy();
    expect(screen.getByText("Max concurrent requests")).toBeTruthy();
  });

  it("should offer Connect HTTP server to an engineer", async () => {
    const gate = findCommand(HTTP.Server.COMMANDS, "Connect HTTP server").useVisible;
    assertDefined(gate);
    const { result } = await renderHookWithConsole(gate, {
      client: await roles.get("Engineer"),
    });
    await waitFor(() => expect(result.current).toBe(true));
  });

  it("should withhold Connect HTTP server from a viewer", async () => {
    const gate = findCommand(HTTP.Server.COMMANDS, "Connect HTTP server").useVisible;
    assertDefined(gate);
    const { result } = await renderHookWithConsole(
      () => ({
        visible: gate(),
        loaded: Access.useRetrieveGranted(http.server.TYPE_RESOURCE_ID),
      }),
      { client: await roles.get("Viewer") },
    );
    await waitFor(() => expect(result.current.loaded).toBe(true));
    expect(result.current.visible).toBe(false);
  });
});

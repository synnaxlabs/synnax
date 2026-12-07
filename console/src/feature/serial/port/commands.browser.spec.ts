// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { serial } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import { Access } from "@synnaxlabs/pluto";
import { assertDefined } from "@synnaxlabs/x/testutil";
import { screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { renderPalette } from "@/feature/command/testutil";
import { Serial } from "@/feature/serial";
import { findCommand } from "@/platform/command/testutil";
import { renderHookWithConsole } from "@/testutil";

const client = createTestClient();
const roles = new RoleClients(client);

const findGate = () => {
  const gate = findCommand(Serial.Port.COMMANDS, "Connect serial device").useVisible;
  assertDefined(gate);
  return gate;
};

describe("Serial.Port commands", () => {
  it("should open the typed connect form", async () => {
    const { openCommandPalette, selectCommand } = await renderPalette({
      commands: Serial.Port.COMMANDS,
      client,
    });
    await openCommandPalette("Connect serial");
    await selectCommand("Connect serial device");
    expect(await screen.findByPlaceholderText("/dev/ttyUSB0")).toBeTruthy();
  });

  it("should offer the connect command to an engineer", async () => {
    const gate = findGate();
    const { result } = await renderHookWithConsole(gate, {
      client: await roles.get("Engineer"),
    });
    await waitFor(() => expect(result.current).toBe(true));
  });

  it("should withhold the connect command from a viewer", async () => {
    const gate = findGate();
    const { result } = await renderHookWithConsole(
      () => ({
        visible: gate(),
        loaded: Access.useRetrieveGranted(serial.port.TYPE_RESOURCE_ID),
      }),
      { client: await roles.get("Viewer") },
    );
    await waitFor(() => expect(result.current.loaded).toBe(true));
    expect(result.current.visible).toBe(false);
  });
});

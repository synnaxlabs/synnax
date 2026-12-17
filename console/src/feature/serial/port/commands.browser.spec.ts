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
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { renderPalette } from "@/feature/command/testutil";
import { Serial } from "@/feature/serial";
import { expectOffered, expectWithheld } from "@/platform/command/testutil";

const client = createTestClient();
const roles = new RoleClients(client);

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
    await expectOffered(
      Serial.Port.COMMANDS,
      "Connect serial device",
      await roles.get("Engineer"),
    );
  });

  it("should withhold the connect command from a viewer", async () => {
    await expectWithheld(
      Serial.Port.COMMANDS,
      "Connect serial device",
      await roles.get("Viewer"),
      serial.port.TYPE_RESOURCE_ID,
    );
  });
});

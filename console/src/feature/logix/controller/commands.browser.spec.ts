// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { logix } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { renderPalette } from "@/feature/command/testutil";
import { Logix } from "@/feature/logix";
import { expectWithheld } from "@/platform/command/testutil";

const client = createTestClient();
const roles = new RoleClients(client);

const NAME = "Connect Allen-Bradley controller";

describe("Logix.Controller commands", () => {
  it("should open the connect form", async () => {
    const { openCommandPalette, selectCommand } = await renderPalette({
      commands: Logix.Controller.COMMANDS,
      client,
    });
    await openCommandPalette("Connect Allen");
    await selectCommand(NAME);
    expect(await screen.findByPlaceholderText("Controller name")).toBeTruthy();
  });

  it("should withhold the connect command from a viewer", async () => {
    await expectWithheld(
      Logix.Controller.COMMANDS,
      NAME,
      await roles.get("Viewer"),
      logix.controller.TYPE_RESOURCE_ID,
    );
  });
});

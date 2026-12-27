// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { rtsp } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { renderPalette } from "@/feature/command/testutil";
import { RTSP } from "@/feature/rtsp";
import { expectOffered, expectWithheld } from "@/platform/command/testutil";

const client = createTestClient();
const roles = new RoleClients(client);

describe("RTSP.Camera commands", () => {
  it("should open the connect form", async () => {
    const { openCommandPalette, selectCommand } = await renderPalette({
      commands: RTSP.Camera.COMMANDS,
      client,
    });
    await openCommandPalette("Connect RTSP");
    await selectCommand("Connect RTSP camera");
    expect(await screen.findByPlaceholderText("Camera name")).toBeTruthy();
  });

  it("should offer the connect command to an engineer", async () => {
    await expectOffered(
      RTSP.Camera.COMMANDS,
      "Connect RTSP camera",
      await roles.get("Engineer"),
    );
  });

  it("should withhold the connect command from a viewer", async () => {
    await expectWithheld(
      RTSP.Camera.COMMANDS,
      "Connect RTSP camera",
      await roles.get("Viewer"),
      rtsp.camera.TYPE_RESOURCE_ID,
    );
  });
});

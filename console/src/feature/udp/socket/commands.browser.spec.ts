// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { renderPalette } from "@/feature/command/testutil";
import { UDP } from "@/feature/udp";

const client = createTestClient();

describe("UDP.Socket commands", () => {
  it("should open the typed socket form from the connect command", async () => {
    const { openCommandPalette, selectCommand } = await renderPalette({
      commands: UDP.Socket.COMMANDS,
      client,
    });
    await openCommandPalette("Connect UDP");
    await selectCommand("Connect UDP device");
    expect(await screen.findByPlaceholderText("All interfaces")).toBeTruthy();
  });
});

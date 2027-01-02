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

import { Channel } from "@/feature/channel";
import { renderPalette } from "@/feature/command/testutil";
import { MONACO_TIMEOUT } from "@/testutil";

const client = createTestClient();

describe("Channel Commands", { timeout: MONACO_TIMEOUT }, () => {
  it.each([
    { name: "Create channel", kind: "Data" },
    { name: "Create virtual channel", kind: "Virtual" },
    { name: "Create calculated channel", kind: "Calculated" },
  ])("should open the channel dialog as $kind from $name", async ({ name, kind }) => {
    const { openCommandPalette, selectCommand } = await renderPalette({
      commands: Channel.COMMANDS,
      client,
    });
    await openCommandPalette(name);
    await selectCommand(name);
    const button = await screen.findByRole("button", { name: kind });
    expect(button.getAttribute("aria-pressed")).toBe("true");
  });
});

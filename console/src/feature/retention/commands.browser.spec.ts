// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { retention } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { renderPalette } from "@/feature/command/testutil";
import { Retention } from "@/feature/retention";
import { expectOffered, expectWithheld } from "@/platform/command/testutil";
import { createTestClientWithGrants } from "@/testutil";

const NAME = "Set retention rule for all channels";

const client = createTestClient();
const roles = new RoleClients(client);

describe("Retention Commands", () => {
  it("should open the rule of every channel", async () => {
    const { openCommandPalette, selectCommand } = await renderPalette({
      commands: Retention.COMMANDS,
      client,
    });
    await openCommandPalette();
    await selectCommand(NAME);
    expect(await screen.findByText("All channels")).toBeTruthy();
    expect(await screen.findByText(/^Applies to \d+ channels/)).toBeTruthy();
  });

  it("should offer the rule to an engineer", async () => {
    await expectOffered(Retention.COMMANDS, NAME, await roles.get("Engineer"));
  });

  it("should withhold the rule from a viewer", async () => {
    await expectWithheld(
      Retention.COMMANDS,
      NAME,
      await roles.get("Viewer"),
      retention.TYPE_RESOURCE_ID,
    );
  });

  it("should withhold the rule from a user who may not delete data", async () => {
    const subject = await createTestClientWithGrants(client, {
      retrieve: [retention.TYPE_RESOURCE_ID],
      create: [retention.TYPE_RESOURCE_ID],
    });
    await expectWithheld(Retention.COMMANDS, NAME, subject, retention.TYPE_RESOURCE_ID);
  });
});

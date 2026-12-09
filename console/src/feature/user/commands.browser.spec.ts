// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { user } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { renderPalette } from "@/feature/command/testutil";
import { User } from "@/feature/user";
import { expectOffered, expectWithheld } from "@/platform/command/testutil";
import { findModalButton } from "@/platform/tree/testutil";

const client = createTestClient();
const roles = new RoleClients(client);

describe("User Commands", () => {
  it("should open the register modal when the command is selected", async () => {
    const { openCommandPalette, selectCommand } = await renderPalette({
      commands: User.COMMANDS,
      client,
    });
    await openCommandPalette();
    await selectCommand("Register user");
    await screen.findByRole("dialog");
    expect(findModalButton("Register")).toBeTruthy();
  });
});

describe("User Commands permissions", () => {
  it("should offer Register a user to an owner", async () => {
    await expectOffered(User.COMMANDS, "Register user", await roles.get("Owner"));
  });

  it("should withhold Register a user from a viewer", async () => {
    await expectWithheld(
      User.COMMANDS,
      "Register user",
      await roles.get("Viewer"),
      user.TYPE_RESOURCE_ID,
    );
  });
});

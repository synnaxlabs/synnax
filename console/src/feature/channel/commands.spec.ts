// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import { describe, it } from "vitest";

import { Channel } from "@/feature/channel";
import { expectOffered, expectWithheld } from "@/platform/command/testutil";

const client = createTestClient();
const roles = new RoleClients(client);

const NAMES = ["Create channel", "Create calculated channel"];

describe("Channel Commands", () => {
  it.each(NAMES)("should offer %s to an engineer", async (name) => {
    await expectOffered(Channel.COMMANDS, name, await roles.get("Engineer"));
  });

  it.each(NAMES)("should withhold %s from a viewer", async (name) => {
    await expectWithheld(
      Channel.COMMANDS,
      name,
      await roles.get("Viewer"),
      channel.TYPE_RESOURCE_ID,
    );
  });
});

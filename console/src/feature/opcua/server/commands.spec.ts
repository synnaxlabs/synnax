// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { opcua } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import { describe, it } from "vitest";

import { OPCUA } from "@/feature/opcua";
import { expectOffered, expectWithheld } from "@/platform/command/testutil";

const roles = new RoleClients(createTestClient());

describe("OPCUA.Server commands", () => {
  it("should offer Connect OPC UA server to an engineer", async () => {
    await expectOffered(
      OPCUA.Server.COMMANDS,
      "Connect OPC UA server",
      await roles.get("Engineer"),
    );
  });

  it("should withhold Connect OPC UA server from a viewer", async () => {
    await expectWithheld(
      OPCUA.Server.COMMANDS,
      "Connect OPC UA server",
      await roles.get("Viewer"),
      opcua.server.TYPE_RESOURCE_ID,
    );
  });
});

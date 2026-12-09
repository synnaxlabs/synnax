// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Modbus } from "@/feature/modbus";
import { renderLinkedModal } from "@/testutil";

const client = createTestClient();

describe("Modbus.Server.useLink", () => {
  it("should open the connect form of the linked server", async () => {
    const rack = await client.racks.create({ name: uniqueName("modbus_rack") });
    const server = await client.modbus.servers.create({
      rack: rack.key,
      name: uniqueName("modbus_server"),
      connection: { transport: "tcp", address: { host: "plc.local", port: 502 } },
    });
    await renderLinkedModal(Modbus.Server.useLink, client, server.key);
    expect(await screen.findByDisplayValue("plc.local")).toBeTruthy();
  });
});

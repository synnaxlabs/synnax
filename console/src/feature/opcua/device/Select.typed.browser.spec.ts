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
import { describe, expect, it, vi } from "vitest";

import { OPCUA } from "@/feature/opcua";
import { renderModalOpener } from "@/platform/modals/testutil";

vi.mock("@/flags", async (importOriginal) => {
  const { FLAGS } = await importOriginal<{ FLAGS: object }>();
  return { FLAGS: { ...FLAGS, typedOPCUAServers: true } };
});

const client = createTestClient();

describe("useConfigure with typed servers", () => {
  it("should open the typed connect form of the server", async () => {
    const rack = await client.racks.create({ name: uniqueName("opcua_rack") });
    const server = await client.opcua.servers.create({
      rack: rack.key,
      name: uniqueName("opcua_server"),
      connection: { endpoint: "opc.tcp://plc:4840" },
    });
    await renderModalOpener(OPCUA.Device.useConfigure, [{ deviceKey: server.key }], {
      client,
    });
    expect(await screen.findByDisplayValue("opc.tcp://plc:4840")).toBeTruthy();
    expect(screen.getByDisplayValue(server.name)).toBeTruthy();
  });
});

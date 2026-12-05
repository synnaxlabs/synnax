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
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { Device } from "@/feature/device";
import { createRunningRack } from "@/platform/device/testutil";
import { pressSubmit, renderModalOpener } from "@/platform/modals/testutil";

vi.mock("@/flags", async (importOriginal) => {
  const { FLAGS } = await importOriginal<{ FLAGS: object }>();
  return { FLAGS: { ...FLAGS, typedModbusServers: true } };
});

const client = createTestClient();

describe("Device.useConnectModal with typed Modbus servers", () => {
  it("should create a typed Modbus server from the picker", async () => {
    const rack = await createRunningRack(client, "modbus");
    const host = `${uniqueName("gateway")}.local`;
    await renderModalOpener(
      Device.useConnectModal,
      [{ integration: "modbus", rack: rack.key }],
      { client },
    );
    fireEvent.change(await screen.findByPlaceholderText("localhost"), {
      target: { value: host },
    });
    pressSubmit();
    await waitFor(async () => {
      const servers = await client.modbus.servers.retrieve({ rack: rack.key });
      expect(servers.map(({ connection }) => connection)).toEqual([
        expect.objectContaining({ transport: "tcp", address: { host, port: 502 } }),
      ]);
    });
  });
});

describe("Device.useConnectModal for Sift", () => {
  it("should open the typed environment form from the picker", async () => {
    const rack = await createRunningRack(client, "sift");
    await renderModalOpener(
      Device.useConnectModal,
      [{ integration: "sift", rack: rack.key }],
      { client },
    );
    expect(await screen.findByPlaceholderText("Environment name")).toBeTruthy();
  });
});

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

import { CAN } from "@/feature/can";
import { Device } from "@/feature/device";
import { createRunningRack } from "@/platform/device/testutil";
import { pressSubmit, renderModalOpener } from "@/platform/modals/testutil";

vi.mock("@/flags", async (importOriginal) => {
  const { FLAGS } = await importOriginal<{ FLAGS: object }>();
  return { FLAGS: { ...FLAGS, typedCANBuses: true } };
});

const client = createTestClient();

describe("Device.useConnectModal with typed CAN buses", () => {
  it("should create a typed CAN bus from the picker", async () => {
    const rack = await createRunningRack(client, CAN.Device.INTEGRATION_KEY);
    await renderModalOpener(
      Device.useConnectModal,
      [{ integration: CAN.Device.INTEGRATION_KEY, rack: rack.key }],
      { client },
    );
    fireEvent.change(await screen.findByPlaceholderText("Bus name"), {
      target: { value: uniqueName("can_bus") },
    });
    fireEvent.change(screen.getByPlaceholderText("can0"), {
      target: { value: "can1" },
    });
    pressSubmit();
    await waitFor(async () => {
      const buses = await client.can.buses.retrieve({
        where: { rack: { eq: rack.key } },
      });
      expect(buses.map(({ interface: iface }) => iface)).toEqual(["can1"]);
    });
  });
});

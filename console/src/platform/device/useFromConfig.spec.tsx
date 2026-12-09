// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { labjack } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Flux } from "@synnaxlabs/pluto";
import { fireEvent, screen } from "@testing-library/react";
import { describe, it } from "vitest";

import { Device } from "@/platform/device";
import { createTestDevice, renderWithDeviceForm } from "@/platform/device/testutil";

const client = createTestClient();

const { useResult } = Flux.createRetrieve<{ key: string }, labjack.device.Device>({
  name: "Test device",
  retrieve: async ({ client, query }) => await client.labjack.devices.retrieve(query),
  onChange: ({ client, query }, handler) =>
    client.labjack.devices.watch(query).onChange(handler),
  getCached: ({ client, query }) => client.labjack.devices.watch(query).getCached(),
});

const useFromConfig = Device.createUseFromConfig(useResult);

const DeviceName = () => <span>{useFromConfig()?.name ?? "no device"}</span>;

describe("createUseFromConfig", () => {
  it("should return the device the form's config names", async () => {
    const dev = await createTestDevice(client);
    await renderWithDeviceForm(<DeviceName />, { deviceKey: dev.key, client });
    await screen.findByText(dev.name);
  });

  it("should follow the config from no device to a selected one", async () => {
    const dev = await createTestDevice(client);
    await renderWithDeviceForm(<DeviceName />, {
      deviceKey: "",
      selectableKey: dev.key,
      client,
    });
    await screen.findByText("no device");
    fireEvent.click(screen.getByText("select device"));
    await screen.findByText(dev.name);
  });
});

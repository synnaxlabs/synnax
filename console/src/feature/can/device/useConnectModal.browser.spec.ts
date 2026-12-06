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
import { describe, expect, it } from "vitest";

import { CAN } from "@/feature/can";
import { createTestSink } from "@/platform/analytics/testutil";
import { createRunningRack, createTestDevice } from "@/platform/device/testutil";
import { pressSubmit, renderModalOpener } from "@/platform/modals/testutil";
import { commitFieldInput } from "@/platform/task/testutil";

const client = createTestClient();

const PROPERTIES = {
  backend: "socketcan",
  port: "can1",
  bitrate: 250000,
  fd: { dataBitrate: 4000000 },
  listenOnly: true,
} as const;

describe("CAN.Device.useConnectModal", () => {
  it("should populate the form from an existing device", async () => {
    const dev = await createTestDevice(client, {
      make: CAN.Device.MAKE,
      model: CAN.Device.MAKE,
      properties: PROPERTIES,
    });
    await renderModalOpener(CAN.Device.useConnectModal, [{ deviceKey: dev.key }], {
      client,
    });
    await screen.findByDisplayValue(dev.name);
    expect(screen.getByDisplayValue("can1")).toBeTruthy();
    expect(screen.getByDisplayValue("250000")).toBeTruthy();
    expect(screen.getByDisplayValue("4000000")).toBeTruthy();
    expect(screen.getByRole("checkbox", { name: "CAN FD" })).toHaveProperty(
      "checked",
      true,
    );
    expect(screen.getByRole("checkbox", { name: "Listen only" })).toHaveProperty(
      "checked",
      true,
    );
  });

  it("should save the trimmed port and bus settings of a new device and report it", async () => {
    const rack = await createRunningRack(client, CAN.Device.INTEGRATION_KEY);
    const analytics = createTestSink();
    const { result } = await renderModalOpener(
      CAN.Device.useConnectModal,
      [{ rack: rack.key }],
      { client, analytics },
    );
    const name = uniqueName("can");
    fireEvent.change(await screen.findByPlaceholderText("Bus name"), {
      target: { value: name },
    });
    fireEvent.change(screen.getByPlaceholderText("can0"), {
      target: { value: " can1\n" },
    });
    commitFieldInput(screen.getByDisplayValue<HTMLInputElement>("500000"), "250000");
    fireEvent.click(screen.getByRole("checkbox", { name: "Listen only" }));
    fireEvent.click(screen.getByRole("checkbox", { name: "CAN FD" }));
    commitFieldInput(
      await screen.findByDisplayValue<HTMLInputElement>("2000000"),
      "4000000",
    );
    pressSubmit();
    const key = await result();
    if (key == null) throw new Error("the modal closed without a device");
    const dev = await client.devices.retrieve({ key, schemas: CAN.Device.SCHEMAS });
    expect(dev).toMatchObject({
      name,
      make: "can",
      model: "can",
      rack: rack.key,
      location: "can1",
      properties: PROPERTIES,
    });
    await waitFor(() =>
      expect(analytics.capture).toHaveBeenCalledWith("device_connected", {
        integration: "can",
      }),
    );
  });

  it("should remove CAN FD from a device when it is switched off", async () => {
    const rack = await createRunningRack(client, CAN.Device.INTEGRATION_KEY);
    const dev = await createTestDevice(
      client,
      {
        make: CAN.Device.MAKE,
        model: CAN.Device.MAKE,
        rack: rack.key,
        properties: PROPERTIES,
      },
      CAN.Device.SCHEMAS,
    );
    const { result } = await renderModalOpener(
      CAN.Device.useConnectModal,
      [{ deviceKey: dev.key }],
      { client },
    );
    fireEvent.click(await screen.findByRole("checkbox", { name: "CAN FD" }));
    expect(screen.queryByDisplayValue("4000000")).toBeNull();
    pressSubmit();
    await result();
    const saved = await client.devices.retrieve({
      key: dev.key,
      schemas: CAN.Device.SCHEMAS,
    });
    expect(saved.properties.fd).toBeUndefined();
  });

  it("should keep the channels that deploys stored when it saves an existing device", async () => {
    const rack = await createRunningRack(client, CAN.Device.INTEGRATION_KEY);
    const read = { "entry_1#message": { index: 7, channels: { "/level": 8 } } };
    const write = { "target_1#field_1": 9 };
    const dev = await createTestDevice(
      client,
      {
        make: CAN.Device.MAKE,
        model: CAN.Device.MAKE,
        rack: rack.key,
        properties: { ...PROPERTIES, read, write },
      },
      CAN.Device.SCHEMAS,
    );
    const { result } = await renderModalOpener(
      CAN.Device.useConnectModal,
      [{ deviceKey: dev.key }],
      { client },
    );
    commitFieldInput(
      await screen.findByDisplayValue<HTMLInputElement>("250000"),
      "500000",
    );
    pressSubmit();
    await result();
    const saved = await client.devices.retrieve({
      key: dev.key,
      schemas: CAN.Device.SCHEMAS,
    });
    expect(saved.properties).toMatchObject({ bitrate: 500000, read, write });
  });

  it("should show the schema error of a blank port at its input", async () => {
    const rack = await createRunningRack(client, CAN.Device.INTEGRATION_KEY);
    await renderModalOpener(CAN.Device.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    fireEvent.change(await screen.findByPlaceholderText("Bus name"), {
      target: { value: uniqueName("can") },
    });
    fireEvent.change(screen.getByPlaceholderText("can0"), {
      target: { value: "   " },
    });
    pressSubmit();
    expect(await screen.findByText("Port is required")).toBeTruthy();
  });
});

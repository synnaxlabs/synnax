// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { can } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { CAN } from "@/feature/can";
import { createTestSink } from "@/platform/analytics/testutil";
import { createRunningRack } from "@/platform/device/testutil";
import { pressSubmit, renderModalOpener } from "@/platform/modals/testutil";
import { commitFieldInput } from "@/platform/task/testutil";

const client = createTestClient();

const SETTINGS = {
  adapter: { backend: "socketcan", interface: "can1" },
  bitrate: 250000,
  fd: { dataBitrate: 4000000 },
  listenOnly: true,
} as const;

describe("CAN.Bus.useConnectModal", () => {
  const createBus = async (): Promise<can.bus.Bus> => {
    const rack = await createRunningRack(client, CAN.Bus.INTEGRATION_KEY);
    return await client.can.buses.create({
      ...SETTINGS,
      rack: rack.key,
      name: uniqueName("can_bus"),
    });
  };

  it("should populate the form from an existing bus", async () => {
    const bus = await createBus();
    await renderModalOpener(CAN.Bus.useConnectModal, [{ deviceKey: bus.key }], {
      client,
    });
    await screen.findByDisplayValue(bus.name);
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

  it("should start with an empty, focused name", async () => {
    await renderModalOpener(CAN.Bus.useConnectModal, [{}], { client });
    const name = await screen.findByPlaceholderText("Bus name");
    expect(name).toHaveProperty("value", "");
    expect(document.activeElement).toBe(name);
  });

  it("should create a bus with the trimmed interface and settings and report it", async () => {
    const rack = await createRunningRack(client, CAN.Bus.INTEGRATION_KEY);
    const analytics = createTestSink();
    const { result } = await renderModalOpener(
      CAN.Bus.useConnectModal,
      [{ rack: rack.key }],
      { client, analytics },
    );
    const name = uniqueName("can_bus");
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
    if (key == null) throw new Error("the modal closed without a bus");
    expect(await client.can.buses.retrieve({ key })).toMatchObject({
      ...SETTINGS,
      name,
      rack: rack.key,
    });
    await waitFor(() =>
      expect(analytics.capture).toHaveBeenCalledWith("device_connected", {
        integration: "can",
      }),
    );
  });

  it("should write only the changed fields of an existing bus", async () => {
    const bus = await createBus();
    const { result } = await renderModalOpener(
      CAN.Bus.useConnectModal,
      [{ deviceKey: bus.key }],
      { client },
    );
    commitFieldInput(
      await screen.findByDisplayValue<HTMLInputElement>("250000"),
      "1000000",
    );
    pressSubmit();
    expect(await result()).toBe(bus.key);
    const stored = await client.can.buses.retrieve({ key: bus.key });
    expect(stored).toMatchObject({ ...SETTINGS, name: bus.name, bitrate: 1000000 });
  });

  it("should remove CAN FD from a bus when it is cleared", async () => {
    const bus = await createBus();
    const { result } = await renderModalOpener(
      CAN.Bus.useConnectModal,
      [{ deviceKey: bus.key }],
      { client },
    );
    fireEvent.click(await screen.findByRole("checkbox", { name: "CAN FD" }));
    expect(screen.queryByDisplayValue("4000000")).toBeNull();
    pressSubmit();
    expect(await result()).toBe(bus.key);
    const stored = await client.can.buses.retrieve({ key: bus.key });
    expect(stored.fd).toBeUndefined();
  });

  it("should keep a concurrent edit to another field", async () => {
    const bus = await createBus();
    const { result } = await renderModalOpener(
      CAN.Bus.useConnectModal,
      [{ deviceKey: bus.key }],
      { client },
    );
    fireEvent.change(await screen.findByDisplayValue("can1"), {
      target: { value: "can2" },
    });
    const renamed = uniqueName("renamed");
    await createTestClient().can.buses.dispatch(
      bus.key,
      can.bus.set({ path: ["name"], value: renamed }),
    );
    await screen.findByDisplayValue(renamed);
    pressSubmit();
    expect(await result()).toBe(bus.key);
    const stored = await client.can.buses.retrieve({ key: bus.key });
    expect(stored).toMatchObject({
      name: renamed,
      adapter: { backend: "socketcan", interface: "can2" },
    });
  });

  it("should show the schema error of a blank interface at its input", async () => {
    const rack = await createRunningRack(client, CAN.Bus.INTEGRATION_KEY);
    await renderModalOpener(CAN.Bus.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    fireEvent.change(await screen.findByPlaceholderText("Bus name"), {
      target: { value: uniqueName("can_bus") },
    });
    fireEvent.change(screen.getByPlaceholderText("can0"), {
      target: { value: "   " },
    });
    pressSubmit();
    expect(await screen.findByText("Interface is required")).toBeTruthy();
  });
});

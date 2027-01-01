// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { can, type rack, type task } from "@synnaxlabs/client";
import {
  createListInterfacesReply,
  createRunningRack,
  createTestClient,
} from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { CAN } from "@/feature/can";
import { createTestSink } from "@/platform/analytics/testutil";
import { Device } from "@/platform/device";
import { createScanTask, submitAndPassTest } from "@/platform/device/testutil";
import { pressSubmit, renderModalOpener } from "@/platform/modals/testutil";
import { answerCommandsUntil, commitFieldInput } from "@/platform/task/testutil";

const client = createTestClient();

const TEST_CONNECTION = Device.TEST_CONNECTION_COMMAND_TYPE;

/** Submits the form, then passes its connection test on the rack. */
const submitAndPass = async (rack: rack.Key): Promise<task.Command> =>
  await submitAndPassTest(
    client,
    await createScanTask(client, { type: can.SCAN_TYPE, rack }),
  );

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

  it("should show the backend above the interface that it decides", async () => {
    await renderModalOpener(CAN.Bus.useConnectModal, [{}], { client });
    const backend = await screen.findByText("Backend");
    const order = backend.compareDocumentPosition(screen.getByText(/^Interface/));
    expect(order & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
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
    fireEvent.change(screen.getByLabelText(/^Interface/), {
      target: { value: " can1\n" },
    });
    commitFieldInput(screen.getByDisplayValue<HTMLInputElement>("500000"), "250000");
    fireEvent.click(screen.getByRole("checkbox", { name: "Listen only" }));
    fireEvent.click(screen.getByRole("checkbox", { name: "CAN FD" }));
    commitFieldInput(
      await screen.findByDisplayValue<HTMLInputElement>("2000000"),
      "4000000",
    );
    const { args } = await submitAndPass(rack.key);
    expect(args).toEqual({ device: { ...SETTINGS, name, rack: rack.key } });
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
    await submitAndPass(bus.rack);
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
    await submitAndPass(bus.rack);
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
    await submitAndPass(bus.rack);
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
    fireEvent.change(screen.getByLabelText(/^Interface/), {
      target: { value: "   " },
    });
    pressSubmit();
    expect(await screen.findByText("Interface is required")).toBeTruthy();
  });

  describe("with a vendor's adapter", () => {
    const CANABLE = {
      adapter: { backend: "gs_usb", serial: "0042002F3033510D35323839", interface: 0 },
      product: "candleLight USB to CAN adapter",
      serial: "0042002F3033510D35323839",
    } as const;

    const LEAF = {
      adapter: {
        backend: "kvaser",
        ean: "73-30130-01424-4",
        serial: 21728,
        interface: 0,
      },
      product: "Kvaser Leaf v3",
      serial: "21728",
    } as const;

    const pickBackend = async (from: string, to: string): Promise<void> => {
      fireEvent.click(await screen.findByText(from));
      fireEvent.click(await screen.findByText(to));
    };

    it.each([
      { name: "Kvaser", found: LEAF },
      { name: "gs_usb", found: CANABLE },
    ])("should create a bus on the picked $name interface", async ({ name, found }) => {
      const rack = await createRunningRack(client, CAN.Bus.INTEGRATION_KEY);
      const scan = await createScanTask(client, {
        type: can.SCAN_TYPE,
        rack: rack.key,
      });
      const { answered } = await answerCommandsUntil(client, [scan], TEST_CONNECTION, {
        list_interfaces: createListInterfacesReply([found]),
      });
      const { result } = await renderModalOpener(
        CAN.Bus.useConnectModal,
        [{ rack: rack.key }],
        { client },
      );
      fireEvent.change(await screen.findByPlaceholderText("Bus name"), {
        target: { value: uniqueName("can_bus") },
      });
      await pickBackend("SocketCAN", name);
      const input =
        await screen.findByPlaceholderText<HTMLInputElement>("Select interface");
      await waitFor(() => expect(input.disabled).toBe(false));
      fireEvent.click(input);
      fireEvent.mouseDown(await screen.findByRole("option"));
      pressSubmit();
      expect((await answered).at(-1)?.args).toMatchObject({
        device: { adapter: found.adapter },
      });
      const key = await result();
      if (key == null) throw new Error("the modal closed without a bus");
      const { adapter } = await client.can.buses.retrieve({ key });
      expect(adapter).toEqual(found.adapter);
    });

    it.each(["Kvaser", "gs_usb"])("should require a %s interface", async (name) => {
      const rack = await createRunningRack(client, CAN.Bus.INTEGRATION_KEY);
      await renderModalOpener(CAN.Bus.useConnectModal, [{ rack: rack.key }], {
        client,
      });
      fireEvent.change(await screen.findByPlaceholderText("Bus name"), {
        target: { value: uniqueName("can_bus") },
      });
      await pickBackend("SocketCAN", name);
      await screen.findByPlaceholderText("Select interface");
      pressSubmit();
      expect(await screen.findByText("Interface is required")).toBeTruthy();
    });

    it("should clear the interface when the backend changes", async () => {
      const rack = await createRunningRack(client, CAN.Bus.INTEGRATION_KEY);
      const { key } = await client.can.buses.create({
        rack: rack.key,
        name: uniqueName("can_bus"),
        adapter: LEAF.adapter,
      });
      await renderModalOpener(CAN.Bus.useConnectModal, [{ deviceKey: key }], {
        client,
      });
      await screen.findByDisplayValue("Kvaser · SN 21728 · CH 1");
      await pickBackend("Kvaser", "SocketCAN");
      expect(await screen.findByLabelText(/^Interface/)).toHaveProperty("value", "");
    });

    it("should keep the interface when its own backend is picked again", async () => {
      const rack = await createRunningRack(client, CAN.Bus.INTEGRATION_KEY);
      const { key } = await client.can.buses.create({
        rack: rack.key,
        name: uniqueName("can_bus"),
        adapter: LEAF.adapter,
      });
      await renderModalOpener(CAN.Bus.useConnectModal, [{ deviceKey: key }], {
        client,
      });
      await screen.findByDisplayValue("Kvaser · SN 21728 · CH 1");
      fireEvent.click(screen.getByText("Kvaser"));
      fireEvent.click(await screen.findByRole("option", { name: "Kvaser" }));
      expect(screen.getByDisplayValue("Kvaser · SN 21728 · CH 1")).toBeTruthy();
    });
  });
});

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { rack } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { CAN } from "@/feature/can";
import { Device } from "@/feature/device";
import { createRunningRack } from "@/platform/device/testutil";
import { pressSubmit, renderModalOpener } from "@/platform/modals/testutil";
import { answerNextCommand, commitFieldInput } from "@/platform/task/testutil";

const client = createTestClient();

// openPicker opens the connect picker on a running rack of the integration.
const openPicker = async (integration: rack.Integration): Promise<rack.Rack> => {
  const r = await createRunningRack(client, integration);
  await renderModalOpener(Device.useConnectModal, [{ integration, rack: r.key }], {
    client,
  });
  return r;
};

describe("Device.useConnectModal with Modbus servers", () => {
  it("should create a typed Modbus server from the picker", async () => {
    const rack = await createRunningRack(client, "modbus");
    const scan = await rack.createTask({
      name: uniqueName("modbus_scan"),
      type: "modbus_scan",
      config: {},
    });
    const host = `${uniqueName("gateway")}.local`;
    await renderModalOpener(
      Device.useConnectModal,
      [{ integration: "modbus", rack: rack.key }],
      { client },
    );
    fireEvent.change(await screen.findByLabelText("Name"), {
      target: { value: uniqueName("modbus_server") },
    });
    fireEvent.change(screen.getByPlaceholderText("localhost"), {
      target: { value: host },
    });
    const { answered } = await answerNextCommand(client, scan, {
      type: "test_connection",
    });
    pressSubmit();
    await answered;
    await waitFor(async () => {
      const servers = await client.modbus.servers.retrieve({ rack: rack.key });
      expect(servers.map(({ connection }) => connection)).toEqual([
        expect.objectContaining({ transport: "tcp", address: { host, port: 502 } }),
      ]);
    });
  });
});

describe("Device.useConnectModal with typed serial ports", () => {
  it("should create a typed serial port from the picker", async () => {
    const name = uniqueName("serial");
    const rack = await openPicker("serial");
    fireEvent.change(await screen.findByPlaceholderText("Device name"), {
      target: { value: name },
    });
    fireEvent.change(screen.getByPlaceholderText("/dev/ttyUSB0"), {
      target: { value: "/dev/ttyUSB7" },
    });
    pressSubmit();
    await waitFor(async () => {
      const ports = await client.serial.ports.retrieve({ rack: rack.key });
      expect(ports).toEqual([expect.objectContaining({ name, path: "/dev/ttyUSB7" })]);
    });
  });
});

describe("Device.useConnectModal for Kafka", () => {
  it("should open the typed cluster form from the picker", async () => {
    await openPicker("kafka");
    expect(await screen.findAllByText("Transport")).not.toHaveLength(0);
  });
});

describe("Device.useConnectModal for MQTT", () => {
  it("should open the typed broker form from the picker", async () => {
    await openPicker("mqtt");
    expect(await screen.findAllByText("Transport")).not.toHaveLength(0);
  });
});

describe("Device.useConnectModal for RTSP", () => {
  it("should open the camera form from the picker", async () => {
    await openPicker("rtsp");
    expect(await screen.findByPlaceholderText("Camera name")).toBeTruthy();
  });
});

describe("Device.useConnectModal for Allen-Bradley", () => {
  it("should open the controller form from the picker", async () => {
    await openPicker("logix");
    expect(await screen.findByPlaceholderText("Controller name")).toBeTruthy();
  });
});

describe("Device.useConnectModal for Sift", () => {
  it("should open the typed environment form from the picker", async () => {
    await openPicker("sift");
    expect(await screen.findByPlaceholderText("Environment name")).toBeTruthy();
  });
});

describe("Device.useConnectModal", () => {
  it("should create a typed CAN bus from the picker", async () => {
    const rack = await openPicker(CAN.Bus.INTEGRATION_KEY);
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
      expect(buses.map(({ adapter }) => adapter.interface)).toEqual(["can1"]);
    });
  });
});

describe("Device.useConnectModal for TCP", () => {
  it("should create a typed TCP server from the picker", async () => {
    const name = uniqueName("tcp");
    const rack = await openPicker("tcp");
    fireEvent.change(await screen.findByPlaceholderText("Device name"), {
      target: { value: name },
    });
    fireEvent.change(screen.getByPlaceholderText("192.168.1.20"), {
      target: { value: "10.0.0.9" },
    });
    commitFieldInput(screen.getAllByLabelText<HTMLInputElement>(/^Port/)[0], "5030");
    pressSubmit();
    await waitFor(async () => {
      const servers = await client.tcp.servers.retrieve({ rack: rack.key });
      expect(servers.map(({ address }) => address)).toEqual([
        { host: "10.0.0.9", port: 5030 },
      ]);
    });
  });
});

describe("Device.useConnectModal for UDP", () => {
  it("should create a typed UDP socket from the picker", async () => {
    const rack = await openPicker("udp");
    fireEvent.change(await screen.findByPlaceholderText("Device name"), {
      target: { value: uniqueName("udp") },
    });
    commitFieldInput(screen.getAllByLabelText<HTMLInputElement>(/^Port/)[0], "5032");
    pressSubmit();
    await waitFor(async () => {
      const sockets = await client.udp.sockets.retrieve({
        where: { rack: { eq: rack.key } },
      });
      expect(sockets.map(({ local }) => local)).toEqual([{ port: 5032 }]);
    });
  });
});

describe("Device.useConnectModal for WebSocket", () => {
  it("should create a typed WebSocket server from the picker", async () => {
    const name = uniqueName("websocket");
    const rack = await openPicker("websocket");
    fireEvent.change(await screen.findByPlaceholderText("Server name"), {
      target: { value: name },
    });
    fireEvent.change(screen.getByLabelText(/^Host/), {
      target: { value: "10.0.0.9" },
    });
    commitFieldInput(screen.getByPlaceholderText<HTMLInputElement>("443"), "8765");
    pressSubmit();
    await waitFor(async () => {
      const servers = await client.websocket.servers.retrieve({ rack: rack.key });
      expect(servers.map(({ address }) => address)).toEqual([
        { host: "10.0.0.9", port: 8765 },
      ]);
    });
  });
});

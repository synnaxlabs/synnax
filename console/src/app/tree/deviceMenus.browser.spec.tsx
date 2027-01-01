// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { rack, resource } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { deep } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import type { FC, ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Tree } from "@/app/tree";
import { CAN } from "@/feature/can";
import { createBus, createBusRack } from "@/feature/can/testutil";
import { EtherCAT } from "@/feature/ethercat";
import { createMaster, createSlave } from "@/feature/ethercat/testutil";
import { HTTP } from "@/feature/http";
import { createHTTPServer } from "@/feature/http/testutil";
import { Kafka } from "@/feature/kafka";
import { createKafkaCluster } from "@/feature/kafka/testutil";
import { LabJack } from "@/feature/labjack";
import { Logix } from "@/feature/logix";
import { createController } from "@/feature/logix/testutil";
import { Modbus } from "@/feature/modbus";
import { MQTT } from "@/feature/mqtt";
import { createBroker } from "@/feature/mqtt/testutil";
import { NI } from "@/feature/ni";
import { createTypedNIDevice } from "@/feature/ni/task/testutil";
import { OPCUA } from "@/feature/opcua";
import { RTSP } from "@/feature/rtsp";
import { createCamera, createRack as createCameraRack } from "@/feature/rtsp/testutil";
import { Serial } from "@/feature/serial";
import { createPort, createPortRack } from "@/feature/serial/testutil";
import { Sift } from "@/feature/sift";
import { createSiftEnvironment } from "@/feature/sift/testutil";
import { TCP } from "@/feature/tcp";
import { createServer } from "@/feature/tcp/testutil";
import { UDP } from "@/feature/udp";
import { createSocket } from "@/feature/udp/testutil";
import { WebSocket } from "@/feature/websocket";
import { createServer as createWebSocketServer } from "@/feature/websocket/testutil";
import { renderWithDeviceForm } from "@/platform/device/testutil";
import { Modals } from "@/platform/modals";
import { findDialogTriggerByText } from "@/testutil";

const client = createTestClient();

const createRack = async (): Promise<rack.Rack> =>
  await client.racks.create({ name: uniqueName("rack") });

interface Entry {
  key: string;
  name: string;
}

const root = deep.path<{ config: { device: string } }>();

const SelectSlave = (): ReactElement => (
  <EtherCAT.Device.SelectSlave path={root.config.device} />
);

/** The select of each type, a device for it, and items that its menu has. */
const CASES: [resource.Type, FC, () => Promise<Entry>, string[]][] = [
  [
    "can_bus",
    CAN.Bus.Select,
    async () => await createBus(client, (await createBusRack(client)).key),
    ["Edit connection", "Rename", "Change handle"],
  ],
  [
    "ethercat_slave",
    SelectSlave,
    async () =>
      await createSlave(client, await createMaster(client, (await createRack()).key)),
    ["Disable", "Rename", "Change handle"],
  ],
  [
    "http_server",
    HTTP.Server.Select,
    async () => await createHTTPServer(client),
    ["Edit connection", "Create read task", "Rename", "Change handle"],
  ],
  [
    "kafka_cluster",
    Kafka.Cluster.Select,
    async () => await createKafkaCluster(client),
    ["Edit connection", "Create read task", "Rename", "Change handle"],
  ],
  [
    "labjack_device",
    LabJack.Device.Select,
    async () =>
      await client.labjack.devices.create({
        rack: (await createRack()).key,
        name: uniqueName("labjack"),
        serial: Math.floor(Math.random() * 0xfffffffe) + 1,
        connection: "LJM_ctUSB",
        model: "t7",
      }),
    ["Replace device", "Create read task", "Rename", "Change handle"],
  ],
  [
    "logix_controller",
    Logix.Controller.Select,
    async () => await createController(client),
    ["Edit connection", "Create read task", "Rename", "Change handle"],
  ],
  [
    "modbus_server",
    Modbus.Server.Select,
    async () =>
      await client.modbus.servers.create({
        rack: (await createRack()).key,
        name: uniqueName("modbus"),
        connection: { transport: "tcp", address: { host: "localhost", port: 502 } },
      }),
    ["Edit connection", "Create read task", "Rename", "Change handle"],
  ],
  [
    "mqtt_broker",
    MQTT.Broker.Select,
    async () => await createBroker(client),
    ["Edit connection", "Create Sparkplug edge node", "Rename", "Change handle"],
  ],
  [
    "ni_device",
    NI.Device.Select,
    async () => await createTypedNIDevice(client, (await createRack()).key),
    ["Replace device", "Create analog read task", "Rename", "Change handle"],
  ],
  [
    "opcua_server",
    OPCUA.Device.Select,
    async () =>
      await client.opcua.servers.create({
        rack: (await createRack()).key,
        name: uniqueName("opcua"),
        connection: { endpoint: "opc.tcp://localhost:4840" },
      }),
    ["Edit connection", "Create read task", "Rename", "Change handle"],
  ],
  [
    "rtsp_camera",
    RTSP.Camera.Select,
    async () => await createCamera(client, (await createCameraRack(client)).key),
    ["Edit connection", "Create read task", "Rename", "Change handle"],
  ],
  [
    "serial_port",
    Serial.Port.Select,
    async () => await createPort(client, (await createPortRack(client)).key),
    ["Edit connection"],
  ],
  [
    "sift_environment",
    Sift.Environment.Select,
    async () => await createSiftEnvironment(client),
    ["Edit connection", "Create stream task", "Rename", "Change handle"],
  ],
  [
    "tcp_server",
    TCP.Server.Select,
    async () => await createServer(client, (await createRack()).key),
    ["Edit connection", "Rename", "Change handle"],
  ],
  [
    "udp_socket",
    UDP.Socket.Select,
    async () => await createSocket(client),
    ["Edit connection", "Rename", "Change handle"],
  ],
  [
    "websocket_server",
    WebSocket.Server.Select,
    async () => await createWebSocketServer(client, (await createRack()).key),
    ["Edit connection", "Rename", "Change handle"],
  ],
];

const expectMenu = async (find: () => HTMLElement, items: string[]): Promise<void> => {
  // Search results replace the options, so each try finds its target again.
  const menu = await waitFor(() => {
    fireEvent.contextMenu(find());
    return screen.getByRole("menu");
  });
  for (const item of [...items, "Copy", "Delete", "Reload Console"])
    await within(menu).findByText(item);
  expect(within(menu).queryByText("Move to new folder")).toBeNull();
};

describe("device menus in the selects of the task forms", () => {
  it.each(CASES)(
    "should open the menu of a %s on the chosen one and in the list",
    async (_, Select, create, items) => {
      const { key, name } = await create();
      await renderWithDeviceForm(
        <Tree.Context>
          <Select />
          <Modals.Stack />
        </Tree.Context>,
        { deviceKey: key, client },
      );
      const trigger = await findDialogTriggerByText(name);
      await expectMenu(() => trigger, items);
      fireEvent.keyDown(document.body, { key: "Escape", code: "Escape" });
      await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
      fireEvent.click(trigger);
      fireEvent.change(await screen.findByPlaceholderText(/Search/), {
        target: { value: name },
      });
      await expectMenu(
        () => screen.getByRole("option", { name: new RegExp(name) }),
        items,
      );
    },
  );
});

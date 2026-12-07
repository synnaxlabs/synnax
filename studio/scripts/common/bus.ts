// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { mkdtemp, rm } from "node:fs/promises";
import os from "node:os";
import path from "node:path";

import { type rack, serial, type Synnax, udp } from "@synnaxlabs/client";
import type { Locator } from "playwright";

import { capture, fixtures } from "@/index";

import {
  add,
  addField,
  newMessage,
  PANES,
  selectMessage,
  setFraming,
  setPrefix,
} from "./icd";
import { type Connection, connectServerScript } from "./server";
import { fieldItem, recordTask, setText, type TaskShot } from "./task";

/**
 * The integrations of the serial, TCP, and UDP devices. A video enables only these, so
 * the Driver finds no other hardware on the computer that records it.
 */
export const INTEGRATIONS = ["serial", "tcp", "udp"];

/** section returns the form section with the given title. */
const section = (scope: Locator, title: string): Locator =>
  scope
    .locator(".lyra-form-section")
    .filter({ has: scope.page().getByRole("heading", { name: title, exact: true }) })
    .first();

/** The scale of the serial docs, on the port that the docs name. */
export const SCALE: Connection = {
  command: "Connect serial device",
  title: "Serial device",
  name: "Scale",
  fill: async (session, modal) => {
    await setText(session, modal, "Port", "/dev/ttyUSB0");
    await setText(session, modal, "Baud rate", "115200");
  },
};

/** The gas analyzer of the TCP docs, at the address that the docs name. */
export const GAS_ANALYZER: Connection = {
  command: "Connect TCP device",
  title: "TCP device",
  name: "Gas analyzer",
  fill: async (session, modal) => {
    await setText(session, modal, "Host", "192.168.1.20");
    await setText(session, modal, "Port", "4001");
  },
};

/** The flow controller of the UDP docs, at the addresses that the docs name. */
export const FLOW_CONTROLLER: Connection = {
  command: "Connect UDP device",
  title: "UDP device",
  name: "Flow controller",
  fill: async (session, modal) => {
    await setText(session, section(modal, "Local"), "Port", "5006");
    await session.click(fieldItem(modal, "Remote address").getByRole("checkbox"));
    const remote = section(modal, "Remote");
    await session.waitFor(fieldItem(remote, "Host"));
    await session.hold(400);
    await setText(session, remote, "Host", "192.168.1.30");
    await setText(session, remote, "Port", "5005");
  },
};

/** openWide logs in and widens the devices toolbar to the width of the task videos. */
const openWide = async (session: capture.CaptureSession): Promise<void> => {
  await capture.logIn(session);
  await capture.openToolbar(session, "device");
  await capture.resizeToolbar(session, 400);
};

/**
 * connectScript returns a script that connects the device on camera. The toolbar is
 * wide enough to show the full name and address of the new device.
 */
export const connectScript = (
  connection: Connection,
): ((session: capture.CaptureSession) => Promise<void>) =>
  connectServerScript(connection, openWide);

/** A device of the serial, TCP, or UDP docs, which a task shot creates off camera. */
export interface Device {
  /** The integration of the device, which names the rack of the Driver that runs it. */
  make: "serial" | "tcp" | "udp";
  name: string;
  /**
   * Starts the simulated device. Returns a create for the record of the device on a
   * rack, and a stop for the simulator.
   */
  start: () => Promise<{ create: Create; stop: () => Promise<void> }>;
}

/** Create creates the record of a device on a rack. */
type Create = (client: Synnax, rack: rack.Key) => Promise<void>;

/**
 * legacyDevice returns a create for a device of make at location, whose properties
 * reach the simulator. The devices toolbar shows location.
 */
const legacyDevice =
  (
    make: Device["make"],
    name: string,
    location: string,
    properties: Record<string, unknown>,
  ): Create =>
  async (client, rack) => {
    await client.devices.create({
      key: crypto.randomUUID(),
      name,
      make,
      model: make,
      location,
      rack,
      configured: true,
      properties,
    });
  };

/**
 * serialDevice returns a device on the port of a simulated serial device. The port is a
 * link in a new temporary directory, so the toolbar shows the port of the docs instead.
 */
export const serialDevice = (name: string): Device => ({
  make: "serial",
  name,
  start: async () => {
    const dir = await mkdtemp(path.join(os.tmpdir(), "studio-serial-"));
    const port = path.join(dir, "port");
    const sim = await fixtures.simulator({ protocol: "serial", path: port });
    return {
      create: legacyDevice(
        "serial",
        name,
        "/dev/ttyUSB0",
        serial.propertiesZ.parse({ port, baudRate: 115200 }),
      ),
      stop: async () => {
        await sim.stop();
        await rm(dir, { recursive: true, force: true });
      },
    };
  },
});

/** The port of the simulated TCP device, which the TCP docs name. */
const TCP_PORT = 4001;

/** tcpDevice returns a TCP server on a simulated TCP device. */
export const tcpDevice = (name: string): Device => ({
  make: "tcp",
  name,
  start: async () => {
    const sim = await fixtures.simulator({ protocol: "tcp", port: TCP_PORT });
    return {
      create: async (client, rack) => {
        await client.tcp.servers.create({
          rack,
          name,
          address: { host: "127.0.0.1", port: TCP_PORT },
        });
      },
      stop: sim.stop,
    };
  },
});

/** The ports of the UDP docs: the device takes datagrams on 5005 and sends to 5006. */
const UDP_DEVICE_PORT = 5005;
const UDP_LOCAL_PORT = 5006;

/** udpDevice returns a device on a simulated UDP device. */
export const udpDevice = (name: string): Device => ({
  make: "udp",
  name,
  start: async () => {
    const host = "127.0.0.1";
    const sim = await fixtures.simulator({
      protocol: "udp",
      port: UDP_DEVICE_PORT,
      peerPort: UDP_LOCAL_PORT,
    });
    return {
      create: legacyDevice(
        "udp",
        name,
        `${host}:${UDP_DEVICE_PORT}`,
        udp.propertiesZ.parse({
          localPort: UDP_LOCAL_PORT,
          remote: { host, port: UDP_DEVICE_PORT },
        }),
      ),
      stop: sim.stop,
    };
  },
});

/** create creates the device on the rack of the Driver that runs its integration. */
const create = async (make: Device["make"], createOn: Create): Promise<void> => {
  const client = fixtures.connect();
  try {
    const [r] = await client.racks.retrieve({ integrations: make });
    await createOn(client, r.key);
  } finally {
    await client.close();
  }
};

/**
 * busTaskScript returns a script that starts a simulated device, creates it off camera,
 * and records a task shot on its entries or targets. The script module must export
 * `driver = true`.
 */
export const busTaskScript =
  (device: Device, shot: Omit<TaskShot, "device" | "area">) =>
  async (session: capture.CaptureSession): Promise<void> => {
    const { create: createOn, stop } = await device.start();
    try {
      await create(device.make, createOn);
      await capture.logIn(session);
      await capture.clearPanel(session);
      await recordTask(session, { device: device.name, area: PANES, ...shot });
    } finally {
      await stop();
    }
  };

/**
 * sendSetpoint returns task channels that add a target with a new text message, set its
 * framing to delimited when `framing` is set, and add a setpoint field at position 1
 * after the prefix `SET`. The field sends the commands of a channel.
 */
export const sendSetpoint =
  ({ task, framing }: { task: string; framing: boolean }): TaskShot["channels"] =>
  async (session, form) => {
    await add(session, form, "Add target");
    await newMessage(session, form, "text");
    if (framing) {
      await setFraming(session, form, { task, type: "Delimited" });
      await selectMessage(session, form);
    }
    await setPrefix(session, form, "SET");
    await addField(session, form, "setpoint", async (s, pane) => {
      await setText(s, pane, "Position", "1");
    });
  };

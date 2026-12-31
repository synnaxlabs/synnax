// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Locator } from "playwright";

import { capture, fixtures } from "@/index";

import { DRIVER, fieldItem, rackItem, recordTask, type TaskShot } from "./task";

/** A device and how to connect it from the Console. */
export interface Connection {
  /** The name of the rack that connects to the server. Defaults to the Driver. */
  rack?: string;
  /** The palette command that opens the connect dialog. */
  command: string;
  /** The entry of the server in the dialog that the devices toolbar opens. */
  title: string;
  /** The name to give the server. */
  name: string;
  /** The prefix of the id of the server's tree item. Defaults to `device:`. */
  treePrefix?: string;
  /** Fills the fields of the protocol. */
  fill: (session: capture.CaptureSession, modal: Locator) => Promise<void>;
}

/** A simulated server and how to connect it from the Console. */
export interface Server extends Connection {
  /** The simulated server that the rack connects to. */
  server: fixtures.SimulatorOptions;
}

/**
 * The integrations of the servers. A connect video enables only these, so the Driver
 * finds no hardware on the computer that records it.
 */
export const INTEGRATIONS = ["opc", "modbus", "http"];

/** nameInput returns the name input at the top of a connect form. */
export const nameInput = (modal: Locator): Locator =>
  modal.getByRole("textbox", { name: "Name", exact: true }).first();

export const MODBUS: Server = {
  server: { protocol: "modbus", port: 5020 },
  command: "Connect Modbus server",
  title: "Modbus server",
  name: "Pump skid PLC",
  treePrefix: "modbus_server:",
  fill: async (session, modal) => {
    await session.click(modal.getByLabel(/^Host/).first());
    await session.type("127.0.0.1");
    await session.hold(300);
    await session.click(fieldItem(modal, "Port").locator("input").first());
    await session.press("ControlOrMeta+a");
    await session.type("5020");
  },
};

export const OPCUA: Server = {
  server: { protocol: "opcua", port: 4840 },
  command: "Connect OPC UA server",
  title: "OPC UA server",
  name: "Furnace controller",
  treePrefix: "opcua_server:",
  fill: async (session, modal) => {
    await session.click(fieldItem(modal, "Endpoint").locator("input").first());
    await session.press("ControlOrMeta+a");
    await session.type("opc.tcp://127.0.0.1:4840");
  },
};

export const HTTP: Server = {
  server: { protocol: "http", port: 8081 },
  command: "Connect HTTP server",
  title: "HTTP server",
  name: "Weather station",
  treePrefix: "http_server:",
  fill: async (session, modal) => {
    await session.click(fieldItem(modal, "Host").locator("input").first());
    await session.type("127.0.0.1");
    await session.hold(300);
    await session.click(fieldItem(modal, "Port").locator("input").first());
    await session.press("ControlOrMeta+a");
    await session.type("8081");
    await session.hold(300);
    await session.click(
      fieldItem(modal, "Health check").getByText("Custom", { exact: true }),
      { text: true },
    );
    await session.hold(400);
    await session.click(fieldItem(modal, "Request").locator("input").first());
    await session.type("/health");
    await session.hold(300);
    const encryption = fieldItem(modal, "Encryption");
    await encryption.scrollIntoViewIfNeeded();
    await session.click(encryption.getByText("None", { exact: true }), { text: true });
  },
};

/** The rack of the Core, which runs the MQTT, Kafka, and Sift tasks. */
export const CORE_RACK = "Node 1";

export const MQTT: Server = {
  server: { protocol: "mqtt", port: 1883 },
  rack: CORE_RACK,
  command: "Connect an MQTT broker",
  title: "MQTT broker",
  name: "Plant broker",
  treePrefix: "mqtt_broker:",
  fill: async (session, modal) => {
    await session.click(modal.getByLabel(/^Host/).first());
    await session.type("127.0.0.1");
  },
};

export const KAFKA: Server = {
  server: { protocol: "kafka", port: 9092 },
  rack: CORE_RACK,
  command: "Connect Kafka cluster",
  title: "Kafka cluster",
  name: "Plant cluster",
  treePrefix: "kafka_cluster:",
  fill: async (session, modal) => {
    await session.click(fieldItem(modal, "Host").locator("input").first());
    await session.type("localhost");
  },
};

/**
 * browseNodes returns task channels that open MyObject in the OPC UA browser and drag
 * each of `nodes` from it into the channel list.
 */
export const browseNodes =
  (nodes: string[]): TaskShot["channels"] =>
  async (session, form) => {
    const browser = form.locator(".console-opc-browser").first();
    const node = (name: string): Locator =>
      browser.getByRole("treeitem").filter({ hasText: new RegExp(`^${name}$`) });
    await session.waitFor(node("MyObject"));
    await session.click(node("MyObject"), { text: true });
    const list = form.locator(".console-channel-list").first();
    for (const name of nodes) {
      await session.waitFor(node(name));
      await node(name).scrollIntoViewIfNeeded();
      await session.hold(400);
      await session.drag(node(name), list);
      await session.waitFor(list.getByRole("option").filter({ hasText: name }));
      await session.hold(500);
    }
  };

/**
 * fillForm names the server in its open connect form, fills the fields of the protocol,
 * and waits for the Driver to test the connection. The Driver is the only rack, so the
 * form selects it.
 */
const fillForm = async (
  session: capture.CaptureSession,
  modal: Locator,
  { name, fill, rack = DRIVER }: Connection,
): Promise<void> => {
  const input = nameInput(modal);
  await session.waitFor(input);
  await session.zoom(modal);
  await session.hold(800);

  await session.click(input, { text: true });
  await session.press("ControlOrMeta+a");
  await session.type(name);
  await session.hold(400);

  await fill(session, modal);
  await session.waitFor(
    fieldItem(modal, "Connect from").getByText(rack, { exact: true }),
  );
  await session.hold(800);

  await capture.clickButton(session, "Connect");
  session.endZoom();
  await session.waitForHidden(modal);
};

/** connect connects a server through its palette command. */
export const connect = async (
  session: capture.CaptureSession,
  server: Connection,
): Promise<void> => {
  await capture.commandPalette(session, server.command);
  await fillForm(session, session.page.locator(capture.MODAL).first(), server);
};

/**
 * serverTaskScript returns a script that connects a simulated server off camera and
 * records a task shot on it. The script module must export `driver = true`.
 */
export const serverTaskScript =
  (server: Server, shot: Omit<TaskShot, "device">) =>
  async (session: capture.CaptureSession): Promise<void> => {
    const sim = await fixtures.simulator(server.server);
    try {
      await capture.logIn(session);
      await capture.clearPanel(session);
      await connect(session, server);
      await recordTask(session, {
        device: server.name,
        rack: server.rack,
        treePrefix: server.treePrefix,
        ...shot,
      });
    } finally {
      await sim.stop();
    }
  };

/**
 * connectServerScript returns a script that connects a server on camera from the
 * devices toolbar, with its simulator running when it has one. The server then shows
 * under its rack. `open` reaches the Console before recording, and defaults to the
 * login form. With `palette`, the shot opens the form through the server's command,
 * for a server whose entry in the connect dialog lies below the frame. The script
 * module must export `driver = true` when the server connects from the Driver.
 */
export const connectServerScript =
  (
    server: Connection | Server,
    open: (session: capture.CaptureSession) => Promise<void> = capture.logIn,
    { palette = false }: { palette?: boolean } = {},
  ) =>
  async (session: capture.CaptureSession): Promise<void> => {
    // The serial, TCP, and UDP dialogs save a device untested, so they need no server.
    const sim = "server" in server ? await fixtures.simulator(server.server) : null;
    try {
      const { page } = session;
      await open(session);
      await capture.clearPanel(session);
      await session.moveTo({ x: 800, y: 450 });

      session.startRecording();
      await session.hold(1500);

      await capture.openToolbar(session, "device");
      await session.hold(600);
      const modal = page.locator(capture.MODAL).first();
      if (palette) await capture.commandPalette(session, server.command);
      else {
        await capture.clickToolbarCreate(session);
        const entry = modal
          .getByRole("button")
          .filter({ hasText: server.title })
          .first();
        await session.waitFor(entry);
        await session.zoom(modal);
        await session.hold(1200);
        await session.click(entry, { text: true, zoom: false });
      }
      await fillForm(session, modal, server);
      await session.hold(600);

      const rack = rackItem(page, server.rack ?? DRIVER);
      await session.waitFor(rack);
      await session.click(rack, { text: true });
      await session.waitFor(
        capture.treeItem(page, server.treePrefix ?? "device:", server.name),
      );
      await session.moveTo({ x: 1000, y: 500 });
      await session.hold(3000);
    } finally {
      await sim?.stop();
    }
  };

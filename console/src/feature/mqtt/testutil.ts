// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type mqtt, rack, type Synnax, task } from "@synnaxlabs/client";
import { startRackHeartbeat } from "@synnaxlabs/client/testutil";
import { TimeStamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { screen, within } from "@testing-library/react";
import { onTestFinished } from "vitest";

import { Broker } from "@/feature/mqtt/broker";
import { bindingsOf, type StoredProperties } from "@/feature/mqtt/task/stored";
import { awaitCommand, clickListButton } from "@/platform/task/testutil";

export interface CreateBrokerOptions {
  /** The channels that the broker binds, as the task forms read them. */
  properties?: Partial<StoredProperties>;
  /** Defaults to a new rack. */
  rack?: rack.Key;
}

/** Creates an MQTT broker on the live Core. */
export const createBroker = async (
  client: Synnax,
  { properties, rack: rackKey }: CreateBrokerOptions = {},
): Promise<mqtt.broker.Broker> =>
  await client.mqtt.brokers.create({
    rack: rackKey ?? (await createRack(client)).key,
    name: uniqueName("mqtt_broker"),
    address: { host: "localhost", port: 1883 },
    ...bindingsOf({ read: {}, write: {}, edge: {}, ...properties }),
  });

export interface ScannerReply {
  variant?: "success" | "error";
  message?: string;
  description?: string;
  data?: object;
}

export interface Scanner {
  /** Answers the next command of the scan task, and returns that command. */
  answer: (reply: ScannerReply) => Promise<task.Command>;
  /** Waits for the next command of the scan task, and does not answer it. */
  next: () => Promise<task.Command>;
  /** Answers cmd, which next returned. */
  reply: (cmd: task.Command, reply: ScannerReply) => Promise<void>;
}

/**
 * Creates a scan task on the rack and answers its commands in place of the Core. The
 * rack reports as running until the test ends, because an outage fails a command wait.
 * Open it before the command goes out.
 */
export const openScanner = async (
  client: Synnax,
  rackKey: rack.Key,
): Promise<Scanner> => {
  const rck = await client.racks.retrieve({ key: rackKey });
  onTestFinished(await startRackHeartbeat(client, rck));
  const scanTask = await rck.createTask({
    name: uniqueName("MQTT scanner"),
    type: Broker.SCAN_TYPE,
    config: {},
  });
  const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
  onTestFinished(() => streamer.close());
  const next = async () => await awaitCommand(streamer, scanTask.key);
  const reply = async (
    cmd: task.Command,
    { variant = "success", message = "", description, data }: ScannerReply,
  ) => {
    await client.statuses.set({
      owner: task.resourceID(scanTask.key),
      name: scanTask.name,
      variant,
      message,
      description,
      time: TimeStamp.now(),
      details: { running: true, cmd: cmd.key, data },
    });
  };
  return {
    answer: async (r) => {
      const cmd = await next();
      await reply(cmd, r);
      return cmd;
    },
    next,
    reply,
  };
};

/** Opens the Add data dialog of a task form, and returns queries scoped to it. */
export const openAddData = async () => {
  await clickListButton("Add data");
  return within(await screen.findByRole("dialog"));
};

/** Creates a rack that runs the MQTT integration on the live Core. */
export const createRack = async (client: Synnax): Promise<rack.Rack> =>
  await client.racks.create({
    name: uniqueName("mqtt_rack"),
    integrations: [rack.integrationZ.enum.mqtt],
  });

/** Creates a typed MQTT broker on the live Core. */
export const createTypedBroker = async (
  client: Synnax,
  rack: rack.Key,
  overrides: Partial<mqtt.broker.New> = {},
): Promise<mqtt.broker.Broker> =>
  await client.mqtt.brokers.create({
    rack,
    name: uniqueName("mqtt_broker"),
    address: { host: "mqtt.example.com" },
    ...overrides,
  });

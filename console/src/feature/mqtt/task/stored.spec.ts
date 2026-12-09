// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it } from "vitest";

import { MQTT } from "@/feature/mqtt";
import { createRack, createTypedBroker } from "@/feature/mqtt/testutil";

const BINDINGS = {
  reads: [
    {
      type: "plain" as const,
      topic: "plant/a#b",
      message: "m1",
      pointer: "/temp",
      index: 10,
      channel: 11,
    },
    {
      type: "sparkplug" as const,
      group: "plant",
      edgeNode: "line1",
      device: "",
      tag: "zone 1/temp",
      index: 20,
      channel: 21,
    },
  ],
  writes: [
    { type: "plain" as const, topic: "plant/set", field: "f1", channel: 31 },
    {
      type: "sparkplug" as const,
      group: "plant",
      edgeNode: "line1",
      device: "ovenA",
      tag: "setpoint",
      channel: 32,
    },
  ],
  edgeCommands: [{ group: "plant", edgeNode: "line1", tag: "mode", channel: 41 }],
};

const propertiesOf = (bindings: typeof BINDINGS) =>
  MQTT.Task.storedBrokerOf({ key: "b", name: "Broker", rack: 1, ...bindings })
    .properties;

describe("MQTT.Task stored bindings", () => {
  it("should key the bindings of a broker as the task forms read them", () => {
    expect(propertiesOf(BINDINGS)).toEqual({
      read: {
        "plant/a#b#m1": { index: 10, channels: { "/temp": 11 } },
        "spBv1.0/plant/line1//zone 1/temp": { index: 20, channels: { "": 21 } },
      },
      write: { "plant/set#f1": 31, "spBv1.0/plant/line1/ovenA/setpoint": 32 },
      edge: { "spBv1.0/plant/line1//mode": 41 },
    });
  });

  it("should turn stored channels back into the same bindings", () => {
    expect(MQTT.Task.bindingsOf(propertiesOf(BINDINGS))).toEqual(BINDINGS);
  });

  it("should leave out a read with no index and a binding with no channel", () => {
    expect(
      MQTT.Task.bindingsOf({
        read: {
          "plant/a#m1": { index: 0, channels: { "/x": 5 } },
          "plant/b#m2": { index: 7, channels: { "/x": 0 } },
          "plant/c": { index: 7, channels: { "/x": 8 } },
        },
        write: { "plant/set#f1": 0 },
        edge: { "spBv1.0/plant/line1//mode": 0 },
      }),
    ).toEqual({ reads: [], writes: [], edgeCommands: [] });
  });
});

describe("MQTT.Task.saveStored", () => {
  const client = createTestClient();

  const createIndexed = async (name: string) => {
    const index = await client.channels.create({
      name: uniqueName(`${name}_time`),
      dataType: "timestamp",
      isIndex: true,
    });
    const ch = await client.channels.create({
      name: uniqueName(name),
      dataType: "float64",
      index: index.key,
    });
    return { index: index.key, channel: ch.key };
  };

  /** Creates a broker that reads one message on two indexes. */
  const createTwoIndexBroker = async () => {
    const temp = await createIndexed("temp");
    const hum = await createIndexed("hum");
    const message = uuid.create();
    const read = { type: "plain" as const, topic: "plant/a", message };
    const reads = [
      { ...read, pointer: "/temp", ...temp },
      { ...read, pointer: "/hum", ...hum },
    ];
    const rack = await createRack(client);
    const broker = await createTypedBroker(client, rack.key, { reads });
    return { broker, reads, message };
  };

  it("should keep the reads of a message on another index when a deploy leaves it alone", async () => {
    const { broker, reads } = await createTwoIndexBroker();
    const field = uuid.create();
    const stored = MQTT.Task.storedBrokerOf(broker);
    const cmd = await client.channels.create({
      name: uniqueName("cmd"),
      dataType: "float64",
      virtual: true,
    });
    const before = stored.properties;
    const properties = {
      ...before,
      write: { ...before.write, [`plant/set#${field}`]: cmd.key },
    };
    await MQTT.Task.saveStored(client, { ...stored, properties }, before);
    const saved = await client.mqtt.brokers.retrieve({ key: broker.key });
    expect(saved.reads).toEqual(reads);
    expect(saved.writes).toEqual([
      { type: "plain", topic: "plant/set", field, channel: cmd.key },
    ]);
  });

  it("should replace every read of a message that a deploy changes", async () => {
    const { broker, message } = await createTwoIndexBroker();
    const stored = MQTT.Task.storedBrokerOf(broker);
    const next = await createIndexed("next");
    const before = stored.properties;
    const properties = {
      ...before,
      read: {
        ...before.read,
        [`plant/a#${message}`]: {
          index: next.index,
          channels: { "/temp": next.channel },
        },
      },
    };
    await MQTT.Task.saveStored(client, { ...stored, properties }, before);
    const saved = await client.mqtt.brokers.retrieve({ key: broker.key });
    expect(saved.reads).toEqual([
      {
        type: "plain",
        topic: "plant/a",
        message,
        pointer: "/temp",
        ...next,
      },
    ]);
  });
});

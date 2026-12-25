// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { deep, uuid } from "@synnaxlabs/x";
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
      channel: 11,
    },
    {
      type: "sparkplug" as const,
      group: "plant",
      edgeNode: "line1",
      device: "",
      tag: "zone 1/temp",
      channel: 21,
    },
  ],
  writes: [
    { type: "plain" as const, topic: "plant/set", field: "f1", channel: 31 },
    { type: "message" as const, topic: "plant/set", channel: 33 },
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
        "plant/a#b#m1": { channels: { "/temp": 11 } },
        "spBv1.0/plant/line1//zone 1/temp": { channels: { "": 21 } },
      },
      write: {
        "plant/set#f1": 31,
        "plant/set#": 33,
        "spBv1.0/plant/line1/ovenA/setpoint": 32,
      },
      edge: { "spBv1.0/plant/line1//mode": 41 },
    });
  });

  it("should turn stored channels back into the same bindings", () => {
    expect(MQTT.Task.bindingsOf(propertiesOf(BINDINGS))).toEqual(BINDINGS);
  });

  it("should store every read of a message", () => {
    const read = { type: "plain" as const, topic: "plant/a", message: "m1" };
    const reads = [
      { ...read, pointer: "/temp", channel: 11 },
      { ...read, pointer: "/hum", channel: 12 },
    ];
    const properties = propertiesOf({ ...BINDINGS, reads });
    expect(properties.read).toEqual({
      "plant/a#m1": { channels: { "/temp": 11, "/hum": 12 } },
    });
    expect(MQTT.Task.bindingsOf(properties).reads).toEqual(reads);
  });

  it("should turn the bindings of a plain topic in the Sparkplug B namespace back into plain bindings", () => {
    const topic = "spBv1.0/plant/DDATA/line1/ovenA";
    const message = uuid.create();
    const field = uuid.create();
    const read = { type: "plain" as const, topic, message };
    const bindings = {
      reads: [
        { ...read, pointer: "/temp", channel: 11 },
        { ...read, pointer: "/hum", channel: 12 },
      ],
      writes: [{ type: "plain" as const, topic, field, channel: 31 }],
      edgeCommands: [],
    };
    expect(MQTT.Task.bindingsOf(propertiesOf(bindings))).toEqual(bindings);
  });

  it("should leave out a binding with no channel and a key that names no message", () => {
    expect(
      MQTT.Task.bindingsOf({
        read: {
          "plant/b#m2": { channels: { "/x": 0 } },
          "plant/c": { channels: { "/x": 8 } },
        },
        write: { "plant/set#f1": 0 },
        edge: { "spBv1.0/plant/line1//mode": 0 },
      }),
    ).toEqual({ reads: [], writes: [], edgeCommands: [] });
  });
});

describe("MQTT.Task.saveStored", () => {
  const client = createTestClient();

  const createKey = async (name: string) => {
    const [ch] = await client.channels.create([
      {
        name: uniqueName(name),
        dataType: "float64",
      },
    ]);
    return ch.key;
  };

  /** Creates a broker that reads two fields of one message. */
  const createTwoFieldBroker = async () => {
    const temp = await createKey("temp");
    const hum = await createKey("hum");
    const message = uuid.create();
    const read = { type: "plain" as const, topic: "plant/a", message };
    const reads = [
      { ...read, pointer: "/temp", channel: temp },
      { ...read, pointer: "/hum", channel: hum },
    ];
    const rack = await createRack(client);
    const broker = await createTypedBroker(client, rack.key, { reads });
    return { broker, reads, message };
  };

  it("should keep the channel of a whole message until a field takes it", async () => {
    const [whole, cmd] = await client.channels.create(
      ["whole", "cmd"].map((name) => ({
        name: uniqueName(name),
        dataType: "float64",
        virtual: true,
      })),
    );
    const rack = await createRack(client);
    const kept = { type: "message" as const, topic: "plant/set", channel: whole.key };
    const { key } = await createTypedBroker(client, rack.key, { writes: [kept] });
    /** Deploys a task that changes the command channels of the broker. */
    const deploy = async (change: (write: Record<string, channel.Key>) => void) => {
      const stored = MQTT.Task.storedBrokerOf(
        await client.mqtt.brokers.retrieve({ key }),
      );
      const before = deep.copy(stored.properties);
      change(stored.properties.write);
      await MQTT.Task.saveStored(client, stored, before);
      return (await client.mqtt.brokers.retrieve({ key })).writes;
    };
    const [other, field] = [uuid.create(), uuid.create()];
    const plain = {
      type: "plain" as const,
      topic: "plant/other",
      field: other,
      channel: cmd.key,
    };
    const writes = await deploy((write) => {
      write[`plant/other#${other}`] = cmd.key;
    });
    expect(writes).toEqual([kept, plain]);
    const taken = await deploy((write) => {
      delete write["plant/set#"];
      write[`plant/set#${field}`] = whole.key;
    });
    expect(taken).toEqual([
      plain,
      { type: "plain", topic: "plant/set", field, channel: whole.key },
    ]);
  });

  it("should keep the reads of a message that a deploy leaves alone", async () => {
    const { broker, reads, message } = await createTwoFieldBroker();
    const field = uuid.create();
    const stored = MQTT.Task.storedBrokerOf(broker);
    expect(stored.properties.read[`plant/a#${message}`].channels).toEqual({
      "/temp": reads[0].channel,
      "/hum": reads[1].channel,
    });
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

  it("should store a write after a person deletes the channel of another", async () => {
    const gone = await createKey("gone");
    const cmd = await createKey("cmd");
    const { key: rack } = await createRack(client);
    const { key } = await createTypedBroker(client, rack, {
      writes: [{ type: "message", topic: "plant/old", channel: gone }],
    });
    await client.mqtt.brokers.retrieve({ key });
    await client.channels.delete(gone);
    const retrieve = async () => await client.mqtt.brokers.retrieve({ key });
    await expect.poll(async () => (await retrieve()).writes).toEqual([]);
    const stored = MQTT.Task.storedBrokerOf(await retrieve());
    const before = stored.properties;
    const properties = { ...before, write: { "plant/new#": cmd } };
    await MQTT.Task.saveStored(client, { ...stored, properties }, before);
    expect((await retrieve()).writes).toEqual([
      { type: "message", topic: "plant/new", channel: cmd },
    ]);
  });

  it("should replace every read of a message that a deploy changes", async () => {
    const { broker, message } = await createTwoFieldBroker();
    const stored = MQTT.Task.storedBrokerOf(broker);
    const next = await createKey("next");
    const before = stored.properties;
    const properties = {
      ...before,
      read: {
        ...before.read,
        [`plant/a#${message}`]: { channels: { "/temp": next } },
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
        channel: next,
      },
    ]);
  });
});

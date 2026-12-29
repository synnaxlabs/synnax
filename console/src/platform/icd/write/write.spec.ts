// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, http, icd } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it, onTestFinished } from "vitest";

import { ICD } from "@/platform/icd";

const createBinaryField = (
  name: string,
  kind: icd.BinaryField["kind"],
  startBit: number,
): icd.BinaryField =>
  icd.binaryFieldZ.parse({ key: uuid.create(), name, kind, startBit, bitLength: 8 });

const createTextField = (name: string, position: number): icd.TextField =>
  icd.textFieldZ.parse({ key: uuid.create(), name, encoding: "delimited", position });

const createMessage = (payload: icd.Message["payload"]): icd.Message => ({
  key: uuid.create(),
  name: "command",
  payload,
  replies: [],
});

const createJSONMessage = (fields: icd.JSONField[]): icd.Message =>
  createMessage({ format: "json", fields });

const createBinaryMessage = (
  fields: icd.BinaryField[],
  identifier?: icd.Identifier,
): icd.Message => createMessage({ format: "binary", identifier, fields });

const createField = (
  name: string,
  type: icd.JSONField["type"],
  rest: Partial<icd.JSONField> = {},
): icd.JSONField => icd.jsonFieldZ.parse({ name, pointer: `/${name}`, type, ...rest });

const onChannel = (
  field: { key: icd.FieldKey },
  channel = 0,
): icd.ChannelWriteBinding => ({
  type: "channel",
  field: field.key,
  channel,
});

describe("ICD.Write.create bindings", () => {
  it("should put each field with no default on a channel, and leave the rest unbound", () => {
    const setpoint = createField("setpoint", "float");
    const mode = createField("mode", "string", { default: "auto" });
    expect(ICD.Write.create(createJSONMessage([setpoint, mode])).bindings).toEqual([
      onChannel(setpoint),
    ]);
  });

  it("should put the first field on a channel when every field has a default", () => {
    const mode = createField("mode", "string", { default: "auto" });
    const open = createField("open", "boolean", { default: false });
    expect(ICD.Write.create(createJSONMessage([mode, open])).bindings).toEqual([
      onChannel(mode),
    ]);
  });

  it("should put the first field on a channel when only a rule value remains", () => {
    const mode = createField("mode", "string", { default: "auto" });
    const open = createField("open", "boolean", { default: false });
    const message = icd.messageZ.parse({
      name: "command",
      payload: {
        format: "json",
        match: { type: "boolean", pointer: "/open", value: true },
        fields: [mode, open],
      },
    });
    expect(ICD.Write.create(message).bindings).toEqual([
      onChannel(mode),
      { type: "value", field: open.key, value: { type: "boolean", value: true } },
    ]);
  });

  it("should drop a bound field that the message does not have", () => {
    const setpoint = createField("setpoint", "float");
    const gone = createField("gone", "float");
    expect(
      ICD.Write.create(createJSONMessage([setpoint]), [setpoint.key, gone.key])
        .bindings,
    ).toEqual([onChannel(setpoint)]);
  });

  it("should put each field of a text message on a channel", () => {
    const level = createTextField("level", 1);
    const message = createMessage({
      format: "text",
      delimiter: ",",
      prefix: "",
      fields: [level],
    });
    expect(ICD.Write.create(message).bindings).toEqual([onChannel(level)]);
  });
});

/** Creates an unsigned field that multiplexor selects when it holds one of values. */
const createSelected = (
  name: string,
  startBit: number,
  multiplexor: icd.BinaryField,
  multiplexValues: number[],
): icd.BinaryField => ({
  ...createBinaryField(name, "unsigned", startBit),
  multiplexor: multiplexor.key,
  multiplexValues,
});

describe("ICD.Write.create bindings of a multiplexed binary message", () => {
  it("should put no field on a channel that a fixed multiplexor never selects", () => {
    const mode = icd.binaryFieldZ.parse({
      key: uuid.create(),
      name: "mode",
      kind: "unsigned",
      startBit: 0,
      bitLength: 8,
      default: "1",
    });
    const low = createSelected("low", 8, mode, [1]);
    const high = createSelected("high", 8, mode, [2]);
    const sub = createSelected("sub", 16, high, [0]);
    expect(
      ICD.Write.create(createBinaryMessage([mode, low, high, sub]), [high.key])
        .bindings,
    ).toEqual([onChannel(low)]);
  });

  it("should put a field that selects no other field on a channel before a multiplexor", () => {
    const mode = icd.binaryFieldZ.parse({
      ...createBinaryField("mode", "unsigned", 0),
      default: "1",
    });
    const low = icd.binaryFieldZ.parse({
      ...createSelected("low", 8, mode, [1]),
      default: "0",
    });
    const count = icd.binaryFieldZ.parse({
      ...createBinaryField("count", "unsigned", 16),
      default: "0",
    });
    expect(ICD.Write.create(createBinaryMessage([mode, low, count])).bindings).toEqual([
      onChannel(low),
    ]);
  });

  it("should select the fields of the identifier value", () => {
    const id = createBinaryField("id", "unsigned", 0);
    const valve = createSelected("valve", 8, id, [4]);
    const speed = createSelected("speed", 8, id, [5]);
    const message = createBinaryMessage([id, valve, speed], {
      type: "field",
      field: id.key,
      value: { type: "unsigned", value: "4" },
    });
    expect(ICD.Write.create(message).bindings).toEqual([onChannel(valve)]);
  });
});

describe("ICD.Write.select", () => {
  const mode = createBinaryField("mode", "unsigned", 0);
  const low = createSelected("low", 8, mode, [1]);
  const high = createSelected("high", 8, mode, [2]);
  const count = createBinaryField("count", "unsigned", 16);
  const message = createBinaryMessage([mode, low, high, count]);

  it("should move the channels to the fields that a fixed multiplexor selects", () => {
    const fixed: icd.WriteBinding = {
      type: "value",
      field: mode.key,
      value: { type: "unsigned", value: "2" },
    };
    expect(
      ICD.Write.select(message, [fixed, onChannel(low, 7), onChannel(count, 9)]),
    ).toEqual([fixed, onChannel(count, 9), onChannel(high)]);
  });

  it("should put each field on a channel when the multiplexor takes a channel", () => {
    expect(
      ICD.Write.select(message, [onChannel(mode, 3), onChannel(count, 9)]),
    ).toEqual([
      onChannel(mode, 3),
      onChannel(count, 9),
      onChannel(low),
      onChannel(high),
    ]);
  });
});

describe("ICD.Write.channeled", () => {
  const mode = icd.binaryFieldZ.parse({
    ...createBinaryField("mode", "unsigned", 0),
    default: "1",
  });
  const low = createSelected("low", 8, mode, [1]);
  const high = createSelected("high", 8, mode, [2]);
  const message = createBinaryMessage([mode, low, high]);

  it("should be true when a field that the message sends is on a channel", () => {
    expect(ICD.Write.channeled(message, [onChannel(low)])).toBe(true);
  });

  it("should be false when only a field that a fixed multiplexor never selects is on a channel", () => {
    expect(ICD.Write.channeled(message, [onChannel(high)])).toBe(false);
  });

  it("should be false when only a field that the message lacks is on a channel", () => {
    const gone = createBinaryField("gone", "unsigned", 16);
    expect(ICD.Write.channeled(message, [onChannel(gone)])).toBe(false);
  });
});

describe("ICD.Write.commandName", () => {
  it("should name the command channel of a field after the prefix and the field", () => {
    const field = icd.jsonFieldZ.parse({
      name: "pump speed",
      pointer: "/speed",
      type: "float",
    });
    expect(ICD.Write.commandName("plant_pumps", field)).toBe(
      "plant_pumps_pump_speed_cmd",
    );
  });
});

describe("ICD.Write.addMessages", () => {
  const client = createTestClient();

  it("should send the time of each write from a timestamp field with no default", async () => {
    const time = createField("time", "timestamp", { timeFormat: "unix_ms" });
    const setpoint = createField("setpoint", "float");
    const { icd: key, messages } = await ICD.Write.addMessages({
      client,
      formats: new Map(),
      targets: [],
      name: uniqueName("valves"),
      messages: [{ name: "command", fields: [time, setpoint] }],
    });
    onTestFinished(async () => await client.icds.delete(key));
    const payload = {
      format: "json",
      fields: [{ ...time, default: { type: "now" } }, setpoint],
    };
    expect(messages[0].payload).toEqual(payload);
    const [stored] = (await client.icds.retrieve({ key })).messages;
    expect(stored.payload).toEqual(payload);
  });

  it("should give a message the HTTP request that it names", async () => {
    const http = icd.httpRequestZ.parse({ method: "PUT", path: "/valves" });
    const { icd: key, messages } = await ICD.Write.addMessages({
      client,
      formats: new Map(),
      targets: [],
      name: uniqueName("valves"),
      messages: [
        { name: "PUT /valves", fields: [], http },
        { name: "command", fields: [] },
      ],
    });
    onTestFinished(async () => await client.icds.delete(key));
    expect(messages.map((m) => m.http)).toEqual([http, undefined]);
    const stored = (await client.icds.retrieve({ key })).messages;
    expect(stored.map((m) => m.http)).toEqual([http, undefined]);
  });
});

describe("ICD.Write.create", () => {
  it("should put each bound field on a channel, even one with a default", () => {
    const setpoint = createField("setpoint", "float");
    const mode = createField("mode", "string", { default: "auto" });
    const message = icd.messageZ.parse({
      name: "command",
      payload: { format: "json", fields: [setpoint, mode] },
    });
    expect(ICD.Write.create(message, [mode.key]).bindings).toEqual([
      onChannel(mode),
      onChannel(setpoint),
    ]);
  });
});

describe("ICD.Write.create value rules", () => {
  it("should send the value of a value match rule from the field it reads", () => {
    const kind = createField("kind", "string");
    const rpm = createField("rpm", "float");
    const message = icd.messageZ.parse({
      name: "pump",
      payload: {
        format: "json",
        match: { type: "string", pointer: "/kind", value: "rpm" },
        fields: [kind, rpm],
      },
    });
    expect(ICD.Write.create(message, [kind.key, rpm.key]).bindings).toEqual([
      { type: "value", field: kind.key, value: { type: "string", value: "rpm" } },
      onChannel(rpm),
    ]);
  });
});

describe("ICD.Write.create value rules of another type", () => {
  const rpm = createField("rpm", "float");
  const ruled = (field: icd.JSONField, match: icd.JSONMatch) =>
    icd.messageZ.parse({
      name: "pump",
      payload: { format: "json", match, fields: [field, rpm] },
    });

  it("should send a number rule value as the type of the field it reads", () => {
    const kind = createField("kind", "integer", { default: "0" });
    const message = ruled(kind, { type: "float", pointer: "/kind", value: 1 });
    expect(ICD.Write.create(message).bindings).toEqual([
      { type: "value", field: kind.key, value: { type: "integer", value: "1" } },
      onChannel(rpm),
    ]);
  });

  it("should put the field on a channel when its type cannot hold the rule value", () => {
    const kind = createField("kind", "integer", { default: "0" });
    const message = ruled(kind, { type: "float", pointer: "/kind", value: 1.5 });
    expect(ICD.Write.create(message).bindings).toEqual([
      onChannel(kind),
      onChannel(rpm),
    ]);
  });
});

describe("ICD.Write.unbind", () => {
  it("should clear the channel of each channel binding and keep fixed values", () => {
    const setpoint = createField("setpoint", "float");
    const mode = createField("mode", "string");
    const message: icd.WriteMessage = {
      message: "8d6a1ec4-7c8e-4f0a-9b8e-0c7f0d5c1a02",
      bindings: [
        onChannel(setpoint, 12),
        { type: "value", field: mode.key, value: { type: "string", value: "auto" } },
      ],
    };
    expect(ICD.Write.unbind(message)).toEqual({
      ...message,
      bindings: [onChannel(setpoint), message.bindings[1]],
    });
  });
});

describe("ICD.Write.configureChannels", () => {
  const client = createTestClient();

  /**
   * Creates an ICD with a message of a float field x and a float field y, and a write
   * of it to address that binds x to no channel.
   */
  const createWrite = async (prefix: string, address: string) => {
    const x = createField("x", "float");
    const y = createField("y", "float");
    const message = createJSONMessage([x, y]);
    const ic = await client.icds.create({
      name: uniqueName("valve"),
      messages: [message],
    });
    onTestFinished(async () => await client.icds.delete(ic.key));
    const write: ICD.Write.CommandTarget = {
      icd: ic.key,
      message: { message: message.key, bindings: [onChannel(x)] },
      naming: { address, name: (field) => ICD.Write.commandName(prefix, field) },
    };
    return { x, y, write };
  };

  /** @returns a channel with the name that a new command channel of field takes. */
  const createCommandChannel = async (prefix: string, field: icd.JSONField) =>
    (
      await client.channels.create({
        name: ICD.Write.commandName(prefix, field),
        dataType: "float64",
        virtual: true,
      })
    ).key;

  /** @returns the name of the channel at key. */
  const nameOf = async (key: channel.Key) => (await client.channels.retrieve(key)).name;

  it("should give a field the channel of a removed field of its name at its address", async () => {
    const prefix = uniqueName("pump");
    const { x, write } = await createWrite(prefix, "PUT /a");
    const former = await createCommandChannel(prefix, x);
    const record = { [`PUT /a#${uuid.create()}`]: former };
    await ICD.Write.configureChannels(client, record, [write], []);
    expect(write.message.bindings).toEqual([onChannel(x, former)]);
    expect(record[`PUT /a#${x.key}`]).toBe(former);
  });

  it.each([
    ["a field that the message has", (y: icd.JSONField) => `PUT /a#${y.key}`],
    ["another address", () => `POST /a#${uuid.create()}`],
  ])(
    "should create a channel for a field, not take one that the record holds for %s",
    async (_, keyOf) => {
      const prefix = uniqueName("pump");
      const { x, y, write } = await createWrite(prefix, "PUT /a");
      const former = await createCommandChannel(prefix, x);
      const record = { [keyOf(y)]: former };
      await ICD.Write.configureChannels(client, record, [write], []);
      const [binding] = write.message.bindings;
      if (binding.type !== "channel") throw new Error("expected a channel binding");
      expect(binding.channel).not.toBe(former);
      expect(await nameOf(binding.channel)).toBe(
        `${ICD.Write.commandName(prefix, x)}_2`,
      );
      expect(record[`PUT /a#${x.key}`]).toBe(binding.channel);
    },
  );

  describe("whole message", () => {
    /** @returns the key of a channel whose name no command channel of a field takes. */
    const createWhole = async (dataType = "float64") =>
      (
        await client.channels.create({
          name: uniqueName("renamed"),
          dataType,
          virtual: true,
        })
      ).key;

    it("should give the only field with a channel the channel of its message, and drop the entry", async () => {
      const { x, write } = await createWrite(uniqueName("pump"), "T");
      const whole = await createWhole();
      const record = { "T#": whole };
      await ICD.Write.configureChannels(client, record, [write], []);
      expect(write.message.bindings).toEqual([onChannel(x, whole)]);
      expect(record).toEqual({ [`T#${x.key}`]: whole });
    });

    it("should drop the entry when a field already has its channel", async () => {
      const { x, y, write } = await createWrite(uniqueName("pump"), "T");
      const whole = await createWhole();
      write.message.bindings = [onChannel(x, whole), onChannel(y)];
      const record: Record<string, channel.Key> = { "T#": whole };
      await ICD.Write.configureChannels(client, record, [write], []);
      expect(write.message.bindings).toContainEqual(onChannel(x, whole));
      expect(record[`T#${x.key}`]).toBe(whole);
      expect(record).not.toHaveProperty(["T#"]);
    });

    it("should create a channel for each field when two fields have one", async () => {
      const { x, y, write } = await createWrite(uniqueName("pump"), "T");
      write.message.bindings = [onChannel(x), onChannel(y)];
      const whole = await createWhole();
      const record: Record<string, channel.Key> = { "T#": whole };
      await ICD.Write.configureChannels(client, record, [write], []);
      expect(write.message.bindings).not.toContainEqual(onChannel(x, whole));
      expect(write.message.bindings).not.toContainEqual(onChannel(y, whole));
      expect(record["T#"]).toBe(whole);
      expect(Object.keys(record)).toHaveLength(3);
    });

    it("should create a channel when the channel of the message cannot carry the field", async () => {
      const { x, write } = await createWrite(uniqueName("pump"), "T");
      const whole = await createWhole("string");
      const record = { "T#": whole };
      await ICD.Write.configureChannels(client, record, [write], []);
      expect(write.message.bindings).not.toEqual([onChannel(x, whole)]);
      expect(record["T#"]).toBe(whole);
    });

    it("should not take the channel of a message that another task binds", async () => {
      const { x, write } = await createWrite(uniqueName("pump"), "T");
      const other = await createWrite(uniqueName("valve"), "U");
      const whole = await createWhole();
      other.write.message.bindings = [onChannel(other.x, whole)];
      const record = { "T#": whole };
      await ICD.Write.configureChannels(client, record, [write], [other.write]);
      expect(write.message.bindings).not.toEqual([onChannel(x, whole)]);
      expect(record["T#"]).toBe(whole);
    });
  });

  it("should not take the channel of another write at its address", async () => {
    const prefix = uniqueName("pump");
    const valve = await createWrite(prefix, "T");
    const pump = await createWrite(prefix, "T");
    const held = await createCommandChannel(prefix, valve.x);
    valve.write.message.bindings = [onChannel(valve.x, held)];
    const record = { [`T#${valve.x.key}`]: held };
    // The write that holds the channel comes last, so it has not kept it yet.
    await ICD.Write.configureChannels(client, record, [pump.write, valve.write], []);
    const [binding] = pump.write.message.bindings;
    if (binding.type !== "channel") throw new Error("expected a channel binding");
    expect(binding.channel).not.toBe(held);
    expect(await nameOf(binding.channel)).toBe(
      `${ICD.Write.commandName(prefix, pump.x)}_2`,
    );
    expect(record).toEqual({
      [`T#${valve.x.key}`]: held,
      [`T#${pump.x.key}`]: binding.channel,
    });
  });

  it("should keep the channel of an earlier write when a later one fails", async () => {
    const prefix = uniqueName("pump");
    const valve = await createWrite(prefix, "T");
    const pump = await createWrite(prefix, "U");
    // The Core refuses a channel with no name.
    pump.write.naming.name = () => "";
    const record: Record<string, channel.Key> = {};
    await expect(
      ICD.Write.configureChannels(client, record, [valve.write, pump.write], []),
    ).rejects.toThrow();
    const [binding] = valve.write.message.bindings;
    if (binding.type !== "channel") throw new Error("expected a channel binding");
    expect(await nameOf(binding.channel)).toBe(ICD.Write.commandName(prefix, valve.x));
    expect(record).toEqual({ [`T#${valve.x.key}`]: binding.channel });
    expect(pump.write.message.bindings).toEqual([onChannel(pump.x)]);
  });

  it("should give the channel of a removed field to the first write that takes it", async () => {
    const prefix = uniqueName("pump");
    const valve = await createWrite(prefix, "T");
    const pump = await createWrite(prefix, "T");
    const former = await createCommandChannel(prefix, valve.x);
    const record = { [`T#${uuid.create()}`]: former };
    await ICD.Write.configureChannels(client, record, [valve.write, pump.write], []);
    expect(valve.write.message.bindings).toEqual([onChannel(valve.x, former)]);
    const [binding] = pump.write.message.bindings;
    if (binding.type !== "channel") throw new Error("expected a channel binding");
    expect(binding.channel).not.toBe(former);
    expect(await nameOf(binding.channel)).toBe(
      `${ICD.Write.commandName(prefix, pump.x)}_2`,
    );
  });

  it.each([
    ["binds", (ch: channel.Key) => ch],
    ["reads at its key", () => 0],
  ])(
    "should not take the channel of a removed field that another task %s",
    async (_, boundOf) => {
      const prefix = uniqueName("pump");
      const valve = await createWrite(prefix, "T");
      const pump = await createWrite(prefix, "T");
      const held = await createCommandChannel(prefix, valve.x);
      valve.write.message.bindings = [onChannel(valve.x, boundOf(held))];
      const record = { [`T#${valve.x.key}`]: held };
      await ICD.Write.configureChannels(client, record, [pump.write], [valve.write]);
      const [binding] = pump.write.message.bindings;
      if (binding.type !== "channel") throw new Error("expected a channel binding");
      expect(binding.channel).not.toBe(held);
      expect(await nameOf(binding.channel)).toBe(
        `${ICD.Write.commandName(prefix, pump.x)}_2`,
      );
      expect(record).toEqual({
        [`T#${valve.x.key}`]: held,
        [`T#${pump.x.key}`]: binding.channel,
      });
    },
  );
});

describe("ICD.Write.retrieveOthers", () => {
  const client = createTestClient();

  it("should read the messages of each ICD that icdsOf names for another task", async () => {
    const { key: rack } = await client.racks.create({ name: uniqueName("http_rack") });
    const server = await client.http.servers.create({
      rack,
      name: uniqueName("http_server"),
      address: { host: "api.example.com" },
    });
    const message = icd.messageZ.parse({
      name: "PUT /valves",
      payload: { format: "json", fields: [createField("setpoint", "float")] },
      http: icd.httpRequestZ.parse({ method: "PUT", path: "/valves" }),
    });
    const { key } = await client.icds.create({
      name: uniqueName("valves"),
      messages: [message],
    });
    const config = http.writeConfigZ.parse({
      device: server.key,
      endpoints: [
        { key: "e1", disabled: true, icd: key, message: { message: message.key } },
      ],
    });
    const written = await client.tasks.create({
      name: uniqueName("write"),
      type: "http_write",
      rack,
      config,
    });
    onTestFinished(async () => {
      await client.tasks.delete(written.key);
      await client.icds.delete(key);
    });
    const read: ICD.Messages[] = [];
    await ICD.Write.retrieveOthers(
      client,
      { type: "http_write", task: null, device: server.key },
      {
        config: http.writeConfigZ,
        icdsOf: ({ endpoints }) => endpoints.flatMap(({ icd }) => icd ?? []),
        targetsOf: (_, messages) => {
          read.push(messages);
          return [];
        },
      },
    );
    expect(read).toHaveLength(1);
    expect(read[0].get(key)?.map(({ key }) => key)).toEqual([message.key]);
  });
});

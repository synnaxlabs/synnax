// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, icd } from "@synnaxlabs/client";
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

describe("ICD.Write.suit", () => {
  it("should put each field with no default on a channel, and leave the rest unbound", () => {
    const setpoint = createField("setpoint", "float");
    const mode = createField("mode", "string", { default: "auto" });
    expect(ICD.Write.suit([], createJSONMessage([setpoint, mode]))).toEqual([
      onChannel(setpoint),
    ]);
  });

  it("should put the first field on a channel when every field has a default", () => {
    const mode = createField("mode", "string", { default: "auto" });
    const open = createField("open", "boolean", { default: false });
    expect(ICD.Write.suit([], createJSONMessage([mode, open]))).toEqual([
      onChannel(mode),
    ]);
  });

  it("should put the first field on a channel when only fixed values remain", () => {
    const mode = createField("mode", "string", { default: "auto" });
    const open = createField("open", "boolean", { default: false });
    const fixed: icd.WriteBinding = {
      type: "value",
      field: open.key,
      value: { type: "boolean", value: true },
    };
    expect(ICD.Write.suit([fixed], createJSONMessage([mode, open]))).toEqual([
      onChannel(mode),
      fixed,
    ]);
  });

  it("should keep the bindings that suit their fields", () => {
    const setpoint = createField("setpoint", "float");
    const mode = createField("mode", "string");
    const bindings: icd.WriteBinding[] = [
      { ...onChannel(setpoint, 12), dataType: "int32" },
      { type: "value", field: mode.key, value: { type: "string", value: "auto" } },
    ];
    expect(ICD.Write.suit(bindings, createJSONMessage([setpoint, mode]))).toEqual(
      bindings,
    );
  });

  it("should drop the binding of a field that the message no longer has", () => {
    const setpoint = createField("setpoint", "float");
    const gone = createField("gone", "float");
    expect(
      ICD.Write.suit(
        [onChannel(setpoint, 12), onChannel(gone, 13)],
        createJSONMessage([setpoint]),
      ),
    ).toEqual([onChannel(setpoint, 12)]);
  });

  it("should put a field on a channel when its fixed value is of another kind", () => {
    const mode = createField("mode", "integer");
    const bindings: icd.WriteBinding[] = [
      { type: "value", field: mode.key, value: { type: "string", value: "auto" } },
    ];
    expect(ICD.Write.suit(bindings, createJSONMessage([mode]))).toEqual([
      onChannel(mode),
    ]);
  });

  it("should drop a data type that a scaled field does not take", () => {
    const count = createField("count", "integer", { scale: 0.5 });
    expect(
      ICD.Write.suit(
        [{ ...onChannel(count, 12), dataType: "int64" }],
        createJSONMessage([count]),
      ),
    ).toEqual([onChannel(count, 12)]);
  });
});

describe("ICD.Write.suit of text and binary fields", () => {
  it("should keep a fixed value of the kind of a binary field", () => {
    const valve = createBinaryField("valve", "unsigned", 0);
    const fixed: icd.WriteBinding = {
      type: "value",
      field: valve.key,
      value: { type: "unsigned", value: "1" },
    };
    const setpoint = createBinaryField("setpoint", "float", 8);
    expect(ICD.Write.suit([fixed], createBinaryMessage([valve, setpoint]))).toEqual([
      fixed,
      onChannel(setpoint),
    ]);
  });

  it("should put a text field on a channel when its fixed value is not a float", () => {
    const level = createTextField("level", 1);
    const bindings: icd.WriteBinding[] = [
      { type: "value", field: level.key, value: { type: "integer", value: "3" } },
    ];
    expect(
      ICD.Write.suit(
        bindings,
        createMessage({ format: "text", delimiter: ",", prefix: "", fields: [level] }),
      ),
    ).toEqual([onChannel(level)]);
  });

  it("should keep a numeric data type of a binary field and drop any other", () => {
    const count = createBinaryField("count", "unsigned", 0);
    const gear = createBinaryField("gear", "unsigned", 8);
    const kept: icd.WriteBinding = { ...onChannel(count, 12), dataType: "uint8" };
    expect(
      ICD.Write.suit(
        [kept, { ...onChannel(gear, 13), dataType: "string" }],
        createBinaryMessage([count, gear]),
      ),
    ).toEqual([kept, onChannel(gear, 13)]);
  });
});

describe("ICD.Write.suit of a multiplexed binary message", () => {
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
      ICD.Write.suit(
        [onChannel(high, 12)],
        createBinaryMessage([mode, low, high, sub]),
      ),
    ).toEqual([onChannel(low)]);
  });

  it("should select the fields of the fixed value of a multiplexor", () => {
    const mode = createBinaryField("mode", "unsigned", 0);
    const low = createSelected("low", 8, mode, [1]);
    const high = createSelected("high", 8, mode, [2]);
    const fixed: icd.WriteBinding = {
      type: "value",
      field: mode.key,
      value: { type: "unsigned", value: "2" },
    };
    expect(ICD.Write.suit([fixed], createBinaryMessage([mode, low, high]))).toEqual([
      fixed,
      onChannel(high),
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
    expect(ICD.Write.suit([], message)).toEqual([onChannel(valve)]);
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

describe("ICD.Write.append", () => {
  it("should append each field that no held field covers, with the zero of its type", () => {
    const status = createField("status", "json");
    const message = icd.messageZ.parse({
      name: "command",
      payload: { format: "json", fields: [status] },
    });
    const code = icd.jsonFieldZ.parse({
      name: "code",
      pointer: "/status/code",
      type: "integer",
    });
    const mode = createField("mode", "boolean");
    const label = createField("label", "string", { default: "pump" });
    const actions: icd.Action[] = [];
    const appended = ICD.Write.append(ICD.actionInserter(actions), message, [
      code,
      mode,
      label,
    ]);
    expect(appended).toMatchObject([
      { pointer: "/mode", type: "boolean", default: false },
      { pointer: "/label", type: "string", default: "pump" },
    ]);
    expect(actions).toHaveLength(2);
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
      expect(record[`PUT /a#${x.key}`]).toBe(binding.channel);
    },
  );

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
    expect(record).toEqual({
      [`T#${valve.x.key}`]: held,
      [`T#${pump.x.key}`]: binding.channel,
    });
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
      expect(record).toEqual({
        [`T#${valve.x.key}`]: held,
        [`T#${pump.x.key}`]: binding.channel,
      });
    },
  );
});

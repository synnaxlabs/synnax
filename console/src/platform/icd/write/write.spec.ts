// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { icd } from "@synnaxlabs/client";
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

const createWrite = (
  bindings: icd.WriteBinding[],
  disabledBindings: icd.WriteBinding[] = [],
): icd.WriteMessage => ({
  message: "8d6a1ec4-7c8e-4f0a-9b8e-0c7f0d5c1a02",
  bindings,
  disabledBindings,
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
    const write = createWrite([fixed, onChannel(low, 7), onChannel(count, 9)]);
    expect(ICD.Write.select(message, write)).toEqual(
      createWrite([fixed, onChannel(count, 9), onChannel(high)], [onChannel(low, 7)]),
    );
  });

  it("should give a field its channel back when the multiplexor selects it again", () => {
    const fixed = (value: string): icd.WriteBinding => ({
      type: "value",
      field: mode.key,
      value: { type: "unsigned", value },
    });
    const first = createWrite([fixed("2"), onChannel(low, 7), onChannel(count, 9)]);
    const away = ICD.Write.select(message, first);
    const back = ICD.Write.select(message, ICD.Write.withBinding(away, fixed("1")));
    expect(back.bindings).toEqual([fixed("1"), onChannel(count, 9), onChannel(low, 7)]);
    // The other field had no channel yet, so it leaves nothing.
    expect(back.disabledBindings).toEqual([]);
  });

  it("should put each field on a channel when the multiplexor takes a channel", () => {
    const write = createWrite([onChannel(mode, 3), onChannel(count, 9)]);
    expect(ICD.Write.select(message, write)).toEqual(
      createWrite([
        onChannel(mode, 3),
        onChannel(count, 9),
        onChannel(low),
        onChannel(high),
      ]),
    );
  });
});

describe("ICD.Write switches", () => {
  const speed = createField("speed", "float");
  const mode = createField("mode", "string");
  const auto: icd.WriteBinding = {
    type: "value",
    field: mode.key,
    value: { type: "string", value: "auto" },
  };

  describe("withDefault", () => {
    it.each([
      ["channel", onChannel(speed, 12), auto],
      ["fixed value", auto, onChannel(speed, 12)],
    ])("should switch the field off and keep its %s", (_, off, rest) => {
      expect(ICD.Write.withDefault(createWrite([off, rest]), off.field)).toEqual(
        createWrite([rest], [off]),
      );
    });

    it("should leave a write that does not send the field alone", () => {
      const write = createWrite([auto]);
      expect(ICD.Write.withDefault(write, speed.key)).toBe(write);
    });
  });

  describe("withChannel", () => {
    it("should give a field the channel that it had when it was switched off", () => {
      const write = createWrite([auto], [onChannel(speed, 12)]);
      expect(ICD.Write.withChannel(write, speed.key)).toEqual(
        createWrite([auto, onChannel(speed, 12)]),
      );
    });

    it.each([
      ["no binding", createWrite([]), speed],
      ["a fixed value", createWrite([auto]), mode],
      ["a switched off fixed value", createWrite([], [auto]), mode],
    ])("should give a field with %s a new channel", (_, write, field) => {
      expect(ICD.Write.withChannel(write, field.key)).toEqual(
        createWrite([onChannel(field)]),
      );
    });
  });

  describe("withBinding", () => {
    it("should replace the binding of the field in its place", () => {
      const write = createWrite([auto, onChannel(speed, 12)]);
      expect(ICD.Write.withBinding(write, onChannel(mode, 4))).toEqual(
        createWrite([onChannel(mode, 4), onChannel(speed, 12)]),
      );
    });

    it("should take the field out of the switched off ones", () => {
      const write = createWrite([onChannel(speed, 12)], [onChannel(mode, 4)]);
      expect(ICD.Write.withBinding(write, auto)).toEqual(
        createWrite([onChannel(speed, 12), auto]),
      );
    });
  });

  describe("keepChannels", () => {
    const next = createField("next speed", "integer", { pointer: speed.pointer });
    const [prior, message] = [
      createJSONMessage([speed, mode]),
      createJSONMessage([next]),
    ];

    it.each([
      ["sends", createWrite([onChannel(speed, 12)])],
      ["switched off", createWrite([auto], [onChannel(speed, 12)])],
    ])("should keep the channel of a field that the write %s", (_, before) => {
      expect(
        ICD.Write.keepChannels(createWrite([onChannel(next)]), message, before, prior),
      ).toEqual(createWrite([onChannel(next, 12)]));
    });

    it("should keep no fixed value", () => {
      const same = createField("next mode", "string", { pointer: mode.pointer });
      const write = createWrite([onChannel(same)]);
      expect(
        ICD.Write.keepChannels(
          write,
          createJSONMessage([same]),
          createWrite([auto]),
          prior,
        ),
      ).toEqual(write);
    });
  });

  describe("withoutField", () => {
    it.each([
      ["on", createWrite([auto, onChannel(speed, 12)])],
      ["off", createWrite([auto], [onChannel(speed, 12)])],
    ])("should drop a field that is switched %s", (_, write) => {
      expect(ICD.Write.withoutField(write, speed.key)).toEqual(createWrite([auto]));
    });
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
  it("should clear each channel, on or off, and keep the fixed values", () => {
    const setpoint = createField("setpoint", "float");
    const limit = createField("limit", "float");
    const mode = createField("mode", "string");
    const auto: icd.WriteBinding = {
      type: "value",
      field: mode.key,
      value: { type: "string", value: "auto" },
    };
    const write = createWrite([onChannel(setpoint, 12), auto], [onChannel(limit, 13)]);
    expect(ICD.Write.unbind(write)).toEqual(
      createWrite([onChannel(setpoint), auto], [onChannel(limit)]),
    );
  });
});

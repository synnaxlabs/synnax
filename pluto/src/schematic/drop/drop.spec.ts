// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { DataType } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Drop } from "@/schematic/drop";
import { Node } from "@/schematic/node";

let next = 1;
const createChannel = (
  name: string,
  dataType: DataType = DataType.FLOAT32,
  isIndex = false,
): Drop.Channel => ({ key: next++, name, dataType, isIndex });

const VALVE = Node.BUILTINS.get("gate_valve");

const binding = (key: number, command?: number): schematic.StateBinding =>
  schematic.stateBindingZ.parse({
    key: "active",
    source: { type: "channel", key, command },
  });

describe("Drop.configsOf", () => {
  it("should make a value for a numeric channel, labeled with its name", () => {
    const ch = createChannel("pressure");
    expect(Drop.configsOf([ch])).toEqual([
      Node.createConfig({
        variant: "value",
        label: { label: "pressure" },
        channel: ch.key,
      }),
    ]);
  });

  it.each([DataType.STRING, DataType.JSON, DataType.BYTES])(
    "should make a string display for a %s channel",
    (dataType) => {
      const ch = createChannel("status", dataType);
      expect(Drop.configsOf([ch])).toEqual([
        Node.createConfig({
          variant: "string_display",
          label: { label: "status" },
          channel: ch.key,
        }),
      ]);
    },
  );

  it("should make a value for a lone uint8 channel", () => {
    expect(Drop.configsOf([createChannel("count", DataType.UINT8)])[0].variant).toBe(
      "value",
    );
  });

  it("should make nothing for an index channel or a UUID channel", () => {
    expect(
      Drop.configsOf([
        createChannel("time", DataType.TIMESTAMP, true),
        createChannel("id", DataType.UUID),
      ]),
    ).toEqual([]);
  });

  it("should make one valve for a uint8 command and state pair", () => {
    const cmd = createChannel("ox_vlv_cmd", DataType.UINT8);
    const state = createChannel("ox_vlv_state", DataType.UINT8);
    const [config, ...rest] = Drop.configsOf([cmd, state]);
    expect(rest).toEqual([]);
    expect(config).toMatchObject({
      variant: "symbol",
      spec: { type: "builtin", name: "gate_valve" },
      label: { label: "ox_vlv" },
      states: [binding(state.key, cmd.key)],
    });
    expect(VALVE?.states[0].key).toBe("active");
  });

  it("should make one setpoint for a pair of another numeric data type", () => {
    const state = createChannel("press_state", DataType.FLOAT32);
    const cmd = createChannel("press_cmd", DataType.FLOAT32);
    expect(Drop.configsOf([state, cmd])).toEqual([
      Node.createConfig({
        variant: "setpoint",
        label: { label: "press" },
        stateChannel: state.key,
        commandChannel: cmd.key,
      }),
    ]);
  });

  it("should not pair channels of different data types", () => {
    const configs = Drop.configsOf([
      createChannel("a_cmd", DataType.UINT8),
      createChannel("a_state", DataType.FLOAT32),
    ]);
    expect(configs.map((c) => c.variant)).toEqual(["value", "value"]);
  });

  it("should pair only a _cmd channel with a _state channel", () => {
    const configs = Drop.configsOf([
      createChannel("a_cmd", DataType.UINT8),
      createChannel("a", DataType.UINT8),
    ]);
    expect(configs.map((c) => c.variant)).toEqual(["value", "value"]);
  });

  it("should not pair string channels", () => {
    const configs = Drop.configsOf([
      createChannel("msg_cmd", DataType.STRING),
      createChannel("msg_state", DataType.STRING),
    ]);
    expect(configs.map((c) => c.variant)).toEqual(["string_display", "string_display"]);
  });

  it("should keep the order of the channels, with a pair at its first channel", () => {
    const configs = Drop.configsOf([
      createChannel("temp"),
      createChannel("vlv_state", DataType.UINT8),
      createChannel("log", DataType.STRING),
      createChannel("vlv_cmd", DataType.UINT8),
    ]);
    expect(configs.map((c) => ("label" in c ? c.label.label : null))).toEqual([
      "temp",
      "vlv",
      "log",
    ]);
  });
});

describe("Drop.fill", () => {
  const value = (): Node.Config => Node.createConfig({ variant: "value" });
  const valve = (): Node.Config =>
    Node.createConfig({ variant: "symbol", spec: { type: "builtin", name: "valve" } });

  it("should bind a numeric channel to the state of a value", () => {
    const ch = createChannel("pressure");
    expect(Drop.fill(value(), [ch])).toMatchObject({ channel: ch.key });
  });

  it("should replace the channel in a full slot", () => {
    const ch = createChannel("pressure");
    const full = Node.createConfig({ variant: "value", channel: 999 });
    expect(Drop.fill(full, [ch])).toMatchObject({ channel: ch.key });
  });

  it("should bind a _cmd channel to the command of a valve", () => {
    const cmd = createChannel("vlv_cmd", DataType.UINT8);
    expect(Drop.fill(valve(), [cmd], VALVE)).toMatchObject({
      states: [{ key: "active", source: { type: "channel", command: cmd.key } }],
    });
  });

  it("should bind a pair to the state and command of a valve", () => {
    const cmd = createChannel("vlv_cmd", DataType.UINT8);
    const state = createChannel("vlv_state", DataType.UINT8);
    expect(Drop.fill(valve(), [cmd, state], VALVE)).toMatchObject({
      states: [binding(state.key, cmd.key)],
    });
  });

  it("should bind a text channel to a string display", () => {
    const ch = createChannel("status", DataType.STRING);
    const display = Node.createConfig({ variant: "string_display" });
    expect(Drop.fill(display, [ch])).toMatchObject({ channel: ch.key });
  });

  it("should bind a text _cmd channel to the command of an input", () => {
    const cmd = createChannel("msg_cmd", DataType.STRING);
    const input = Node.createConfig({ variant: "input" });
    expect(Drop.fill(input, [cmd])).toMatchObject({ commandChannel: cmd.key });
  });

  it("should refuse a numeric _cmd channel on an input, which writes text", () => {
    const cmd = createChannel("x_cmd");
    expect(Drop.fill(Node.createConfig({ variant: "input" }), [cmd])).toBeNull();
  });

  it("should bind a numeric _cmd channel to the command of a setpoint", () => {
    const cmd = createChannel("x_cmd");
    const setpoint = Node.createConfig({ variant: "setpoint" });
    expect(Drop.fill(setpoint, [cmd])).toMatchObject({ commandChannel: cmd.key });
  });

  it.each([
    ["a text channel on a valve", () => valve(), [createChannel("s", DataType.STRING)]],
    [
      "a numeric channel on a string display",
      () => Node.createConfig({ variant: "string_display" }),
      [createChannel("n")],
    ],
    ["a _cmd channel on a value", () => value(), [createChannel("x_cmd")]],
    ["an index channel", () => value(), [createChannel("t", DataType.TIMESTAMP, true)]],
    [
      "two channels that are not a pair",
      () => valve(),
      [createChannel("a"), createChannel("b")],
    ],
    [
      "three channels",
      () => valve(),
      [createChannel("a"), createChannel("b"), createChannel("c")],
    ],
  ])("should refuse %s", (_, config, channels) => {
    expect(Drop.fill(config(), channels, VALVE)).toBeNull();
  });

  it("should refuse a _cmd channel on a light, which takes no commands", () => {
    const light = Node.createConfig({
      variant: "symbol",
      spec: { type: "builtin", name: "light" },
    });
    const cmd = createChannel("lamp_cmd", DataType.UINT8);
    expect(Drop.fill(light, [cmd], Node.BUILTINS.get("light"))).toBeNull();
  });
});

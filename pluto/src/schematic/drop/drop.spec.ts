// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { DataType, uuid } from "@synnaxlabs/x";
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

describe("Drop.symbolsOf", () => {
  it("should make a readout for a numeric channel, named after it", () => {
    const ch = createChannel("pressure");
    expect(Drop.symbolsOf([ch])).toEqual([
      {
        name: "pressure",
        config: Node.createConfig({ variant: "readout", channel: ch.key }),
      },
    ]);
  });

  it.each([DataType.STRING, DataType.JSON, DataType.BYTES])(
    "should make a readout for a %s channel",
    (dataType) => {
      const ch = createChannel("status", dataType);
      expect(Drop.symbolsOf([ch])).toEqual([
        {
          name: "status",
          config: Node.createConfig({ variant: "readout", channel: ch.key }),
        },
      ]);
    },
  );

  it("should start the label of a dropped readout and a dropped valve at small", () => {
    const cmd = createChannel("fuel_vlv_cmd", DataType.UINT8);
    const state = createChannel("fuel_vlv_state", DataType.UINT8);
    const dropped = Drop.symbolsOf([createChannel("pressure"), cmd, state]);
    expect(dropped.map(({ config }) => config.variant)).toEqual(["readout", "symbol"]);
    for (const { config } of dropped)
      expect("label" in config && config.label.level).toBe("small");
  });

  it("should make a readout for a lone uint8 channel", () => {
    const [{ config }] = Drop.symbolsOf([createChannel("count", DataType.UINT8)]);
    expect(config.variant).toBe("readout");
  });

  it("should make nothing for an index channel or a UUID channel", () => {
    expect(
      Drop.symbolsOf([
        createChannel("time", DataType.TIMESTAMP, true),
        createChannel("id", DataType.UUID),
      ]),
    ).toEqual([]);
  });

  it("should make one valve for a uint8 command and state pair", () => {
    const cmd = createChannel("ox_vlv_cmd", DataType.UINT8);
    const state = createChannel("ox_vlv_state", DataType.UINT8);
    const [{ name, config }, ...rest] = Drop.symbolsOf([cmd, state]);
    expect(rest).toEqual([]);
    expect(name).toBe("ox_vlv");
    expect(config).toMatchObject({
      variant: "symbol",
      spec: { type: "builtin", name: "gate_valve" },
      states: [binding(state.key, cmd.key)],
    });
    expect(VALVE?.states[0].key).toBe("active");
  });

  it("should make one setpoint for a pair of another numeric data type", () => {
    const state = createChannel("press_state", DataType.FLOAT32);
    const cmd = createChannel("press_cmd", DataType.FLOAT32);
    expect(Drop.symbolsOf([state, cmd])).toEqual([
      {
        name: "press",
        config: Node.createConfig({
          variant: "setpoint",
          stateChannel: state.key,
          commandChannel: cmd.key,
        }),
      },
    ]);
  });

  it("should not pair channels of different data types", () => {
    const symbols = Drop.symbolsOf([
      createChannel("a_cmd", DataType.UINT8),
      createChannel("a_state", DataType.FLOAT32),
    ]);
    expect(symbols.map((s) => s.config.variant)).toEqual(["readout", "readout"]);
  });

  it("should pair only a _cmd channel with a _state channel", () => {
    const symbols = Drop.symbolsOf([
      createChannel("a_cmd", DataType.UINT8),
      createChannel("a", DataType.UINT8),
    ]);
    expect(symbols.map((s) => s.config.variant)).toEqual(["readout", "readout"]);
  });

  it("should not pair string channels", () => {
    const symbols = Drop.symbolsOf([
      createChannel("msg_cmd", DataType.STRING),
      createChannel("msg_state", DataType.STRING),
    ]);
    expect(symbols.map((s) => s.config.variant)).toEqual(["readout", "readout"]);
  });

  it("should keep the order of the channels, with a pair at its first channel", () => {
    const symbols = Drop.symbolsOf([
      createChannel("temp"),
      createChannel("vlv_state", DataType.UINT8),
      createChannel("log", DataType.STRING),
      createChannel("vlv_cmd", DataType.UINT8),
    ]);
    expect(symbols.map((s) => s.name)).toEqual(["temp", "vlv", "log"]);
  });
});

describe("Drop.fill", () => {
  const readout = (): Node.Config => Node.createConfig({ variant: "readout" });
  const valve = (): Node.Config =>
    Node.createConfig({ variant: "symbol", spec: { type: "builtin", name: "valve" } });

  it("should bind a numeric channel to the state of a readout", () => {
    const ch = createChannel("pressure");
    expect(Drop.fill(readout(), [ch])).toMatchObject({ channel: ch.key });
  });

  it("should replace the channel in a full slot", () => {
    const ch = createChannel("pressure");
    const full = Node.createConfig({ variant: "readout", channel: 999 });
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

  it.each([DataType.STRING, DataType.JSON, DataType.BYTES])(
    "should bind a %s channel to the state of a readout",
    (dataType) => {
      const ch = createChannel("status", dataType);
      expect(Drop.fill(readout(), [ch])).toMatchObject({ channel: ch.key });
    },
  );

  it("should keep the enumeration of a readout that takes another channel", () => {
    const ch = createChannel("state", DataType.UINT8);
    const enumeration = uuid.create();
    const named = Node.createConfig({ variant: "readout", enumeration });
    expect(Drop.fill(named, [ch])).toMatchObject({ channel: ch.key, enumeration });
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
      "a numeric channel on an input, which reads text",
      () => Node.createConfig({ variant: "input" }),
      [createChannel("n")],
    ],
    ["a _cmd channel on a readout", () => readout(), [createChannel("x_cmd")]],
    [
      "an index channel",
      () => readout(),
      [createChannel("t", DataType.TIMESTAMP, true)],
    ],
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

// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, schematic } from "@synnaxlabs/client";
import { describe, expect, it } from "vitest";

import { Bind } from "@/schematic/node/symbol/bind";
import { telem } from "@/telem/aether";
import { control } from "@/telem/control/aether";

const SPEC: schematic.symbol.Spec = {
  drawing: { type: "svg", markup: "<svg></svg>" },
  parts: [],
  handles: [],
  states: [
    {
      type: "enumeration",
      key: "active",
      name: "Active",
      enumeration: "a",
      match: { type: "exact" },
      default: 0,
    },
    { type: "number", key: "level", name: "Level", bounds: { lower: 0, upper: 100 } },
  ],
  commands: [],
  looks: [],
  interactions: [],
  scale: 1,
  strokeScaled: false,
};

describe("Bind.spec", () => {
  it("should replace what a binding sets on each state", () => {
    const within = { type: "within" as const, bounds: { lower: 1, upper: 2 } };
    const bound = Bind.spec(SPEC, [
      { key: "active", enumeration: "b", match: within, default: 1 },
      { key: "level", bounds: { lower: 5, upper: 10 } },
    ]);
    expect(bound.states).toEqual([
      { ...SPEC.states[0], enumeration: "b", match: within, default: 1 },
      { ...SPEC.states[1], bounds: { lower: 5, upper: 10 } },
    ]);
  });

  it("should keep a state that no binding names", () => {
    expect(Bind.spec(SPEC, []).states).toEqual(SPEC.states);
  });
});

describe("Bind.defaulted", () => {
  it("should hold each state whose binding sets a default, zero included", () => {
    expect(
      Bind.defaulted([
        { key: "active", default: 0 },
        { key: "open", default: 1 },
        { key: "level" },
      ]),
    ).toEqual(new Set(["active", "open"]));
  });
});

describe("Bind.sourced", () => {
  const bindings: Pick<schematic.StateBinding, "key" | "source">[] = [
    { key: "channel", source: { type: "channel", key: 1 } },
    { key: "local", source: { type: "local", value: 0 } },
    { key: "command", source: { type: "channel", command: 2 } },
    { key: "none" },
  ];

  it("should be true for a local value or a channel, and false otherwise", () => {
    expect(bindings.map((b) => Bind.sourced(b))).toEqual([true, true, false, false]);
  });

  it("should be true for each state that read gives a reading", () => {
    const readings = Bind.read(bindings, {});
    for (const b of bindings) expect(Bind.sourced(b)).toBe(readings.has(b.key));
  });
});

describe("Bind.channels", () => {
  it("should list each channel that a state reads or commands once", () => {
    expect(
      Bind.channels([
        { key: "active", source: { type: "channel", key: 1 } },
        { key: "level", source: { type: "local", value: 3 } },
        { key: "other", source: { type: "channel", command: 3 } },
        { key: "again", source: { type: "channel", key: 1, command: 2 } },
      ]),
    ).toEqual([1, 3, 2]);
  });
});

describe("Bind.target", () => {
  const STATES = [
    { key: "active", source: { type: "channel" as const, key: 1, command: 2 } },
    { key: "level", source: { type: "local" as const, value: 3 } },
    { key: "read", source: { type: "channel" as const, key: 4 } },
  ];
  const COMMANDS = [{ key: "vent", channel: 5 }];

  it.each([
    ["the command channel of its state", { key: "open", state: "active" }, 2],
    ["the channel that binds a command with no state", { key: "vent" }, 5],
  ])("should write %s", (_, command, channel) => {
    expect(Bind.target(command, STATES, COMMANDS)).toEqual({
      type: "channel",
      channel,
    });
  });

  it("should write a command with no state in the unit of its binding", () => {
    const commands = [{ key: "vent", channel: 5, units: "psi" }];
    expect(Bind.target({ key: "vent" }, STATES, commands)).toEqual({
      type: "channel",
      channel: 5,
      units: "psi",
    });
  });

  it("should write the local value of its state", () => {
    expect(Bind.target({ key: "set", state: "level" }, STATES, COMMANDS)).toEqual({
      type: "local",
      state: "level",
    });
  });

  it.each([
    ["a state with no command channel", { key: "open", state: "read" }],
    ["a state that the node does not bind", { key: "open", state: "other" }],
    ["no state and no binding", { key: "purge" }],
  ])("should give no target for %s", (_, command) => {
    expect(Bind.target(command, STATES, COMMANDS)).toBeUndefined();
  });
});

describe("Bind.commandChannels", () => {
  it("should give each channel that a command writes, once", () => {
    const commands: schematic.symbol.Command[] = [
      {
        key: "close",
        name: "Close",
        state: "active",
        value: { type: "fixed", value: 0 },
      },
      {
        key: "open",
        name: "Open",
        state: "active",
        value: { type: "fixed", value: 1 },
      },
      { key: "set", name: "Set", state: "level", value: { type: "ask" } },
      { key: "vent", name: "Vent", value: { type: "fixed", value: 1 } },
    ];
    expect(
      Bind.commandChannels(
        { commands },
        [
          { key: "active", source: { type: "channel", key: 1, command: 2 } },
          { key: "level", source: { type: "local", value: 3 } },
        ],
        [{ key: "vent", channel: 5 }],
      ),
    ).toEqual([2, 5]);
  });
});

describe("Bind.commandTargets", () => {
  it("should give a channel once for each unit that a command writes it in", () => {
    const ask = (key: string): schematic.symbol.Command => ({
      key,
      name: key,
      state: key,
      value: { type: "ask" },
    });
    expect(
      Bind.commandTargets(
        { commands: [ask("low"), ask("high"), ask("raw"), ask("again")] },
        [
          { key: "low", source: { type: "channel", command: 2 }, units: "psi" },
          { key: "high", source: { type: "channel", command: 2 }, units: "bar" },
          { key: "raw", source: { type: "channel", command: 2 } },
          { key: "again", source: { type: "channel", command: 2 }, units: "psi" },
        ],
        [],
      ),
    ).toEqual([
      { type: "channel", channel: 2, units: "psi" },
      { type: "channel", channel: 2, units: "bar" },
      { type: "channel", channel: 2 },
    ]);
  });
});

describe("Bind.sinks", () => {
  it("should build a number sink for each target, in its unit", () => {
    expect(
      Bind.sinks([
        { type: "channel", channel: 2 },
        { type: "channel", channel: 2, units: "psi" },
      ]),
    ).toEqual({
      "2": control.setChannelValue({ channel: 2 }),
      "2 psi": control.setChannelValue({ channel: 2, units: "psi" }),
    });
  });
});

describe("Bind.sources", () => {
  // The shortest number is the one that an entry of the state holds.
  it("should build a number source for each channel and unit that a state reads", () => {
    const shortest = true;
    expect(
      Bind.sources([
        { key: "active", source: { type: "channel", key: 1, command: 2 } },
        { key: "level", source: { type: "channel", key: 1 }, units: "bar" },
        { key: "speed", source: { type: "local", value: 3 } },
        { key: "flow" },
      ]),
    ).toEqual({
      "1": telem.streamChannelValue({ channel: 1, shortest }),
      "2": telem.streamChannelValue({ channel: 2, shortest }),
      "1 bar": telem.streamChannelValue({ channel: 1, units: "bar", shortest }),
    });
  });
});

describe("Bind.read", () => {
  it("should read a local value, a channel, and NaN for a channel with no data", () => {
    expect(
      Bind.read(
        [
          { key: "active", source: { type: "channel", key: 1 } },
          { key: "level", source: { type: "local", value: 3 } },
          { key: "flow", source: { type: "channel", key: 2 } },
          { key: "speed", source: { type: "channel", key: 3 } },
        ],
        { 1: { value: 1, stale: true }, 2: { value: null, stale: false } },
      ),
    ).toEqual(
      new Map([
        ["active", { value: 1, stale: true }],
        ["level", { value: 3 }],
        ["flow", { value: NaN, stale: false }],
        ["speed", { value: NaN }],
      ]),
    );
  });

  it("should give no reading for a state with no source or no channel", () => {
    expect(
      Bind.read(
        [
          { key: "active" },
          { key: "level", source: { type: "channel" } },
          { key: "open", source: { type: "channel", command: 1 } },
        ],
        { 1: { value: 1, stale: false } },
      ),
    ).toEqual(new Map());
  });
});

describe("Bind.stale", () => {
  it.each([
    ["one state reads stale data", [{ value: 1 }, { value: 1, stale: true }], true],
    ["every state reads fresh data", [{ value: 1 }, { value: 1, stale: false }], false],
    ["no state has a source", [], false],
  ])("should tell when %s", (_, readings, expected) => {
    expect(Bind.stale(new Map(readings.map((r, i) => [`${i}`, r])))).toBe(expected);
  });
});

describe("Bind.channelsWhere", () => {
  const STATES: Bind.Sourced[] = [
    { key: "open", source: { type: "channel", key: 1 } },
    { key: "closed", source: { type: "channel", key: 1 } },
    { key: "fault", source: { type: "channel", key: 2 } },
    { key: "mode", source: { type: "local", value: 3 } },
    { key: "level" },
  ];

  it.each<[string, string[], channel.Key[]]>([
    ["the channel of a state", ["fault"], [2]],
    ["a channel that two states read once", ["open", "closed"], [1]],
    ["the channel 0 for a local value", ["mode"], [0]],
    ["nothing for a state with no source", ["level"], []],
    ["nothing when no state passes", [], []],
  ])("should give %s", (_, passing, expected) => {
    expect(Bind.channelsWhere(STATES, (key) => passing.includes(key))).toEqual(
      expected,
    );
  });
});

describe("Bind.commanded", () => {
  it("should read the newest value on each command channel", () => {
    expect(
      Bind.commanded(
        [
          { key: "active", source: { type: "channel", key: 1, command: 2 } },
          { key: "open", source: { type: "channel", command: 3 } },
          { key: "idle", source: { type: "channel", key: 1, command: 4 } },
          { key: "level", source: { type: "local", value: 3 } },
        ],
        {
          1: { value: 0, stale: false },
          2: { value: 1, stale: false },
          3: { value: 0, stale: true },
          4: { value: null, stale: false },
        },
      ),
    ).toEqual({ 2: 1, 3: 0 });
  });
});

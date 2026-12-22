// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { describe, expect, it } from "vitest";

import { Node } from "@/schematic/node";
import {
  readoutShown,
  readoutState,
  showReadout,
} from "@/schematic/node/symbol/readoutState";

const builtin = (name: string): schematic.symbol.Spec => {
  const spec = Node.BUILTINS.get(name);
  if (spec == null) throw new Error(`no built-in named ${name}`);
  return spec;
};

const readsChannel = (key: string): schematic.StateBinding =>
  schematic.stateBindingZ.parse({ key, source: { type: "channel", key: 7 } });

const state = (spec: schematic.symbol.Spec, key: string): schematic.symbol.State => {
  const found = spec.states.find((s) => s.key === key);
  if (found == null) throw new Error(`no state ${key}`);
  return found;
};

const PUMP = builtin("pump");
const VALVE = builtin("valve");
const RATE = state(PUMP, "rate");
const RUNNING = state(PUMP, "active");

const CUSTOM: Pick<schematic.symbol.Spec, "states"> = {
  states: [
    { type: "number", key: "level", name: "Level", bounds: { lower: 0, upper: 1 } },
    {
      type: "enumeration",
      key: "mode",
      name: "Mode",
      enumeration: "4e0c1a2b-7d3f-4b6a-9c2e-1f5a8d7b3c90",
      match: { type: "exact" },
      default: 0,
    },
    {
      type: "enumeration",
      key: "fault",
      name: "Fault",
      match: { type: "exact" },
      default: 0,
    },
  ],
};

describe("readoutState", () => {
  it("should give the state of a valve", () => {
    expect(readoutState(VALVE, true, [])?.key).toBe("active");
  });

  it("should give the rate of a pump whose rate reads a channel", () => {
    expect(
      readoutState(PUMP, true, [readsChannel("active"), readsChannel("rate")]),
    ).toBe(RATE);
  });

  it.each([
    ["no binding", []],
    ["a state channel only", [readsChannel("active")]],
    [
      "a local rate",
      [
        schematic.stateBindingZ.parse({
          key: "rate",
          source: { type: "local", value: 1 },
        }),
      ],
    ],
    [
      "a rate with only a command",
      [
        schematic.stateBindingZ.parse({
          key: "rate",
          source: { type: "channel", command: 7 },
        }),
      ],
    ],
  ] as [string, schematic.StateBinding[]][])(
    "should give the state of a pump with %s",
    (_, bindings) => {
      expect(readoutState(PUMP, true, bindings)).toBe(RUNNING);
    },
  );

  it("should give the first state with an enumeration of a custom symbol", () => {
    expect(readoutState(CUSTOM, false, [])?.key).toBe("mode");
  });

  it("should pass over a state of a custom symbol that names no entries", () => {
    const [level, mode, fault] = CUSTOM.states;
    expect(readoutState({ states: [level, fault, mode] }, false, [])).toBe(mode);
  });

  it("should give a state of a custom symbol whose node picks an enumeration", () => {
    const [level, mode, fault] = CUSTOM.states;
    const picked = schematic.stateBindingZ.parse({
      key: "fault",
      enumeration: "7b1e2c3d-4f5a-4b6c-8d7e-9f0a1b2c3d4e",
    });
    expect(readoutState({ states: [level, fault, mode] }, false, [picked])).toBe(fault);
  });

  it("should give nothing for a custom symbol whose states name no entries", () => {
    expect(readoutState({ states: [CUSTOM.states[2]] }, false, [])).toBeUndefined();
  });

  it("should give no rate to a custom symbol, which reads a rate as a number", () => {
    expect(readoutState(PUMP, false, [readsChannel("rate")])).toBe(RUNNING);
  });

  it("should give the state of a valve before a rate and the first enumeration", () => {
    const spec = { states: [RATE, RUNNING, state(VALVE, "active")] };
    expect(readoutState(spec, true, [readsChannel("rate")])).toBe(spec.states[2]);
  });

  it.each(["regulator", "instrument_bubble"])(
    "should give nothing for %s, which has no enumeration",
    (name) => {
      expect(readoutState(builtin(name), true, [])).toBeUndefined();
    },
  );

  it("should give nothing while the symbol is not known", () => {
    expect(readoutState(undefined, false, [])).toBeUndefined();
  });
});

describe("readoutShown", () => {
  it.each([
    ["the state of a valve", state(VALVE, "active")],
    [
      "the state of a normally open valve",
      state(builtin("normally_open_solenoid_valve"), "active"),
    ],
    ["the rate of a pump", RATE],
  ] as const)("should show %s by default", (_, s) => {
    expect(readoutShown(s, {})).toBe(true);
  });

  it.each([
    ["the state of a pump", RUNNING],
    ["the state of a switch", state(builtin("switch"), "active")],
    ["the state of a contact", state(builtin("process_switch"), "active")],
    ["the state of a light", state(builtin("light"), "active")],
    ["a custom enumeration", CUSTOM.states[1]],
  ] as const)("should hide %s by default", (_, s) => {
    expect(readoutShown(s, {})).toBe(false);
  });

  it.each([
    ["the state of a valve", state(VALVE, "active")],
    ["the state of a pump", RUNNING],
  ] as const)("should follow a stored choice over the default of %s", (_, s) => {
    expect(readoutShown(s, { hidden: true })).toBe(false);
    expect(readoutShown(s, { hidden: false })).toBe(true);
  });
});

describe("showReadout", () => {
  it("should store a hide of a readout that shows by default", () => {
    expect(showReadout(state(VALVE, "active"), {}, false)).toEqual({ hidden: true });
  });

  it("should store a show of a readout that hides by default", () => {
    expect(showReadout(RUNNING, {}, true)).toEqual({ hidden: false });
  });

  it.each([
    ["the state of a valve", state(VALVE, "active"), true, { hidden: true }],
    ["the state of a pump", RUNNING, false, { hidden: false }],
  ] as const)(
    "should clear the choice for %s on a switch back to its default",
    (_, s, shown, readout) => {
      expect(showReadout(s, readout, shown)).toEqual({ hidden: undefined });
    },
  );

  it("should keep the side", () => {
    expect(showReadout(RUNNING, { orientation: "left" }, true)).toEqual({
      hidden: false,
      orientation: "left",
    });
  });
});

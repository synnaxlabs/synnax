// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { location } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Valves } from "@/schematic/node/valves";

type Handles = Record<string, location.Outer>;

const LINE: Handles = { "1": "left", "2": "right" };
const ANGLED: Handles = { "1": "bottom", "2": "right" };
const THREE_WAY: Handles = { "1": "bottom", "2": "left", "3": "right" };
const COIL: Handles = { ...LINE, "3": "left", "4": "top", "5": "right" };

/**
 * SHIPPED are the handles of each valve that had its own drawing before the valves
 * came from a body and an actuator. Stored lines attach to these keys.
 */
const SHIPPED: Record<string, Handles> = {
  angled_relief_valve: ANGLED,
  angled_spring_loaded_relief_valve: ANGLED,
  angled_valve: ANGLED,
  ball_valve: LINE,
  breather_valve: LINE,
  butterfly_valve_one: LINE,
  butterfly_valve_two: LINE,
  check_valve: LINE,
  check_valve_with_arrow: LINE,
  electric_regulator: COIL,
  electric_regulator_motorized: {
    "1": "left",
    "2": "left",
    "3": "right",
    "4": "top",
    "5": "right",
    "6": "left",
    "7": "right",
  },
  four_way_valve: { ...LINE, "3": "top", "4": "bottom" },
  gate_valve: LINE,
  iso_check_valve: LINE,
  manual_valve: LINE,
  needle_valve: LINE,
  normally_open_solenoid_valve: COIL,
  regulator: { ...LINE, "3": "top" },
  regulator_manual: { "1": "top", "2": "left", "3": "right" },
  relief_valve: LINE,
  solenoid_valve: COIL,
  spring_loaded_relief_valve: LINE,
  three_way_ball_valve: THREE_WAY,
  three_way_valve: THREE_WAY,
  valve: LINE,
};

describe("Valves.BUILTINS", () => {
  it.each(Object.entries(SHIPPED))(
    "should keep the handle keys and sides of %s",
    (name, handles) => {
      const spec = Valves.BUILTINS[name];
      expect(
        Object.fromEntries(spec.handles.map((h) => [h.key, h.orientation])),
      ).toEqual(handles);
    },
  );
});

describe("Valves.pairOf", () => {
  it.each<[string, Valves.Pair]>([
    ["gate_valve", { body: "gate", actuator: "none" }],
    ["solenoid_valve", { body: "gate", actuator: "solenoid" }],
    ["manual_valve", { body: "gate", actuator: "manual" }],
    ["butterfly_valve_one", { body: "butterfly", actuator: "none" }],
    ["globe_valve_pneumatic", { body: "globe", actuator: "pneumatic" }],
    ["three_way_ball_valve_cryogenic", { body: "threeBall", actuator: "cryogenic" }],
  ])("should give %s the pair that it draws", (name, pair) => {
    expect(Valves.pairOf(name)).toEqual(pair);
  });

  it.each<[string, Valves.Pair]>([
    ["valve", { body: "gate", actuator: "none" }],
    ["butterfly_valve_two", { body: "butterfly", actuator: "none" }],
  ])("should give the alias %s the pair that it draws", (name, pair) => {
    expect(Valves.pairOf(name)).toEqual(pair);
  });

  it.each([
    "check_valve",
    "check_valve_with_arrow",
    "normally_open_solenoid_valve",
    "relief_valve",
    "four_way_valve",
    "regulator",
    "constructor",
  ])("should give %s no pair", (name) => {
    expect(Valves.pairOf(name)).toBeUndefined();
  });
});

describe("piston and positioner actuators", () => {
  const BODIES = [
    "gate_valve",
    "ball_valve",
    "globe_valve",
    "butterfly_valve",
    "plug_valve",
    "diaphragm_valve",
    "needle_valve",
    "angled_valve",
    "three_way_valve",
    "three_way_ball_valve",
  ];

  it.each(["piston", "positioner"])(
    "should give each body of the grid a %s, as a built-in of its own",
    (actuator) => {
      const names = BODIES.map((body) => `${body}_${actuator}`);
      expect(names.filter((name) => Valves.BUILTINS[name] == null)).toEqual([]);
      expect(names.filter((name) => !Valves.GROUP.symbols.includes(name))).toEqual([]);
    },
  );

  it.each<[string, Valves.Pair, string]>([
    ["globe_valve_piston", { body: "globe", actuator: "piston" }, "Globe, piston"],
    [
      "butterfly_valve_positioner",
      { body: "butterfly", actuator: "positioner" },
      "Butterfly, positioner",
    ],
  ])("should give %s its pair and its name", (name, pair, shown) => {
    expect(Valves.pairOf(name)).toEqual(pair);
    expect(Valves.NAMES[name].name).toBe(shown);
  });

  it("should pick the positioner and the piston on the same body", () => {
    expect(Valves.pick("globe_valve_pneumatic", { actuator: "positioner" })).toBe(
      "globe_valve_positioner",
    );
    expect(Valves.pick("globe_valve_positioner", { actuator: "piston" })).toBe(
      "globe_valve_piston",
    );
  });

  it.each(BODIES)(
    "should keep the handles of %s on a swap to a positioner or a piston",
    (body) => {
      const sides = (name: string) =>
        Valves.BUILTINS[name].handles.map((h) => [h.key, h.orientation]);
      const pneumatic = sides(`${body}_pneumatic`);
      expect(sides(`${body}_positioner`)).toEqual(pneumatic);
      expect(sides(`${body}_piston`)).toEqual(pneumatic);
    },
  );

  it.each(["globe_valve_piston", "globe_valve_positioner"])(
    "should take a signal on each side and the top of the actuator of %s",
    (name) => {
      const spec = Valves.BUILTINS[name];
      expect(
        Object.fromEntries(spec.handles.map((h) => [h.key, h.orientation])),
      ).toEqual(COIL);
    },
  );

  it("should take a positioner's signal at its box, far left of the dome", () => {
    // Handle 3 is the signal, 4 the top of the dome, and 5 the dome's right side. The
    // positioner's box reaches about three dome radii left of the stem.
    const reach = (name: string): number => {
      const x = (key: string): number =>
        Valves.BUILTINS[name].handles.find((h) => h.key === key)?.position.x ?? NaN;
      return (x("4") - x("3")) / (x("5") - x("4"));
    };
    expect(reach("globe_valve_pneumatic")).toBeCloseTo(1, 5);
    expect(reach("globe_valve_positioner")).toBeCloseTo(50 / 16, 5);
  });

  it("should show the piston at the top of its stroke only while open", () => {
    const spec = Valves.BUILTINS.globe_valve_piston;
    const hides = (part: string) =>
      spec.looks.filter((l) => l.part === part && l.hidden === true).map((l) => l.when);
    const at = (value: number) => ({
      type: "equals",
      state: "active",
      values: [value],
    });
    expect(hides("open")).toEqual([at(0)]);
    expect(hides("shut")).toEqual([at(1)]);
    expect(spec.parts).toEqual(
      expect.arrayContaining([
        { key: "open", name: "Open", selectors: [".pluto-valve__open"] },
        { key: "shut", name: "Shut", selectors: [".pluto-valve__shut"] },
      ]),
    );
  });
});

describe("Valves.pick", () => {
  it.each<[string, Partial<Valves.Pair>, string]>([
    ["solenoid_valve", { body: "globe" }, "globe_valve_solenoid"],
    ["globe_valve_solenoid", { body: "gate" }, "solenoid_valve"],
    ["gate_valve", { actuator: "manual" }, "manual_valve"],
    ["ball_valve_motor", { actuator: "none" }, "ball_valve"],
    ["butterfly_valve_pneumatic", { actuator: "none" }, "butterfly_valve_one"],
    ["valve", { actuator: "solenoid" }, "solenoid_valve"],
    ["butterfly_valve_two", { body: "plug" }, "plug_valve"],
  ])("should change %s with %o to %s", (name, change, next) => {
    expect(Valves.pick(name, change)).toBe(next);
  });

  it("should keep the name of an alias when the pick keeps its pair", () => {
    expect(Valves.pick("valve", { body: "gate" })).toBe("valve");
  });

  it("should keep the name of a valve outside the grid", () => {
    expect(Valves.pick("check_valve", { body: "globe" })).toBe("check_valve");
  });
});

describe("Valves.ALIASES", () => {
  it.each(Object.entries(Valves.ALIASES))(
    "should draw %s as %s draws",
    (alias, name) => {
      const drawing = (n: string): string | undefined =>
        Valves.BUILTINS[n]?.drawing.markup;
      expect(drawing(alias)).toBeDefined();
      expect(drawing(alias)).toEqual(drawing(name));
    },
  );
});

describe("Valves.GROUP", () => {
  it("should leave each alias out of the symbols toolbar", () => {
    expect(
      Valves.GROUP.symbols.filter((name) => Object.hasOwn(Valves.ALIASES, name)),
    ).toEqual([]);
  });

  it("should offer each valve that is not an alias", () => {
    const names = Object.keys(Valves.BUILTINS).filter(
      (name) => !Object.hasOwn(Valves.ALIASES, name),
    );
    expect(Valves.GROUP.symbols).toEqual(names);
  });
});

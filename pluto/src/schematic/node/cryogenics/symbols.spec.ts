// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { describe, expect, it } from "vitest";

import { Node } from "@/schematic/node";
import { Cryogenics } from "@/schematic/node/cryogenics";
import { Tube } from "@/schematic/tube";

const SWITCH_ENUMERATION = "d396f0f9-46ba-45a3-b9b5-36fc8b610625";
const PUMP_ENUMERATION = "21709d6c-c7a8-41ca-89d0-6e946236491e";

type Sides = Array<[key: string, side: string]>;

/** HANDLES are the sides of the handles of each vacuum or cryogenic part. */
const HANDLES: Array<[name: string, sides: Sides]> = [
  ["vacuum_chamber", [["1", "bottom"]]],
  ["vacuum_gauge", [["1", "bottom"]]],
  [
    "cryopump",
    [
      ["1", "top"],
      ["2", "right"],
      ["3", "right"],
    ],
  ],
  [
    "ion_pump",
    [
      ["1", "top"],
      ["2", "bottom"],
    ],
  ],
  [
    "cold_trap",
    [
      ["1", "left"],
      ["2", "bottom"],
      ["3", "top"],
    ],
  ],
  ["residual_gas_analyzer", [["1", "bottom"]]],
  ["leak_detector", [["1", "top"]]],
  [
    "bake_out_heater",
    [
      ["1", "left"],
      ["2", "right"],
      ["3", "top"],
    ],
  ],
  [
    "cold_head",
    [
      ["1", "right"],
      ["2", "right"],
    ],
  ],
  [
    "temperature_stage",
    [
      ["1", "bottom"],
      ["2", "bottom"],
    ],
  ],
  ["heat_switch", [["1", "right"]]],
  [
    "dilution_unit",
    [
      ["1", "top"],
      ["2", "top"],
    ],
  ],
  [
    "superconducting_magnet",
    [
      ["1", "top"],
      ["2", "top"],
    ],
  ],
  [
    "radiation_shield",
    [
      ["1", "left"],
      ["2", "right"],
    ],
  ],
  [
    "dewar",
    [
      ["1", "top"],
      ["2", "top"],
    ],
  ],
  [
    "phase_separator",
    [
      ["1", "left"],
      ["2", "bottom"],
      ["3", "top"],
    ],
  ],
];

/** MACHINES run, as pumps do. */
const MACHINES = ["cryopump", "ion_pump", "leak_detector", "cold_head"];

/** POWERED turn on and off through the switch enumeration, with a click. */
const POWERED = [
  "residual_gas_analyzer",
  "bake_out_heater",
  "temperature_stage",
  "heat_switch",
  "dilution_unit",
];

/** STILL show no state. */
const STILL = [
  "vacuum_chamber",
  "cold_trap",
  "radiation_shield",
  "dewar",
  "phase_separator",
];

/** VACUUM hold a vacuum and no medium. */
const VACUUM = [
  "vacuum_chamber",
  "vacuum_gauge",
  "ion_pump",
  "residual_gas_analyzer",
  "leak_detector",
];

const specOf = (name: string): schematic.symbol.Spec => {
  const spec = Node.BUILTINS.get(name);
  if (spec == null) throw new Error(`expected a spec for ${name}`);
  return spec;
};

const lookOf = (spec: schematic.symbol.Spec, key: string): schematic.symbol.Look => {
  const look = spec.looks.find((l) => l.key === key);
  if (look == null) throw new Error(`expected the look ${key}`);
  return look;
};

const switchState = (enumeration: string): schematic.symbol.State => ({
  type: "enumeration",
  key: "active",
  name: "State",
  enumeration,
  match: { type: "within", bounds: { lower: 0.9, upper: 1.1 } },
  default: 0,
});

const commands = (deactivate: string, activate: string): schematic.symbol.Command[] => [
  {
    key: "deactivate",
    name: deactivate,
    state: "active",
    value: { type: "fixed", value: 0 },
  },
  {
    key: "activate",
    name: activate,
    state: "active",
    value: { type: "fixed", value: 1 },
  },
];

const CLICK: schematic.symbol.Interaction[] = [
  { type: "next", key: "click", commands: ["deactivate", "activate"] },
];

const OFF: schematic.symbol.Condition = {
  type: "equals",
  state: "active",
  values: [0],
};
const ON: schematic.symbol.Condition = { type: "equals", state: "active", values: [1] };

const LIT = {
  type: "color",
  value: { type: "fixed", value: expect.anything() },
};

describe("Vacuum and cryogenics", () => {
  it.each([
    ["dilution_unit", "M30 -24"],
    ["radiation_shield", "M-78.7 -74"],
  ])("should use size 1 for the exposed tube of %s", (name, start) => {
    const spec = specOf(name);
    const svg = new DOMParser().parseFromString(spec.drawing.markup, "image/svg+xml");
    const tube = svg.querySelector(`.pluto-cryogenic__wall[d^="${start}"]`)!;
    expect(Number(tube.getAttribute("stroke-width"))).toBe(Tube.SMALL);
    expect(Number(tube.nextElementSibling?.getAttribute("stroke-width"))).toBe(
      Tube.SMALL - 2 * Tube.WALL,
    );
  });

  it("should list each part in its group of the symbols toolbar", () => {
    expect([...Cryogenics.GROUP.symbols].sort()).toEqual(
      HANDLES.map(([n]) => n).sort(),
    );
    expect(Object.keys(Cryogenics.BUILTINS).sort()).toEqual(
      [...Cryogenics.GROUP.symbols].sort(),
    );
    expect(
      [
        ...MACHINES,
        ...POWERED,
        ...STILL,
        "vacuum_gauge",
        "superconducting_magnet",
      ].sort(),
    ).toEqual([...Cryogenics.GROUP.symbols].sort());
  });

  it("should name each part apart from the parts of the other groups", () => {
    const own = new Set(Cryogenics.GROUP.symbols);
    const others = new Set(
      Node.GROUPS.flatMap(({ symbols }) => symbols)
        .filter((s) => !own.has(s))
        .map((s) => Node.builtinName(s)),
    );
    expect(
      Cryogenics.GROUP.symbols.filter((s) => others.has(Node.builtinName(s))),
    ).toEqual([]);
  });

  it("should list its group after the test stands", () => {
    const keys = Node.GROUPS.map((g) => g.key);
    expect(keys.indexOf("cryogenics")).toBe(keys.indexOf("stands") + 1);
  });

  describe.each(HANDLES)("%s", (name, sides) => {
    it("should keep its handle keys on their sides", () => {
      expect(
        specOf(name).handles.map(({ key, orientation }) => [key, orientation]),
      ).toEqual(sides);
    });

    it("should keep each handle on the edge of its box or inside it", () => {
      for (const { position } of specOf(name).handles) {
        expect(position.x).toBeGreaterThanOrEqual(0);
        expect(position.x).toBeLessThanOrEqual(1);
        expect(position.y).toBeGreaterThanOrEqual(0);
        expect(position.y).toBeLessThanOrEqual(1);
      }
    });

    it("should draw in pixels, with strokes that keep their width", () => {
      const spec = specOf(name);
      expect(spec.scale).toBe(1);
      expect(spec.strokeScaled).toBe(false);
    });

    it("should change no whole drawing, so its steel keeps its grays", () => {
      expect(specOf(name).looks.filter((l) => l.part == null)).toEqual([]);
    });
  });

  describe("bake_out_heater", () => {
    const draw = Cryogenics.PARTS.bake_out_heater;

    it("should sit on its pipe as a line part, sized to the pipe", () => {
      expect(draw(20).drawing.markup).not.toBe(draw(6).drawing.markup);
      expect(draw(10)).toEqual(specOf("bake_out_heater"));
    });

    it("should center its box on its pipe, with its lead on top", () => {
      const at = (key: string) =>
        specOf("bake_out_heater").handles.find((h) => h.key === key)?.position;
      expect(at("1")).toEqual({ x: 0, y: 0.5 });
      expect(at("2")).toEqual({ x: 1, y: 0.5 });
      expect(at("3")).toEqual({ x: 0.5, y: 0 });
    });
  });

  describe.each(HANDLES.map(([n]) => n).filter((n) => n !== "bake_out_heater"))(
    "%s",
    (name) => {
      it("should keep one size whatever its lines", () => {
        expect(Object.hasOwn(Cryogenics.PARTS, name)).toBe(false);
      });
    },
  );

  describe.each(MACHINES)("%s", (name) => {
    const spec = specOf(name);

    it("should start and stop as a pump does, with a click", () => {
      expect(spec.states).toEqual([switchState(PUMP_ENUMERATION)]);
      expect(spec.commands).toEqual(commands("Stop", "Start"));
      expect(spec.interactions).toEqual(CLICK);
    });
  });

  describe.each(["leak_detector", "cold_head", "cryopump"])("%s", (name) => {
    it("should light its moving part in the brightest ink while it runs", () => {
      expect(lookOf(specOf(name), "rotor")).toEqual({
        key: "rotor",
        part: "rotor",
        when: ON,
        stroke: LIT,
      });
    });
  });

  describe.each(POWERED)("%s", (name) => {
    const spec = specOf(name);

    it("should turn on and off through the switch enumeration, with a click", () => {
      expect(spec.states).toEqual([switchState(SWITCH_ENUMERATION)]);
      expect(spec.commands).toEqual(commands("Turn off", "Turn on"));
      expect(spec.interactions).toEqual(CLICK);
    });
  });

  describe.each([
    "bake_out_heater",
    "temperature_stage",
    "heat_switch",
    "dilution_unit",
    "superconducting_magnet",
  ])("%s", (name) => {
    it("should light its heater while on", () => {
      expect(lookOf(specOf(name), "heater")).toEqual({
        key: "heater",
        part: "heater",
        when: ON,
        stroke: LIT,
      });
    });
  });

  describe.each([
    ["cryopump", "frost"],
    ["ion_pump", "glow"],
    ["residual_gas_analyzer", "glow"],
    ["superconducting_magnet", "field"],
    ["heat_switch", "gas"],
  ])("%s", (name, key) => {
    it(`should show its ${key} only while on`, () => {
      expect(lookOf(specOf(name), key)).toEqual({
        key,
        part: key,
        when: OFF,
        hidden: true,
      });
      expect(specOf(name).parts).toContainEqual(
        expect.objectContaining({
          key,
          selectors: [`.pluto-cryogenic__${key}`],
        }),
      );
    });
  });

  describe.each(["residual_gas_analyzer", "leak_detector"])("%s", (name) => {
    it("should light its display while on", () => {
      expect(lookOf(specOf(name), "display")).toEqual({
        key: "display",
        part: "display",
        when: ON,
        fill: LIT,
      });
    });
  });

  describe("vacuum_gauge", () => {
    const spec = specOf("vacuum_gauge");

    it("should hold the value it reads in one number state, with no command", () => {
      expect(spec.states).toEqual([
        {
          type: "number",
          key: "value",
          name: "Value",
          bounds: { lower: 0, upper: 100 },
        },
      ]);
      expect(spec.commands).toEqual([]);
      expect(spec.interactions).toEqual([]);
    });

    it("should light its display from the left up to the value it reads", () => {
      expect(lookOf(spec, "reading")).toEqual({
        key: "reading",
        part: "reading",
        motion: { type: "level", state: "value", side: "left" },
      });
    });
  });

  describe("superconducting_magnet", () => {
    it("should report while it carries current through the switch enumeration", () => {
      const spec = specOf("superconducting_magnet");
      expect(spec.states).toEqual([switchState(SWITCH_ENUMERATION)]);
      expect(spec.commands).toEqual([]);
      expect(spec.interactions).toEqual([]);
    });
  });

  describe.each(STILL)("%s", (name) => {
    it("should show no state and take no command or click", () => {
      const spec = specOf(name);
      expect(spec.states).toEqual([]);
      expect(spec.commands).toEqual([]);
      expect(spec.interactions).toEqual([]);
    });
  });

  describe.each(VACUUM)("%s", (name) => {
    it("should draw nothing in the node color, since a vacuum has no color", () => {
      const spec = specOf(name);
      expect(spec.drawing.markup).not.toContain("--pluto-symbol-display");
      expect(spec.looks.filter((l) => l.part === "solid" || l.part === "wall")).toEqual(
        [],
      );
    });
  });

  it("should fill each medium in the node color, and draw its walls in it", () => {
    for (const name of Cryogenics.GROUP.symbols) {
      const spec = specOf(name);
      const solid = spec.looks.find((l) => l.key === "solid");
      if (solid != null)
        expect({ name, solid }).toEqual({
          name,
          solid: { key: "solid", part: "solid", fill: { type: "node" } },
        });
      const wall = spec.looks.find((l) => l.key === "wall");
      if (wall != null)
        expect({ name, wall }).toEqual({
          name,
          wall: { key: "wall", part: "wall", stroke: { type: "node" } },
        });
    }
  });

  it("should draw no clip path or mask", () => {
    for (const name of Cryogenics.GROUP.symbols)
      expect({ name, markup: specOf(name).drawing.markup }).toEqual({
        name,
        markup: expect.not.stringMatching(/clip|mask/),
      });
  });
});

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
import { Stands } from "@/schematic/node/stands";

const SWITCH_ENUMERATION = "d396f0f9-46ba-45a3-b9b5-36fc8b610625";
const PUMP_ENUMERATION = "21709d6c-c7a8-41ca-89d0-6e946236491e";

type Sides = Array<[key: string, side: string]>;

/** ON_LINE are the parts that sit on a pipe, with a handle where it enters and one
 * where it leaves. */
const ON_LINE = ["quick_disconnect", "axial_fan"];

const INLINE: Sides = [
  ["1", "left"],
  ["2", "right"],
];

/** HANDLES are the sides of the handles of each test stand part. */
const HANDLES: Array<[name: string, sides: Sides]> = [
  [
    "thruster",
    [
      ["1", "left"],
      ["2", "right"],
      ["3", "top"],
      ["4", "bottom"],
    ],
  ],
  [
    "injector",
    [
      ["1", "left"],
      ["2", "top"],
    ],
  ],
  [
    "igniter",
    [
      ["1", "left"],
      ["2", "right"],
      ["3", "top"],
      ["4", "bottom"],
    ],
  ],
  [
    "gas_generator",
    [
      ["1", "left"],
      ["2", "top"],
      ["3", "right"],
    ],
  ],
  [
    "turbopump",
    [
      ["1", "left"],
      ["2", "top"],
      ["3", "bottom"],
      ["4", "top"],
      ["5", "bottom"],
      ["6", "right"],
    ],
  ],
  ["solid_rocket_motor", [["1", "left"]]],
  ["hybrid_rocket_motor", [["1", "left"]]],
  ["composite_bottle", [["1", "top"]]],
  ["steel_bottle", [["1", "top"]]],
  ["quick_disconnect", INLINE],
  ["vent_stack", [["1", "left"]]],
  [
    "flare_stack",
    [
      ["1", "right"],
      ["2", "right"],
    ],
  ],
  [
    "linear_actuator",
    [
      ["1", "top"],
      ["2", "top"],
      ["3", "top"],
    ],
  ],
  [
    "environmental_chamber",
    [
      ["1", "left"],
      ["2", "right"],
    ],
  ],
  [
    "temperature_bath",
    [
      ["1", "right"],
      ["2", "right"],
    ],
  ],
  [
    "chiller",
    [
      ["1", "right"],
      ["2", "right"],
    ],
  ],
  ["axial_fan", INLINE],
  ["electric_machine", [["1", "top"]]],
  ["dynamometer", [["1", "top"]]],
];

/** FIRES burn while on. */
const FIRES = [
  "thruster",
  "igniter",
  "gas_generator",
  "solid_rocket_motor",
  "hybrid_rocket_motor",
];

/** MACHINES run, as pumps do. */
const MACHINES = [
  "turbopump",
  "axial_fan",
  "electric_machine",
  "dynamometer",
  "chiller",
  "temperature_bath",
  "environmental_chamber",
];

/** REPORTS report a state and take no command. */
const REPORTS = ["quick_disconnect", "flare_stack"];

/** STILL show no state. */
const STILL = ["injector", "composite_bottle", "steel_bottle", "vent_stack"];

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

const switchState = (): schematic.symbol.State => ({
  type: "enumeration",
  key: "active",
  name: "State",
  enumeration: SWITCH_ENUMERATION,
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

const OFF: schematic.symbol.Condition = {
  type: "equals",
  state: "active",
  values: [0],
};
const ON: schematic.symbol.Condition = { type: "equals", state: "active", values: [1] };

describe("Test stands", () => {
  it("should list each part in the test stands group of the symbols toolbar", () => {
    expect([...Stands.GROUP.symbols].sort()).toEqual(HANDLES.map(([n]) => n).sort());
    expect(Object.keys(Stands.BUILTINS).sort()).toEqual(
      [...Stands.GROUP.symbols].sort(),
    );
    expect(
      [...FIRES, ...MACHINES, ...REPORTS, ...STILL, "linear_actuator"].sort(),
    ).toEqual([...Stands.GROUP.symbols].sort());
  });

  it("should move the thruster out of the fittings", () => {
    const fittings = Node.GROUPS.find((g) => g.key === "fittings")?.symbols ?? [];
    expect(fittings).not.toContain("thruster");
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

  describe.each(ON_LINE)("%s", (name) => {
    it("should sit on its pipe as a line part, sized to the pipe", () => {
      const draw = Stands.PARTS[name as keyof typeof Stands.PARTS];
      expect(draw).toBeDefined();
      expect(draw(20).drawing.markup).not.toBe(draw(6).drawing.markup);
      expect(draw(10)).toEqual(specOf(name));
    });

    it("should center its box on its pipe", () => {
      for (const { position } of specOf(name).handles) expect(position.y).toBe(0.5);
    });
  });

  describe.each(HANDLES.map(([n]) => n).filter((n) => !ON_LINE.includes(n)))(
    "%s",
    (name) => {
      it("should keep one size whatever its lines", () => {
        expect(Object.hasOwn(Stands.PARTS, name)).toBe(false);
      });
    },
  );

  describe("thruster", () => {
    const spec = specOf("thruster");

    it("should keep the state and the commands of the old thruster", () => {
      expect(spec.states).toEqual([switchState()]);
      expect(spec.commands).toEqual(commands("Turn off", "Turn on"));
      expect(spec.interactions).toEqual([]);
    });

    it("should center its box on its axis", () => {
      const at = (key: string) => spec.handles.find((h) => h.key === key)?.position;
      expect(at("1")?.y).toBeCloseTo(0.5, 6);
      expect(at("2")?.y).toBeCloseTo(0.5, 6);
      expect(at("3")?.x).toBeCloseTo(at("4")?.x ?? 0, 6);
      expect(at("3")?.y).toBeCloseTo(1 - (at("4")?.y ?? 0), 6);
    });

    it("should keep the box it had before it drew from code", () => {
      const sized = Stands.SIZED.thruster;
      expect(sized.frame).toEqual({
        dimensions: { width: 64.8, height: 33.6 },
        anchor: { x: 0, y: 0.5 },
      });
      expect(sized.draw()).toBe(spec);
    });

    it("should keep its injector port and its axis where a stored thruster had them", () => {
      const placed = Node.Custom.placeInFrame({
        spec,
        frame: Stands.SIZED.thruster.frame,
      });
      if (placed == null)
        throw new Error("expected the thruster to spill over its box");
      const { frame, inset } = placed;
      const width = frame.width - inset.left - inset.right;
      const height = frame.height - inset.top - inset.bottom;
      const at = (key: string): { x: number; y: number } => {
        const handle = spec.handles.find((h) => h.key === key);
        if (handle == null) throw new Error(`expected the handle ${key}`);
        const { x, y } = handle.position;
        return { x: inset.left + x * width, y: inset.top + y * height };
      };
      // The old thruster held its injector port at 3.125% of its width, on its axis.
      expect(Math.abs(at("1").x - 0.03125 * 64.8)).toBeLessThan(1.5);
      expect(at("1").y).toBeCloseTo(16.8, 6);
      expect(at("2").y).toBeCloseTo(16.8, 6);
    });
  });

  describe.each(FIRES)("%s", (name) => {
    const spec = specOf(name);

    it("should turn on and off through the switch enumeration, with no click", () => {
      expect(spec.states).toEqual([switchState()]);
      expect(spec.commands).toEqual(commands("Turn off", "Turn on"));
      expect(spec.interactions).toEqual([]);
    });

    it("should hide its fire while off", () => {
      expect(lookOf(spec, "fire")).toEqual({
        key: "fire",
        part: "fire",
        when: OFF,
        hidden: true,
      });
      expect(spec.parts).toContainEqual({
        key: "fire",
        name: "Fire",
        selectors: [".pluto-stand__fire"],
      });
    });
  });

  describe.each(MACHINES)("%s", (name) => {
    const spec = specOf(name);

    it("should start and stop as a pump does, with a click", () => {
      expect(spec.states).toEqual([
        { ...switchState(), enumeration: PUMP_ENUMERATION },
      ]);
      expect(spec.commands).toEqual(commands("Stop", "Start"));
      expect(spec.interactions).toEqual([
        { type: "next", key: "click", commands: ["deactivate", "activate"] },
      ]);
    });

    it("should light its moving part in the brightest ink while it runs", () => {
      expect(lookOf(spec, "rotor")).toEqual({
        key: "rotor",
        part: "rotor",
        when: ON,
        stroke: {
          type: "color",
          value: { type: "fixed", value: expect.anything() },
        },
      });
    });
  });

  describe.each(["temperature_bath", "environmental_chamber"])("%s", (name) => {
    it("should light its heater while it runs", () => {
      expect(lookOf(specOf(name), "heater")).toMatchObject({
        part: "heater",
        when: ON,
      });
    });
  });

  describe.each(["turbopump", "axial_fan"])("%s", (name) => {
    const spec = specOf(name);

    it("should draw its casing in its state's color, filled while it runs", () => {
      expect(lookOf(spec, "casing")).toEqual({
        key: "casing",
        part: "casing",
        stroke: { type: "entry", state: "active" },
      });
      expect(lookOf(spec, "fill")).toEqual({
        key: "fill",
        part: "fill",
        when: ON,
        fill: { type: "entry", state: "active" },
      });
    });
  });

  describe.each(["turbopump"])("%s", (name) => {
    it("should burn in its turbine while it runs", () => {
      expect(lookOf(specOf(name), "fire")).toMatchObject({ when: OFF, hidden: true });
    });
  });

  describe.each(REPORTS)("%s", (name) => {
    const spec = specOf(name);

    it("should report its state through the switch enumeration", () => {
      expect(spec.states).toEqual([switchState()]);
      expect(spec.commands).toEqual([]);
      expect(spec.interactions).toEqual([]);
    });
  });

  describe("quick_disconnect", () => {
    it("should show its mated halves while on and its demated halves while off", () => {
      const spec = specOf("quick_disconnect");
      expect(lookOf(spec, "mated")).toEqual({
        key: "mated",
        part: "mated",
        when: OFF,
        hidden: true,
      });
      expect(lookOf(spec, "demated")).toEqual({
        key: "demated",
        part: "demated",
        when: ON,
        hidden: true,
      });
    });
  });

  describe("flare_stack", () => {
    it("should show its flame only while lit", () => {
      expect(lookOf(specOf("flare_stack"), "fire")).toMatchObject({
        when: OFF,
        hidden: true,
      });
    });
  });

  describe("linear_actuator", () => {
    const spec = specOf("linear_actuator");

    it("should hold its position in one number state, with no command", () => {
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

    it("should move its rod 9 pixels each way from its middle", () => {
      const look = lookOf(spec, "rod");
      const width = Node.Region.measure(spec.drawing.markup)?.width ?? 0;
      if (look.motion?.type !== "move") throw new Error("expected a move");
      expect(look.motion.state).toBe("value");
      expect(look.motion.from.x * width).toBeCloseTo(-9, 1);
      expect(look.motion.to.x * width).toBeCloseTo(9, 1);
      expect(look.motion.from.y).toBe(0);
      expect(look.motion.to.y).toBe(0);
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

  it("should fill each medium in the node color, and draw its walls in it", () => {
    for (const name of Stands.GROUP.symbols) {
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
});

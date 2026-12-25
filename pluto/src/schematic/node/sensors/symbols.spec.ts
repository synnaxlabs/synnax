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

import { Flow } from "@/schematic/flow";
import { Node } from "@/schematic/node";
import { Sensors } from "@/schematic/node/sensors";
import { expectHandlesInBox, lookOf, specOf } from "@/schematic/testutil";
import { Tube } from "@/schematic/tube";

const SWITCH_ENUMERATION = "d396f0f9-46ba-45a3-b9b5-36fc8b610625";

/** ON_LINE are the sensors that stand on a pipe, and the sides of their handles. */
const ON_LINE: Array<[name: string, sides: Array<[key: string, side: string]>]> = [
  [
    "pressure_transmitter",
    [
      ["1", "left"],
      ["2", "right"],
    ],
  ],
  [
    "temperature_transmitter",
    [
      ["1", "left"],
      ["2", "right"],
    ],
  ],
  [
    "humidity_transmitter",
    [
      ["1", "left"],
      ["2", "right"],
    ],
  ],
  [
    "process_switch",
    [
      ["1", "left"],
      ["2", "right"],
    ],
  ],
  ["level_transmitter", [["1", "bottom"]]],
];

/** BUBBLE_SIDES are the handles of an instrument bubble, on its sides. */
const BUBBLE_SIDES: Array<[key: string, side: string]> = [
  ["1", "bottom"],
  ["2", "top"],
  ["3", "left"],
  ["4", "right"],
];

/** BUBBLES are the instrument bubbles and the tag that a new one holds. */
const BUBBLES: Array<[name: string, tag: string]> = [
  ["instrument_bubble", "PT 101"],
  ["instrument_bubble_panel", "PI 101"],
  ["instrument_bubble_dcs", "PIC 101"],
  ["instrument_bubble_computer", "PY 101"],
  ["instrument_bubble_sis", "PZT 102"],
];

/** FIXED are the other sensors, and the sides of their handles. */
const FIXED: Array<[name: string, sides: Array<[key: string, side: string]>]> = [
  ...BUBBLES.map(([name]): [string, Array<[string, string]>] => [name, BUBBLE_SIDES]),
  [
    "gas_analyzer",
    [
      ["1", "bottom"],
      ["2", "top"],
    ],
  ],
  ["position_switch", [["1", "right"]]],
  ["gas_detector", [["1", "left"]]],
  ["flame_detector", [["1", "left"]]],
  ["load_cell", [["1", "right"]]],
  ["strain_gauge", [["1", "right"]]],
  ["accelerometer", [["1", "right"]]],
  ["displacement_sensor", [["1", "bottom"]]],
  ["speed_sensor", [["1", "top"]]],
  ["torque_sensor", [["1", "top"]]],
  [
    "current_sensor",
    [
      ["1", "left"],
      ["2", "right"],
      ["3", "top"],
    ],
  ],
  [
    "voltage_sensor",
    [
      ["1", "top"],
      ["2", "bottom"],
      ["3", "right"],
    ],
  ],
];

const TRANSMITTER = "differential_pressure_transmitter";
const SENSORS: typeof ON_LINE = [
  ...ON_LINE,
  ...FIXED,
  [
    TRANSMITTER,
    [
      ["1", "left"],
      ["2", "right"],
    ],
  ],
];

const CONTACTS = ["process_switch", "position_switch"];
const READINGS = SENSORS.map(([name]) => name).filter(
  (name) => !CONTACTS.includes(name),
);
/** DISPLAYS are the sensors whose display shows the value they read. */
const DISPLAYS = [
  "pressure_transmitter",
  TRANSMITTER,
  "temperature_transmitter",
  "level_transmitter",
  "humidity_transmitter",
  "gas_analyzer",
  "gas_detector",
];

describe("Sensors", () => {
  it("should list each sensor in the sensors group of the symbols toolbar", () => {
    const names = SENSORS.map(([name]) => name);
    expect(Object.keys(Sensors.BUILTINS).sort()).toEqual([...names].sort());
    const grouped = Node.GROUPS.find((g) => g.key === "sensors")?.symbols ?? [];
    expect(names.filter((name) => !grouped.includes(name))).toEqual([]);
  });

  describe.each(SENSORS)("%s", (name, sides) => {
    it("should keep its handle keys on their sides", () => {
      expect(
        specOf(name).handles.map(({ key, orientation }) => [key, orientation]),
      ).toEqual(sides);
    });

    it("should keep each handle on the edge of its box or inside it", () => {
      expectHandlesInBox(specOf(name));
    });

    it("should take no command and no click", () => {
      const spec = specOf(name);
      expect(spec.commands).toEqual([]);
      expect(spec.interactions).toEqual([]);
    });

    it("should draw in pixels, with strokes that keep their width", () => {
      const spec = specOf(name);
      expect(spec.scale).toBe(1);
      expect(spec.strokeScaled).toBe(false);
    });
  });

  describe.each(ON_LINE)("%s", (name) => {
    it("should stand on its pipe as a line part, sized to the pipe", () => {
      const draw = Sensors.PARTS[name as keyof typeof Sensors.PARTS];
      expect(draw).toBeDefined();
      expect(draw?.(20).drawing.markup).not.toBe(draw?.(6).drawing.markup);
      expect(draw?.(10)).toEqual(specOf(name));
    });

    it("should center its box on the point where its pipe meets it", () => {
      const { handles } = specOf(name);
      const line = handles.filter((h) => h.orientation !== "bottom");
      for (const { position } of line) expect(position.y).toBe(0.5);
    });
  });

  describe.each(FIXED.map(([name]) => name))("%s", (name) => {
    it("should keep one size whatever its lines", () => {
      expect(Object.hasOwn(Sensors.PARTS, name)).toBe(false);
    });
  });

  describe.each(READINGS)("%s", (name) => {
    it("should hold the value it reads in one number state", () => {
      expect(specOf(name).states).toEqual([
        {
          type: "number",
          key: "value",
          name: "Value",
          bounds: { lower: 0, upper: 100 },
        },
      ]);
    });
  });

  describe.each(DISPLAYS)("%s", (name) => {
    it("should fill its display from the left with the value in the node color", () => {
      const spec = specOf(name);
      expect(lookOf(spec, "reading")).toEqual({
        key: "reading",
        part: "reading",
        stroke: { type: "node" },
        motion: { type: "level", state: "value", side: "left" },
      });
      expect(spec.parts).toContainEqual({
        key: "reading",
        name: "Reading",
        selectors: [".pluto-sensor__reading"],
      });
    });
  });

  describe.each(READINGS.filter((name) => !DISPLAYS.includes(name)))("%s", (name) => {
    it("should show no display", () => {
      expect(specOf(name).looks.map((l) => l.key)).not.toContain("reading");
    });
  });

  describe.each(CONTACTS)("%s", (name) => {
    const spec = specOf(name);

    it("should read its contact through the switch enumeration", () => {
      expect(spec.states).toEqual([
        {
          type: "enumeration",
          key: "active",
          name: "State",
          enumeration: SWITCH_ENUMERATION,
          match: { type: "within", bounds: { lower: 0.9, upper: 1.1 } },
          default: 0,
        },
      ]);
    });
  });

  describe("process_switch", () => {
    const spec = specOf("process_switch");

    it("should open its contact while normal and close it when tripped", () => {
      expect(lookOf(spec, "open")).toEqual({
        key: "open",
        part: "open",
        when: { type: "equals", state: "active", values: [1] },
        hidden: true,
      });
      expect(lookOf(spec, "closed")).toEqual({
        key: "closed",
        part: "closed",
        when: { type: "equals", state: "active", values: [0] },
        hidden: true,
      });
    });

    it("should draw its contact in the color of its state", () => {
      expect(lookOf(spec, "contact")).toEqual({
        key: "contact",
        part: "contact",
        stroke: { type: "entry", state: "active" },
      });
    });
  });

  describe("position_switch", () => {
    it("should outline its light in the color of its state, and fill it while made", () => {
      const entry = { type: "entry", state: "active" };
      const { looks } = specOf("position_switch");
      expect(looks.filter((l) => l.part === "light")).toEqual([
        { key: "light-edge", part: "light", stroke: entry },
        {
          key: "light",
          part: "light",
          when: { type: "equals", state: "active", values: [1] },
          fill: entry,
        },
      ]);
    });
  });

  describe("displacement_sensor", () => {
    it("should move its core 4 pixels each way from its middle with the value", () => {
      const spec = specOf("displacement_sensor");
      const look = lookOf(spec, "core");
      const width = Node.Region.measure(spec.drawing.markup)?.width ?? 0;
      expect(look.motion).toMatchObject({ type: "move", state: "value" });
      if (look.motion?.type !== "move") throw new Error("expected a move");
      expect(look.motion.from.x * width).toBeCloseTo(-4, 1);
      expect(look.motion.to.x * width).toBeCloseTo(4, 1);
      expect(look.motion.from.y).toBe(0);
      expect(look.motion.to.y).toBe(0);
    });
  });

  describe(TRANSMITTER, () => {
    const name = TRANSMITTER;

    const taps = (spec: schematic.symbol.Spec): number[][] => {
      const svg = new DOMParser().parseFromString(spec.drawing.markup, "image/svg+xml");
      const path = svg.querySelector(".pluto-sensor__tube")?.getAttribute("d") ?? "";
      return [...path.matchAll(/M(-?[\d.]+) (-?[\d.]+)/g)].map(([, x, y]) => [+x, +y]);
    };

    it.each([0.35, 1, 2])(
      "should fit unequal pipes at minimum and extended spacing at scale %d",
      (scale) => {
        const tubes = new Map([
          ["1", 6],
          ["2", 20],
        ]);
        for (const size of [1, 90]) {
          const config = Node.createConfig({
            variant: "symbol",
            spec: { type: "builtin", name },
            scale,
            mountingHeight: size,
            portSpacing: size,
          });
          const [height, spacing] = Node.dimensionsOf(config, tubes);
          expect(height).toMatchObject({
            key: "mountingHeight",
            multiplier: -1,
            value: Math.max(size, 24),
          });
          expect(spacing).toMatchObject({
            key: "portSpacing",
            multiplier: 2,
            value: Math.max(size, 34),
          });
          expect(height.at.y).toBeCloseTo(54 - 10 / scale - height.value);
          expect(spacing.at.x - height.at.x).toBeCloseTo(spacing.value / 2);
          const spec = Sensors.SIZED[name].draw(tubes, scale, config);
          expect(spec.drawing.markup).not.toMatch(/NaN|Infinity/);
          expect(Node.Region.measure(spec.drawing.markup)?.width).toBeCloseTo(
            spacing.value,
          );
          const [left, right] = taps(spec);
          expect(left[1]).toBeCloseTo(-3 / scale - 3, 1);
          expect(right[1]).toBeCloseTo(-10 / scale - 3, 1);
        }
      },
    );

    it("should draw its impulse tubes in the node color", () => {
      expect(lookOf(specOf(name), "tube")).toEqual({
        key: "tube",
        part: "tube",
        stroke: { type: "node" },
      });
    });

    it.each([0.5, 1, 2])(
      "should fit size 1 tubes to the block at scale %d",
      (scale) => {
        const spec = Sensors.SIZED[name].draw(
          new Map([
            ["1", Tube.SMALL],
            ["2", 20],
          ]),
          scale,
        );
        const svg = new DOMParser().parseFromString(
          spec.drawing.markup,
          "image/svg+xml",
        );
        const wall = svg.querySelector(".pluto-sensor__tube")!;
        // The ground, then the medium, in the one pipe's bore and in both tubes.
        const [bore, medium] = [...svg.querySelectorAll("path")].filter(
          (el) => el !== wall && el.getAttribute("d") === wall.getAttribute("d"),
        );
        const width = Math.min(7 * scale, Tube.SMALL);
        expect(Number(wall.getAttribute("stroke-width"))).toBeCloseTo(width);
        expect(Number(bore.getAttribute("stroke-width"))).toBeCloseTo(width / 2);
        expect(Number(medium.getAttribute("stroke-width"))).toBeCloseTo(width / 2);
        expect(medium.getAttribute("stroke-opacity")).toBe(`${Flow.TINT.rest}`);
      },
    );

    it("should meet both handles at the line even without a pipe", () => {
      const spec = specOf(name);
      const width = Node.Region.measure(spec.drawing.markup)?.width ?? 0;
      expect(taps(spec)).toEqual(
        spec.handles.map(({ position }) => [(position.x - 0.5) * width, 0]),
      );
    });

    it("should route each pipe to its own handle and draw the ends itself", () => {
      const config = Node.createConfig({
        variant: "symbol",
        spec: { type: "builtin", name },
      });
      expect(Node.routingOf(config)).toBe("around");
      expect(Node.takesEnds(config)).toBe(false);
      expect(Node.frameOf(name)?.dimensions).toEqual(
        Node.Region.measure(specOf(name).drawing.markup),
      );
    });

    it.each([0, 1])("should leave the opposite tube alone with pipe %d", (i) => {
      const bare = specOf(name);
      const { draw } = Sensors.SIZED[name];
      const spec = draw(new Map([[bare.handles[i].key, 14]]));
      expect(taps(spec)[i][1]).toBeLessThan(-7);
      expect(taps(spec)[1 - i]).toEqual(taps(bare)[1 - i]);
      expect(spec.handles).toEqual(bare.handles);
    });
  });

  describe("current_sensor", () => {
    it("should draw its wire in the node color", () => {
      expect(lookOf(specOf("current_sensor"), "wire")).toEqual({
        key: "wire",
        part: "wire",
        stroke: { type: "node" },
      });
    });
  });

  describe.each([
    "pressure_transmitter",
    "temperature_transmitter",
    "process_switch",
    "level_transmitter",
  ])("%s", (name) => {
    it("should fill the fitting it stands on in the node color", () => {
      expect(lookOf(specOf(name), "solid")).toEqual({
        key: "solid",
        part: "solid",
        fill: { type: "node" },
      });
    });
  });

  describe.each(BUBBLES)("%s", (name, tag) => {
    it("should hold its tag inside it, from the start", () => {
      expect(Sensors.LABELED_INSIDE.has(name)).toBe(true);
      expect(Node.builtinLabel(name)).toBe(tag);
    });

    it("should center its box on its face, where its tag sits", () => {
      const { handles } = specOf(name);
      const at = (key: string) => handles.find((h) => h.key === key)?.position;
      expect(at("1")).toEqual({ x: 0.5, y: expect.closeTo(1, 1) });
      expect(at("2")?.y).toBeCloseTo(1 - (at("1")?.y ?? 0), 6);
      expect(at("3")?.x).toBeCloseTo(1 - (at("4")?.x ?? 0), 6);
      expect(at("3")?.y).toBe(0.5);
    });
  });

  it("should hold the label of no other sensor inside it", () => {
    expect([...Sensors.LABELED_INSIDE].sort()).toEqual(BUBBLES.map(([n]) => n).sort());
  });

  it("should stroke no whole drawing, so its steel keeps its grays", () => {
    for (const name of Object.keys(Sensors.BUILTINS))
      expect({
        name,
        whole: specOf(name).looks.filter((l) => l.part == null),
      }).toEqual({ name, whole: [] });
  });
});

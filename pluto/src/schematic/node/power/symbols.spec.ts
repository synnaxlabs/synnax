// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import type { location } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Node } from "@/schematic/node";
import { Power } from "@/schematic/node/power";
import {
  equals,
  expectHandlesInBox,
  hiddenWhen,
  lookOf,
  parseDrawing,
  specOf,
} from "@/schematic/testutil";

/** TEST is the battery and test electronics, in the board's order. */
const TEST = [
  "battery",
  "bms",
  "battery_cycler_channel",
  "dc_power_supply",
  "electronic_load",
  "inverter",
  "dc_dc_converter",
  "load_bank",
];
/** SWITCHING is the switching and protection devices, in the board's order, with the
 * drawout breaker after the breaker it is a kind of. */
const SWITCHING = [
  "contactor",
  "circuit_breaker",
  "circuit_breaker_drawout",
  "disconnect_switch",
  "fuse",
];
/** SOURCES is the sources and distribution equipment, in the board's order. */
const SOURCES = [
  "utility_source",
  "transformer",
  "bus",
  "ground",
  "ups",
  "drive",
  "power_meter",
  "insulation_monitor",
];
const NAMES = [...TEST, ...SWITCHING, ...SOURCES];
/** COMMANDED are the switches that take commands and a click, as a valve does. */
const COMMANDED = ["contactor", "circuit_breaker", "circuit_breaker_drawout"];
/** STILL are the equipment that shows no state. */
const STILL = ["utility_source", "transformer", "bus", "ground"];
/** REPORTS read the switch enumeration and take no command. */
const REPORTS = NAMES.filter(
  (n) => n !== "battery" && !COMMANDED.includes(n) && !STILL.includes(n),
);
/** SHAPES is the most shapes that a power device draws. */
const SHAPES = 13;

/** HANDLES are the handles of each device, keyed, with the side each leaves from: the
 * ends of its conductors, where its wires meet it. */
const HANDLES: Record<string, Array<[string, location.Outer]>> = {
  battery: [
    ["1", "right"],
    ["2", "left"],
    ["3", "right"],
  ],
  battery_cycler_channel: [
    ["1", "left"],
    ["2", "right"],
    ["3", "right"],
  ],
  electronic_load: [["1", "left"]],
  load_bank: [["1", "left"]],
  contactor: [
    ["1", "left"],
    ["2", "right"],
    ["3", "top"],
  ],
  utility_source: [["1", "bottom"]],
  bus: [
    ["1", "top"],
    ["2", "bottom"],
    ["3", "bottom"],
    ["4", "bottom"],
    ["5", "bottom"],
  ],
  ground: [["1", "top"]],
  insulation_monitor: [
    ["1", "top"],
    ["2", "bottom"],
  ],
};

const handlesOf = (name: string): Array<[string, location.Outer]> =>
  HANDLES[name] ?? [
    ["1", "left"],
    ["2", "right"],
  ];

/** handleAt returns where the handle with the key sits in the drawing, in its units. */
const handleAt = (
  spec: schematic.symbol.Spec,
  key: string,
): { x: number; y: number } => {
  const [, , w, h] = (parseDrawing(spec).documentElement.getAttribute("viewBox") ?? "")
    .split(" ")
    .map(Number);
  const handle = spec.handles.find((hd) => hd.key === key);
  if (handle == null) throw new Error(`expected a handle keyed ${key}`);
  return { x: handle.position.x * w, y: handle.position.y * h };
};

describe("Power", () => {
  it("should list each device in its group, in the order of the board", () => {
    expect(Node.GROUPS.find((g) => g.key === "power")?.symbols ?? []).toEqual([
      ...NAMES,
      "electric_machine",
    ]);
    expect(Object.keys(Power.DEFINITIONS)).toEqual(NAMES);
  });

  it("should put the group after the control hardware", () => {
    const order = Node.GROUPS.map((g) => g.key);
    expect(order.indexOf("power")).toBe(order.indexOf("control") + 1);
  });

  it.each([
    ["battery_cycler_channel", "Battery cycler", "Cycler channel"],
    ["circuit_breaker_drawout", "Drawout breaker", "Circuit breaker"],
    ["utility_source", "Utility source", "Utility"],
    ["ups", "UPS", "UPS"],
  ] as const)("should name %s", (key, name, label) => {
    expect(Node.builtinName(key)).toBe(name);
    expect(Node.builtinLabel(key)).toBe(label);
  });

  describe.each(NAMES)("%s", (name) => {
    const spec = specOf(name);

    it("should draw in pixels, with strokes that keep their width", () => {
      expect(spec.scale).toBe(1);
      expect(spec.strokeScaled).toBe(false);
    });

    it("should put each handle where its wires end", () => {
      expect(spec.handles.map((h) => [h.key, h.orientation])).toEqual(handlesOf(name));
      expectHandlesInBox(spec);
    });

    it(`should draw in at most ${SHAPES} shapes, with no mask or clip path`, () => {
      const svg = parseDrawing(spec);
      expect(
        svg.querySelectorAll("path, circle, ellipse, rect, line, polygon, text").length,
      ).toBeLessThanOrEqual(SHAPES);
      expect(svg.querySelectorAll("mask, clipPath, [mask], [clip-path]")).toHaveLength(
        0,
      );
    });

    it("should keep every part still but a battery's charge", () => {
      const moving = spec.looks.filter((l) => l.motion != null).map((l) => l.key);
      expect(moving).toEqual(name === "battery" ? ["charge", "front"] : []);
    });

    it("should set each word's color and type in its own style", () => {
      for (const text of parseDrawing(spec).querySelectorAll("text")) {
        const style = text.getAttribute("style") ?? "";
        expect(style).toMatch(/fill: var\(--pluto-symbol-display\)/);
        expect(style).toMatch(/font-size: [\d.]+px/);
        expect(text.querySelector(":scope > tspan.pluto-power__sign")).not.toBeNull();
      }
    });
  });

  describe.each(REPORTS)("%s", (name) => {
    it("should report the switch enumeration, with no command or click", () => {
      const spec = specOf(name);
      expect(spec.states).toEqual([Node.Custom.createFamilyState("contact")]);
      expect(spec.commands).toEqual([]);
      expect(spec.interactions).toEqual([]);
    });
  });

  describe.each(COMMANDED)("%s", (name) => {
    const spec = specOf(name);

    it("should take Turn off and Turn on, and a click, as a valve does", () => {
      expect(spec.states).toEqual([Node.Custom.createFamilyState("switch")]);
      expect(spec.commands.map((c) => [c.key, c.name])).toEqual([
        ["deactivate", "Turn off"],
        ["activate", "Turn on"],
      ]);
      expect(spec.interactions).toEqual([
        { type: "next", key: "click", commands: ["deactivate", "activate"] },
      ]);
    });
  });

  describe.each(STILL)("%s", (name) => {
    it("should show no state and take no command", () => {
      const spec = specOf(name);
      expect(spec.states).toEqual([]);
      expect(spec.commands).toEqual([]);
      expect(spec.interactions).toEqual([]);
    });
  });

  it.each([...COMMANDED, "disconnect_switch"])(
    "should close %s while on and open it while off",
    (name) => {
      const spec = specOf(name);
      expect(hiddenWhen(spec, "on")).toEqual([equals("active", 0)]);
      expect(hiddenWhen(spec, "off")).toEqual([equals("active", 1)]);
      expect(spec.parts.map((p) => p.name)).toEqual(
        expect.arrayContaining(["Closed", "Open"]),
      );
    },
  );

  it("should draw the ground's earth bars in gray l9, not the node's color", () => {
    const spec = specOf("ground");
    expect(spec.looks).toEqual([]);
    expect(spec.drawing.markup).toContain('stroke="var(--pluto-gray-l9)"');
  });

  it("should part the element of a fuse while it is on, which is while blown", () => {
    const spec = specOf("fuse");
    expect(hiddenWhen(spec, "on")).toEqual([equals("active", 0)]);
    expect(hiddenWhen(spec, "off")).toEqual([equals("active", 1)]);
    expect(spec.parts.map((p) => p.name)).toEqual(
      expect.arrayContaining(["Blown", "Intact"]),
    );
  });

  const ENTRY = { type: "entry", state: "active" };

  it.each([...COMMANDED, ...REPORTS.filter((n) => !["ups", "fuse"].includes(n))])(
    "should draw the marks of %s in the color of its state, on or off",
    (name) => {
      const marks = specOf(name).looks.filter(
        (l) => l.part === "mark" || l.part === "sign",
      );
      expect(marks.length).toBeGreaterThan(0);
      for (const mark of marks) {
        expect(mark.when).toBeUndefined();
        expect(mark.stroke ?? mark.fill).toEqual(ENTRY);
      }
    },
  );

  it.each([...COMMANDED, "disconnect_switch"])(
    "should draw only the qualifier of %s in the color of its state",
    (name) => {
      const marks = parseDrawing(specOf(name)).querySelectorAll(".pluto-power__mark");
      expect(marks).toHaveLength(1);
    },
  );

  it.each([...COMMANDED, ...REPORTS.filter((n) => n !== "fuse")])(
    "should tint the window of %s in the color of its state only while it is on",
    (name) => {
      expect(lookOf(specOf(name), "glow")).toEqual({
        key: "glow",
        part: "glow",
        when: equals("active", 1),
        fill: ENTRY,
      });
    },
  );

  it.each(["electronic_load", "load_bank"])(
    "should light the fan of %s in the brightest ink while on",
    (name) => {
      const look = lookOf(specOf(name), "fan");
      expect(look.when).toEqual(equals("active", 1));
      expect(look.stroke).toMatchObject({ type: "color" });
    },
  );

  describe("battery", () => {
    const spec = specOf("battery");
    const VALUE = [
      { type: "number", key: "value", name: "Value", bounds: { lower: 0, upper: 100 } },
    ];

    it("should hold its state of charge in a number state, with no command", () => {
      expect(spec.states).toEqual(VALUE);
      expect(spec.commands).toEqual([]);
      expect(spec.interactions).toEqual([]);
    });

    it("should fill its charge from the left to its value", () => {
      expect(lookOf(spec, "charge").motion).toEqual({
        type: "level",
        state: "value",
        side: "left",
      });
    });

    it("should move the front of its charge across its body with the value", () => {
      const { motion } = lookOf(spec, "front");
      if (motion?.type !== "move") throw new Error("expected a move");
      const width = Number(
        (parseDrawing(spec).documentElement.getAttribute("viewBox") ?? "").split(
          " ",
        )[2],
      );
      expect(motion.from).toEqual({ x: 0, y: 0 });
      expect(motion.to.x * width).toBeCloseTo(46, 1);
      expect(motion.to.y).toBe(0);
    });

    it("should put its negative and positive ends on one axis", () => {
      const [plus, minus] = [handleAt(spec, "1"), handleAt(spec, "2")];
      expect(plus.y).toBeCloseTo(minus.y, 6);
      expect(handleAt(spec, "3").y).toBeGreaterThan(plus.y);
    });
  });

  it("should give the cycler a positive above its axis and a negative below", () => {
    const spec = specOf("battery_cycler_channel");
    const [ac, plus, minus] = ["1", "2", "3"].map((k) => handleAt(spec, k));
    expect(plus.y - ac.y).toBeCloseTo(-6, 1);
    expect(minus.y - ac.y).toBeCloseTo(6, 1);
  });

  it("should reach the drawout breaker's plug-in contacts past its case", () => {
    const [fixed, drawout] = ["circuit_breaker", "circuit_breaker_drawout"].map(
      (name) => {
        const spec = specOf(name);
        return handleAt(spec, "2").x - handleAt(spec, "1").x;
      },
    );
    expect(drawout - fixed).toBeCloseTo(22, 1);
  });

  it("should feed the bus from above at one point and leave it below at four", () => {
    const spec = specOf("bus");
    const xs = ["2", "3", "4", "5"].map((k) => handleAt(spec, k).x);
    for (let i = 1; i < xs.length; i++) expect(xs[i] - xs[i - 1]).toBeCloseTo(70, 3);
    expect(handleAt(spec, "1").x).toBeCloseTo(xs[1] - 35, 1);
  });
});

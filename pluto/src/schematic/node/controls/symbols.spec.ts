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
import { Controls } from "@/schematic/node/controls";

/** HARDWARE is the control and DAQ hardware, in the board's order. */
const HARDWARE = [
  "daq_chassis",
  "daq_module",
  "plc",
  "remote_io",
  "network_switch",
  "computer",
];
/** SAFETY is the safety devices, in the board's order, with the light after the stack
 * light it is one tier of. */
const SAFETY = [
  "emergency_stop",
  "interlock",
  "stack_light",
  "light",
  "beacon",
  "horn",
  "arm_switch",
  "safety_controller",
  "guard_switch",
];
const NAMES = [...HARDWARE, ...SAFETY];
/** REPORTS read the switch enumeration and take no command. */
const REPORTS = NAMES.filter((n) => !["stack_light", "light", "beacon"].includes(n));
/** SHAPES is the most shapes that a control device draws. */
const SHAPES = 15;

/** HANDLES are the handles of each device, keyed, with the side each leaves from: the
 * jacks, terminals, and ports where its wires end. */
const HANDLES: Record<string, Array<[string, location.Outer]>> = {
  daq_chassis: [
    ["1", "left"],
    ["2", "bottom"],
  ],
  daq_module: ["1", "2", "3", "4", "5", "6", "7", "8"].map((k) => [k, "left"]),
  plc: ["1", "2", "3", "4", "5"].map((k) => [k, "bottom"]),
  remote_io: [
    ["1", "left"],
    ["2", "left"],
  ],
  network_switch: ["1", "2", "3", "4", "5", "6", "7", "8"].map((k) => [k, "bottom"]),
  computer: [["1", "right"]],
  emergency_stop: [
    ["1", "left"],
    ["2", "right"],
  ],
  interlock: [
    ["1", "left"],
    ["2", "top"],
    ["3", "right"],
  ],
  stack_light: [["1", "bottom"]],
  light: [
    ["1", "left"],
    ["2", "right"],
    ["3", "top"],
    ["4", "bottom"],
  ],
  beacon: [["1", "bottom"]],
  horn: [["1", "left"]],
  arm_switch: [
    ["1", "left"],
    ["2", "right"],
  ],
  safety_controller: [
    ["1", "top"],
    ["2", "top"],
    ["3", "bottom"],
    ["4", "bottom"],
  ],
  guard_switch: [
    ["1", "left"],
    ["2", "left"],
  ],
};

const specOf = (name: string): schematic.symbol.Spec => {
  const spec = Node.BUILTINS.get(name);
  if (spec == null) throw new Error(`expected a spec for ${name}`);
  return spec;
};

const parse = (spec: schematic.symbol.Spec): Document =>
  new DOMParser().parseFromString(spec.drawing.markup, "image/svg+xml");

const at = (state: string, value: number): schematic.symbol.Condition => ({
  type: "equals",
  state,
  values: [value],
});

/** hidden returns when each look hides the part with the key. */
const hidden = (spec: schematic.symbol.Spec, part: string) =>
  spec.looks.filter((l) => l.part === part && l.hidden === true).map((l) => l.when);

describe("Controls", () => {
  it("should list each device in its group, hardware first, then safety", () => {
    expect(Controls.GROUP.symbols).toEqual(NAMES);
    expect(Object.keys(Controls.NAMES)).toEqual(NAMES);
  });

  it("should move the light out of the general group into this one", () => {
    const general = Node.GROUPS.find((g) => g.key === "general");
    expect(general?.symbols).not.toContain("light");
    const order = Node.GROUPS.map((g) => g.key);
    expect(order.indexOf("control")).toBe(order.indexOf("sensors") + 1);
  });

  it.each([
    ["remote_io", "Remote I/O", "Remote I/O node"],
    ["plc", "PLC", "PLC"],
    ["light", "Light", "Light"],
  ] as const)("should name %s", (key, name, label) => {
    expect(Controls.NAMES[key]).toEqual({ name, label });
  });

  describe.each(NAMES)("%s", (name) => {
    const spec = specOf(name);

    it("should draw in pixels, with strokes that keep their width", () => {
      expect(spec.scale).toBe(1);
      expect(spec.strokeScaled).toBe(false);
    });

    it("should put each handle where its wires end", () => {
      expect(spec.handles.map((h) => [h.key, h.orientation])).toEqual(HANDLES[name]);
      for (const { position } of spec.handles) {
        expect(position.x).toBeGreaterThanOrEqual(0);
        expect(position.x).toBeLessThanOrEqual(1);
        expect(position.y).toBeGreaterThanOrEqual(0);
        expect(position.y).toBeLessThanOrEqual(1);
      }
    });

    it("should take no command or click, and keep every part still", () => {
      expect(spec.commands).toEqual([]);
      expect(spec.interactions).toEqual([]);
      expect(spec.looks.filter((l) => l.motion != null)).toEqual([]);
    });

    it(`should draw in at most ${SHAPES} shapes, with no mask or clip path`, () => {
      const svg = parse(spec);
      expect(
        svg.querySelectorAll("path, circle, ellipse, rect, line, polygon, text").length,
      ).toBeLessThanOrEqual(SHAPES);
      expect(svg.querySelectorAll("mask, clipPath, [mask], [clip-path]")).toHaveLength(
        0,
      );
    });

    it("should set each word's color and type in its own style", () => {
      for (const text of parse(spec).querySelectorAll("text")) {
        const style = text.getAttribute("style") ?? "";
        expect(style).toMatch(/fill: var\(--pluto-gray-l\d+\)/);
        expect(style).toMatch(/font-size: [\d.]+px/);
        expect(text.hasAttribute("fill")).toBe(false);
      }
    });
  });

  describe.each(REPORTS)("%s", (name) => {
    it("should report the switch enumeration, with no command", () => {
      expect(specOf(name).states).toEqual([Node.Custom.createFamilyState("contact")]);
    });
  });

  it.each(HARDWARE)("should light the lamps of %s only while it runs", (name) => {
    const spec = specOf(name);
    expect(hidden(spec, "on")).toEqual([at("active", 0)]);
    expect(spec.parts).toContainEqual({
      key: "on",
      name: "Lamps",
      selectors: [".pluto-control__on"],
    });
  });

  it.each([
    ["emergency_stop", "Pressed", "Released"],
    ["guard_switch", "Open", "Closed"],
    ["arm_switch", "Armed", "Safe"],
  ])(
    "should draw %s in its on position while on, and its other while off",
    (name, on, off) => {
      const spec = specOf(name);
      expect(hidden(spec, "on")).toEqual([at("active", 0)]);
      expect(hidden(spec, "off")).toEqual([at("active", 1)]);
      expect(spec.parts.map((p) => p.name)).toEqual(expect.arrayContaining([on, off]));
    },
  );

  it.each(["interlock", "safety_controller"])(
    "should light %s while it permits, and dim it while it trips",
    (name) => {
      const spec = specOf(name);
      expect(hidden(spec, "off")).toEqual([at("active", 1)]);
      expect(hidden(spec, "on")).toEqual([]);
    },
  );

  describe("stack_light", () => {
    const spec = specOf("stack_light");

    it("should bind each tier, from the top down, to a light state of its own", () => {
      expect(spec.states).toEqual(
        [
          ["red", "Red"],
          ["amber", "Amber"],
          ["green", "Green"],
        ].map(([key, name]) => Node.Custom.createFamilyState("light", key, name)),
      );
    });

    it.each(["red", "amber", "green"])(
      "should light the %s tier by its state",
      (key) => {
        expect(hidden(spec, key)).toEqual([at(key, 0)]);
      },
    );
  });

  describe("light", () => {
    const spec = specOf("light");
    const sized = Controls.SIZED.light;

    it("should keep its state, with no command", () => {
      expect(spec.states).toEqual([Node.Custom.createFamilyState("light")]);
    });

    it("should tint its glass and glow in the color of its state", () => {
      const entry = { type: "entry", state: "active" };
      expect(spec.looks).toEqual(
        expect.arrayContaining([
          { key: "glass", part: "glass", fill: entry },
          { key: "glow", part: "glow", fill: entry },
          { key: "on", part: "on", when: at("active", 0), hidden: true },
        ]),
      );
    });

    it("should keep the box it had, 64 units square", () => {
      expect(sized.frame).toEqual({ dimensions: { width: 51.2, height: 51.2 } });
      expect(sized.draw()).toBe(spec);
      expect(sized.draw(new Map([["1", 20]]), 2)).toBe(spec);
    });

    it("should center its drawing on its old box", () => {
      const placed = Node.Custom.placeInFrame({ spec, frame: sized.frame });
      if (placed == null) throw new Error("expected the light to draw in its frame");
      const { frame, inset } = placed;
      expect(inset.left).toBeCloseTo(inset.right, 6);
      expect(inset.top).toBeCloseTo(inset.bottom, 6);
      expect(frame).toEqual({ width: 51.2, height: 51.2 });
    });
  });

  it.each(["beacon", "horn"])("should show what %s does only while on", (name) => {
    expect(hidden(specOf(name), "on")).toEqual([at("active", 0)]);
  });

  it("should read the beacon's state from the light enumeration", () => {
    expect(specOf("beacon").states).toEqual([Node.Custom.createFamilyState("light")]);
  });
});

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { color } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Custom } from "@/schematic/node/common/custom";
import { Pumps } from "@/schematic/node/pumps";

/** on holds one pipe of outer width tube, on the suction handle. */
const on = (tube: number): Custom.Tubes => new Map([["1", tube]]);

const PUMP_ENUMERATION = "21709d6c-c7a8-41ca-89d0-6e946236491e";

/** FRAMES are the pumps and the square box each had before it drew from code. */
const FRAMES: Array<[name: string, frame: number]> = [
  ["cavity_pump", 64],
  ["centrifugal_compressor", 66],
  ["compressor", 66],
  ["diaphragm_pump", 64],
  ["ejection_pump", 64],
  ["ejector_compressor", 66],
  ["liquid_ring_compressor", 66],
  ["piston_pump", 64],
  ["pump", 64],
  ["roller_vane_compressor", 66],
  ["screw_pump", 64],
  ["turbo_compressor", 66],
  ["vacuum_pump", 64],
];
const NAMES = FRAMES.map(([name]) => name);
/** VOLUTES are the pumps that draw a volute, whose discharge leaves above suction. */
const VOLUTES = ["pump", "centrifugal_compressor"];
/** TURNING are the pumps whose rotor turns about a center. */
const TURNING = [
  ...VOLUTES,
  "turbo_compressor",
  "vacuum_pump",
  "liquid_ring_compressor",
];
/** JETS are the pumps whose moving part is a jet. */
const JETS = ["ejection_pump", "ejector_compressor"];

const specOf = (name: string): schematic.symbol.Spec => {
  const spec = Pumps.BUILTINS[name];
  if (spec == null) throw new Error(`expected a spec for ${name}`);
  return spec;
};

const handle = (spec: schematic.symbol.Spec, key: string): schematic.symbol.Handle => {
  const found = spec.handles.find((h) => h.key === key);
  if (found == null) throw new Error(`expected handle ${key}`);
  return found;
};

const running = (spec: schematic.symbol.Spec): schematic.symbol.Look => {
  const look = spec.looks.find((l) => l.key === "running");
  if (look == null) throw new Error("expected a look while running");
  return look;
};

describe("Pumps", () => {
  describe.each(NAMES)("%s", (name) => {
    const spec = specOf(name);

    it("should keep handles 1 to 4 on its left, right, top, and bottom", () => {
      expect(spec.handles.map(({ key, orientation }) => [key, orientation])).toEqual([
        ["1", "left"],
        ["2", "right"],
        ["3", "top"],
        ["4", "bottom"],
      ]);
      expect(handle(spec, "1").position.x).toBeLessThan(0.5);
      expect(handle(spec, "2").position.x).toBeGreaterThan(0.5);
      expect(handle(spec, "3").position.y).toBeLessThan(0.5);
      expect(handle(spec, "4").position.y).toBeGreaterThan(0.5);
    });

    it("should take suction on the line through the center of its box", () => {
      expect(handle(spec, "1").position.y).toBe(0.5);
    });

    it("should keep its active state and accept a measured rate", () => {
      expect(spec.states).toEqual([
        {
          type: "enumeration",
          key: "active",
          name: "State",
          enumeration: PUMP_ENUMERATION,
          match: { type: "within", bounds: { lower: 0.9, upper: 1.1 } },
          default: 0,
        },
        { type: "number", key: "rate", name: "Rate", bounds: { lower: 0, upper: 100 } },
      ]);
    });

    it("should keep its stop and start commands and its click", () => {
      expect(spec.commands.map((c) => [c.key, c.name])).toEqual([
        ["deactivate", "Stop"],
        ["activate", "Start"],
      ]);
      expect(spec.interactions).toEqual([
        { type: "next", key: "click", commands: ["deactivate", "activate"] },
      ]);
    });

    it("should stroke in the color of its state, muted while stopped", () => {
      expect(spec.looks[0]).toEqual(Custom.STROKE_LOOK);
      expect(Custom.MUTED.get(PUMP_ENUMERATION)).toBe(0);
    });

    it("should fill its casing only while it runs", () => {
      expect(spec.looks).toContainEqual(Custom.createFillLook(1, "casing"));
      expect(spec.parts).toContainEqual({
        key: "casing",
        name: "Casing",
        selectors: [".pluto-pump__casing"],
      });
    });

    it("should draw its moving part white while it runs", () => {
      expect(running(spec)).toMatchObject({
        part: "rotor",
        when: { type: "equals", state: "active", values: [1] },
        stroke: {
          type: "color",
          value: { type: "fixed", value: color.construct("#fff") },
        },
      });
      expect(spec.parts.find((p) => p.key === "rotor")?.selectors).toEqual([
        ".pluto-pump__rotor",
      ]);
      expect(Custom.cycleOf(spec)).toBeDefined();
    });
  });

  describe.each(NAMES)("%s cycle", (name) => {
    const spec = specOf(name);
    const cycle = Custom.cycleOf(spec)!;

    it("should move only the rotor and restore its exact resting position", () => {
      const doc = new DOMParser().parseFromString(spec.drawing.markup, "image/svg+xml");
      const drawing = doc.querySelector("g")!;
      const atRest = drawing.innerHTML;
      const casing = drawing.querySelector(".pluto-pump__casing")!.outerHTML;
      const part = cycle.mount(drawing);
      for (const t of [0.031, 0.174, 0.412, 0.951]) {
        part.draw(t);
        expect(drawing.innerHTML).not.toBe(atRest);
        expect(drawing.innerHTML).not.toMatch(/NaN|Infinity/);
        expect(drawing.querySelector(".pluto-pump__casing")!.outerHTML).toBe(casing);
      }
      part.restore();
      expect(drawing.innerHTML).toBe(atRest);
    });
  });

  describe("pump speed", () => {
    const spec = specOf("pump");
    const cycle = Custom.cycleOf(spec)!;
    it("should turn a quarter turn per second on state alone", () => {
      expect(cycle.speed(spec, {})).toBe(0);
      expect(cycle.speed(spec, { active: { value: 1 } })).toBe(0.25);
      expect(cycle.speed(spec, { active: { value: 0 }, rate: { value: 100 } })).toBe(0);
    });
    it("should hold an active pump still at zero nominal with or without a rate", () => {
      const states = spec.states.map((s) =>
        s.type === "number" ? { ...s, bounds: { lower: -1, upper: 0 } } : s,
      );
      const stopped = { ...spec, states };
      const active = { value: 1 };
      expect(cycle.speed(stopped, { active })).toBe(0);
      expect(cycle.speed(stopped, { active, rate: { value: 100 } })).toBe(0);
    });
    it("should use a signed fraction of nominal speed with a low cut", () => {
      const states = spec.states.map((s) =>
        s.type === "number" ? { ...s, bounds: { lower: -50, upper: 200 } } : s,
      );
      const speed = (value: number) =>
        cycle.speed({ ...spec, states }, { active: { value: 1 }, rate: { value } });
      expect(speed(50)).toBe(0.125);
      expect(speed(-50)).toBe(-0.125);
      expect(speed(9)).toBe(0);
      expect(speed(10)).toBeGreaterThan(0);
      expect(speed(1000)).toBeCloseTo(0.25 * Math.sqrt(1.5));
    });
    it("should require a State source even with a rate or an active default", () => {
      const states = spec.states.map((s) =>
        s.type === "enumeration" ? { ...s, default: 1 } : s,
      );
      expect(cycle.speed(spec, { rate: { value: -50 } })).toBe(0);
      expect(cycle.speed({ ...spec, states }, {})).toBe(0);
      expect(cycle.speed({ ...spec, states }, { rate: { value: 100 } })).toBe(0);
    });
    it("should respect a custom State match with and without a rate", () => {
      const states = spec.states.map((s) =>
        s.type === "enumeration"
          ? {
              ...s,
              match: { type: "within" as const, bounds: { lower: -2, upper: 0 } },
            }
          : s,
      );
      const active = { value: -1 };
      expect(cycle.speed({ ...spec, states }, { active })).toBe(0.25);
      expect(cycle.speed({ ...spec, states }, { active, rate: { value: -100 } })).toBe(
        -0.25,
      );
      expect(cycle.speed({ ...spec, states }, { active, rate: { value: 0 } })).toBe(0);
    });
    it("should hold the rotor when either source is stale or unknown", () => {
      for (const key of ["active", "rate"])
        for (const bad of [{ value: NaN }, { value: 1, stale: true }])
          expect(
            cycle.speed(spec, {
              active: { value: 1 },
              rate: { value: 100 },
              [key]: bad,
            }),
          ).toBeUndefined();
    });
  });

  describe.each(VOLUTES)("%s", (name) => {
    it("should discharge above the line of its suction, out of its volute", () => {
      const spec = specOf(name);
      expect(handle(spec, "2").position.y).toBeLessThan(0.5);
    });
  });

  describe.each(NAMES.filter((name) => !VOLUTES.includes(name)))("%s", (name) => {
    it("should discharge on the line of its suction", () => {
      expect(handle(specOf(name), "2").position.y).toBe(0.5);
    });
  });

  describe.each(TURNING)("%s", (name) => {
    it("should give its rotor the center that it turns about", () => {
      const spec = specOf(name);
      const pivot = spec.parts.find((p) => p.key === "rotor")?.pivot;
      expect(pivot?.x).toBeGreaterThan(0);
      expect(pivot?.x).toBeLessThan(1);
      expect(pivot?.y).toBeGreaterThan(0);
      expect(pivot?.y).toBeLessThan(1);
    });
  });

  describe.each(JETS)("%s", (name) => {
    const spec = specOf(name);

    it("should show its jet only while it runs", () => {
      expect(spec.looks).toContainEqual({ key: "still", part: "rotor", hidden: true });
      expect(running(spec)).toMatchObject({ hidden: false });
    });

    it("should draw its suction stub from below", () => {
      const { x, y } = handle(spec, "4").position;
      expect(x).toBeLessThan(0.5);
      expect(y).toBeGreaterThan(0.5);
    });
  });

  describe.each(FRAMES)("%s", (name, frame) => {
    const sized = Pumps.SIZED[name];

    it("should keep the box it had before it drew from code", () => {
      expect(sized.frame).toEqual({ dimensions: { width: frame, height: frame } });
    });

    it("should draw for a pipe of the default width", () => {
      expect(sized.draw()).toBe(specOf(name));
    });

    it("should draw its pipe walls for the width of its pipe", () => {
      expect(sized.draw(on(20)).drawing.markup).not.toBe(
        sized.draw(on(6)).drawing.markup,
      );
    });

    it("should open each port to the pipe on its handle", () => {
      const pipes = new Map([
        ["1", 12],
        ["2", 8],
      ]);
      expect(sized.draw(pipes).drawing.markup).not.toBe(
        sized.draw(on(12)).drawing.markup,
      );
    });

    it("should open a port that no pipe holds to the widest pipe", () => {
      const both = new Map([
        ["1", 12],
        ["2", 12],
      ]);
      expect(sized.draw(on(12))).toBe(sized.draw(both));
    });

    it("should draw its pipe walls for the scale of its node", () => {
      expect(sized.draw(on(10), 2).drawing.markup).not.toBe(
        sized.draw(on(10)).drawing.markup,
      );
    });

    it.each([0, -2, NaN, Infinity])(
      "should draw at scale 1 for a stored scale of %d",
      (scale) => {
        expect(sized.draw(on(10), scale).drawing.markup).toBe(
          sized.draw(on(10), 1).drawing.markup,
        );
      },
    );

    it("should keep every shape of its moving part stroked, so it runs as drawn", () => {
      // The running look strokes each shape of the rotor, so a shape with no stroke
      // there would draw one.
      const markup = sized.draw().drawing.markup;
      const doc = new DOMParser().parseFromString(markup, "image/svg+xml");
      const rotor = [...doc.querySelectorAll(".pluto-pump__rotor")].flatMap((g) => [
        g,
        ...g.querySelectorAll("*"),
      ]);
      expect(rotor.length).toBeGreaterThan(0);
      expect(rotor.filter((el) => el.getAttribute("stroke") === "none")).toEqual([]);
    });
  });

  it("should draw a pump as before after a resize passes many scales", () => {
    const sized = Pumps.SIZED.pump;
    for (let k = 0; k < 100; k++) sized.draw(on(10), 1 + k / 50);
    expect(sized.draw()).toEqual(specOf("pump"));
  });
});

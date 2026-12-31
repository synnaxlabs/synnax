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

import type { Custom } from "@/schematic/node/common/custom";
import { Pumps } from "@/schematic/node/pumps";
import { sizedOf, specOf } from "@/schematic/testutil";

/** on holds one pipe of outer width tube, on the suction handle. */
const on = (tube: number): Custom.Tubes => new Map([["1", tube]]);

const NAMES = Object.keys(Pumps.DEFINITIONS);
/** TURNING are the pumps whose rotor turns about a center. */
const TURNING = [
  "pump",
  "centrifugal_compressor",
  "turbo_compressor",
  "vacuum_pump",
  "liquid_ring_compressor",
];

describe("Pumps", () => {
  describe.each(NAMES)("%s cycle", (name) => {
    const { spec, cycle } = sizedOf(name) as Required<Custom.Sized>;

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
    const { spec, cycle } = sizedOf("pump") as Required<Custom.Sized>;
    const speedOf = (
      s: schematic.symbol.Spec,
      readings: Record<string, Custom.Reading>,
    ) => cycle.speed(s, new Map(Object.entries(readings)));
    it("should turn a quarter turn per second on state alone", () => {
      expect(speedOf(spec, {})).toBe(0);
      expect(speedOf(spec, { active: { value: 1 } })).toBe(0.25);
      expect(speedOf(spec, { active: { value: 0 }, rate: { value: 100 } })).toBe(0);
    });
    it("should hold an active pump still at zero nominal with or without a rate", () => {
      const states = spec.states.map((s) =>
        s.type === "number" ? { ...s, bounds: { lower: -1, upper: 0 } } : s,
      );
      const stopped = { ...spec, states };
      const active = { value: 1 };
      expect(speedOf(stopped, { active })).toBe(0);
      expect(speedOf(stopped, { active, rate: { value: 100 } })).toBe(0);
    });
    it("should use a signed fraction of nominal speed with a low cut", () => {
      const states = spec.states.map((s) =>
        s.type === "number" ? { ...s, bounds: { lower: -50, upper: 200 } } : s,
      );
      const speed = (value: number) =>
        speedOf({ ...spec, states }, { active: { value: 1 }, rate: { value } });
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
      expect(speedOf(spec, { rate: { value: -50 } })).toBe(0);
      expect(speedOf({ ...spec, states }, {})).toBe(0);
      expect(speedOf({ ...spec, states }, { rate: { value: 100 } })).toBe(0);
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
      expect(speedOf({ ...spec, states }, { active })).toBe(0.25);
      expect(speedOf({ ...spec, states }, { active, rate: { value: -100 } })).toBe(
        -0.25,
      );
      expect(speedOf({ ...spec, states }, { active, rate: { value: 0 } })).toBe(0);
    });
    it("should hold the rotor when either source is stale or unknown", () => {
      for (const key of ["active", "rate"])
        for (const bad of [{ value: NaN }, { value: 1, stale: true }])
          expect(
            speedOf(spec, {
              active: { value: 1 },
              rate: { value: 100 },
              [key]: bad,
            }),
          ).toBeUndefined();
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

  describe.each(NAMES)("%s on a pipe", (name) => {
    const sized = sizedOf(name);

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
    const sized = sizedOf("pump");
    for (let k = 0; k < 100; k++) sized.draw(on(10), 1 + k / 50);
    expect(sized.draw()).toEqual(specOf("pump"));
  });
});

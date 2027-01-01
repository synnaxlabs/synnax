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
import { Flowmeters } from "@/schematic/node/flowmeters";
import { handleOf, sizedOf, specOf } from "@/schematic/testutil";
import { Tube } from "@/schematic/tube";

const NAMES = Object.keys(Flowmeters.DEFINITIONS);
/** UPRIGHT is the rotameter, whose pipe runs in at the bottom and out at the top. */
const UPRIGHT = "flowmeter_float_sensor";
/** SHARED are the meters that share the general meter's box and ports. */
const SHARED = [
  "flowmeter_electromagnetic",
  "flowmeter_turbine",
  "flowmeter_pulse",
  "flowmeter_ultrasonic",
  "flowmeter_thermal_mass",
  "flowmeter_variable_area",
  "flowmeter_nozzle",
];

const on = (tube: number): Node.Custom.Tubes => new Map([["1", tube]]);

const pair = (inlet: number, outlet: number, a = "1", b = "2"): Node.Custom.Tubes =>
  new Map([
    [a, inlet],
    [b, outlet],
  ]);

/** portsInBox returns where handles 1 and 2 of a meter sit, in pixels from the top left
 * of the box it keeps. */
const portsInBox = (name: string): number[][] => {
  const spec = specOf(name);
  const placed = Node.Custom.placeInFrame({ spec, frame: sizedOf(name).frame });
  if (placed == null) throw new Error(`expected ${name} to draw in its frame`);
  const { frame, inset } = placed;
  const width = frame.width - inset.left - inset.right;
  const height = frame.height - inset.top - inset.bottom;
  return ["1", "2"].map((key) => {
    const { x, y } = handleOf(spec, key).position;
    return [inset.left + x * width, inset.top + y * height];
  });
};

describe("Flowmeters", () => {
  it.each([1, 2])(
    "should open only the near wall of the Venturi at scale %d",
    (scale) => {
      const spec = sizedOf("flowmeter_venturi").draw(on(Tube.SMALL), scale);
      const svg = new DOMParser().parseFromString(spec.drawing.markup, "image/svg+xml");
      const tubes = svg.querySelector(
        `.pluto-meter__wall[stroke-width="${Tube.SMALL}"]`,
      )!;
      const bore = tubes.nextElementSibling!;
      expect(tubes.getAttribute("stroke-linecap")).toBe("butt");
      expect(bore.getAttribute("stroke-linecap")).toBe("butt");
      const ys = [...bore.getAttribute("d")!.matchAll(/M-?[\d.]+ (-?[\d.]+)/g)].map(
        ([, y]) => Number(y) * scale,
      );
      const half = (Tube.SMALL - Tube.WALL) / 2;
      expect(ys[0]).toBeCloseTo(-half + Tube.WALL / 2, 1);
      expect(ys[1]).toBeCloseTo(-half * 0.55 + Tube.WALL / 2, 1);
    },
  );

  it.each(["flowmeter_orifice", "flowmeter_nozzle", "flowmeter_venturi"])(
    "should use size 1 for the impulse tubes on %s",
    (name) => {
      const spec = sizedOf(name).draw(on(20), 1);
      const svg = new DOMParser().parseFromString(spec.drawing.markup, "image/svg+xml");
      const tubes = svg.querySelector(
        `.pluto-meter__wall[stroke-width="${Tube.SMALL}"]`,
      );
      expect(tubes?.getAttribute("d")?.match(/M/g)).toHaveLength(2);
      expect(Number(tubes?.nextElementSibling?.getAttribute("stroke-width"))).toBe(
        Tube.SMALL - 2 * Tube.WALL,
      );
    },
  );

  describe.each(NAMES)("%s", (name) => {
    it("should fit an open port to the other pipe and ignore unrelated handles", () => {
      const sized = sizedOf(name);
      const both = sized.draw(pair(6, 6));
      expect(sized.draw(on(6))).toBe(both);
      expect(sized.draw(new Map([["2", 6]]))).toBe(both);
      if (name === UPRIGHT)
        expect(sized.draw(pair(6, 20, "4", "3"))).toBe(sized.draw(pair(6, 20)));
      else expect(sized.draw(pair(6, 20, "1", "3"))).toBe(both);
    });

    it("should grow with a pipe wider than the default", () => {
      // The span between its ports holds no overrun past them.
      const measure = (spec: schematic.symbol.Spec) => {
        const box = Node.Region.measure(spec.drawing.markup);
        if (box == null) throw new Error("expected a view box");
        const [a, b] = [handleOf(spec, "1").position, handleOf(spec, "2").position];
        const span = Math.hypot((b.x - a.x) * box.width, (b.y - a.y) * box.height);
        return { span, height: box.height };
      };
      const [small, wide] = [specOf(name), sizedOf(name).draw(on(20))].map(measure);
      expect(wide.span / small.span).toBeCloseTo(2, 1);
      expect(wide.height / small.height).toBeCloseTo(2, 1);
    });
  });

  // A custom symbol copied from a meter stores its parts.
  it.each([
    ["flowmeter_general", "reading", "Reading"],
    ["flowmeter_float_sensor", "mover", "Float"],
  ])("should name the part of %s that shows its flow", (name, key, part) => {
    expect(specOf(name).parts).toContainEqual({
      key,
      name: part,
      selectors: [`.pluto-meter__${key}`],
    });
  });

  it.each(SHARED)(
    "should give %s the box and ports of the general meter, so a swap moves no pipe",
    (name) => {
      expect(sizedOf(name).frame).toEqual(sizedOf("flowmeter_general").frame);
      const general = portsInBox("flowmeter_general").flat();
      for (const [i, v] of portsInBox(name).flat().entries())
        expect(v).toBeCloseTo(general[i], 3);
    },
  );

  it("should draw a meter as before after a resize passes many scales", () => {
    const sized = sizedOf("flowmeter_general");
    for (let k = 0; k < 100; k++) sized.draw(on(10), 1 + k / 50);
    expect(sized.draw()).toEqual(specOf("flowmeter_general"));
  });
});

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
import { sizedOf, specOf } from "@/schematic/testutil";
import { Tube } from "@/schematic/tube";

const TRANSMITTER = "differential_pressure_transmitter";

describe("Sensors", () => {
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
          const spec = sizedOf(name).draw(tubes, scale, config);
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

    it.each([0.5, 1, 2])(
      "should fit size 1 tubes to the block at scale %d",
      (scale) => {
        const spec = sizedOf(name).draw(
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
      expect(sizedOf(name).frame.dimensions).toEqual(
        Node.Region.measure(specOf(name).drawing.markup),
      );
    });

    it.each([0, 1])("should leave the opposite tube alone with pipe %d", (i) => {
      const bare = specOf(name);
      const { draw } = sizedOf(name);
      const spec = draw(new Map([[bare.handles[i].key, 14]]));
      expect(taps(spec)[i][1]).toBeLessThan(-7);
      expect(taps(spec)[1 - i]).toEqual(taps(bare)[1 - i]);
      expect(spec.handles).toEqual(bare.handles);
    });
  });

  it.each([
    ["instrument_bubble", "PT 101"],
    ["instrument_bubble_panel", "PI 101"],
    ["instrument_bubble_dcs", "PIC 101"],
    ["instrument_bubble_computer", "PY 101"],
    ["instrument_bubble_sis", "PZT 102"],
  ])("should start %s with a tag for its label", (name, tag) => {
    expect(Node.builtinLabel(name)).toBe(tag);
  });
});

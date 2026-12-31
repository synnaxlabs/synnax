// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/Schematic.css";
import "@xyflow/react/dist/base.css";

import { computed, resolve } from "@synnaxlabs/lyra/styletest";
import { color } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";

import { Flowmeters } from "@/schematic/node/flowmeters";
import { asNode, draw, drawWalls, find, MEDIUM } from "@/schematic/node/symboltest";
import { Tube } from "@/schematic/tube";

/** BEND is the radius of the bends of a Coriolis meter's tube, in units of its
 * drawing. */
const BEND = 6;

/** offsetOf returns how far the motion of a part moves it, in the units of its
 * parent. */
const offsetOf = (el: SVGElement): { x: number; y: number } => {
  const m = (el as SVGGraphicsElement).transform.baseVal.consolidate()?.matrix;
  return { x: m?.e ?? 0, y: m?.f ?? 0 };
};

describe("Flowmeters", () => {
  describe("display", () => {
    it.each([
      ["flowmeter_general", 0, "inset(0px 100% 0px 0px)"],
      ["flowmeter_turbine", 40, "inset(0px 60% 0px 0px)"],
      ["flowmeter_venturi", 100, "inset(0px 0% 0px 0px)"],
    ])(
      "should fill the display of %s from the left to its flow of %d",
      async (name, value, clip) => {
        const container = await draw(name, new Map([["value", value]]));
        const bar = await find(container, ".pluto-meter__reading");
        await vi.waitFor(() => expect(computed(bar, "clip-path")).toBe(clip));
      },
    );

    it("should show only the quiet track while no flow arrives", async () => {
      const bar = await find(
        await draw("flowmeter_coriolis", new Map()),
        ".pluto-meter__reading",
      );
      await vi.waitFor(() =>
        expect(computed(bar, "clip-path")).toBe("inset(0px 100% 0px 0px)"),
      );
    });
  });

  it("should draw its walls and its medium in the node color", async () => {
    const container = await draw("flowmeter_electromagnetic", new Map());
    const wall = await find(container, ".pluto-meter__wall");
    const medium = await find(container, ".pluto--solid");
    await vi.waitFor(() =>
      expect(computed(wall, "stroke")).toBe(resolve(color.hex(MEDIUM), "stroke")),
    );
    expect(computed(medium, "fill")).toBe(resolve(color.hex(MEDIUM), "fill"));
    expect(computed(medium, "fill-opacity")).toBe("0.1");
  });

  describe("flowmeter_float_sensor", () => {
    it.each([
      [0, 0],
      [50, -11],
      [100, -22],
    ])("should raise its float at %d by %d pixels", async (value, rise) => {
      const container = await draw(
        "flowmeter_float_sensor",
        new Map([["value", value]]),
      );
      const float = await find(container, ".pluto-meter__mover");
      await vi.waitFor(() => expect(offsetOf(float).y).toBeCloseTo(rise, 1));
      expect(offsetOf(float).x).toBeCloseTo(0, 6);
    });
  });

  describe("flowmeter_variable_area", () => {
    it.each([
      [0, 0],
      [100, 7],
    ])("should push its cone at %d by %d pixels downstream", async (value, push) => {
      const container = await draw(
        "flowmeter_variable_area",
        new Map([["value", value]]),
      );
      const cone = await find(container, ".pluto-meter__mover");
      await vi.waitFor(() => expect(offsetOf(cone).x).toBeCloseTo(push, 1));
    });
  });

  describe("on a pipe", () => {
    it.each(Object.keys(Flowmeters.DEFINITIONS))(
      "should lay the walls of %s over the walls of each pipe, past its ports",
      async (name) => {
        const pairs = [
          [6, 20],
          [14, 10],
        ];
        for (const widths of pairs)
          for (const scale of [0.5, 1, 2]) {
            const tubes = new Map(widths.map((width, i) => [String(i + 1), width]));
            const isWall = await drawWalls(name, tubes, scale);
            for (const [key, width] of tubes) {
              const wall = (width - Tube.WALL) / 2;
              expect({
                port: { key, width, scale },
                walls: [-wall, 0, wall].map((offset) => isWall(key, -0.9, offset)),
              }).toEqual({
                port: { key, width, scale },
                walls: [true, false, true],
              });
            }
          }
      },
    );

    it("should grow with a wider pipe, and keep its box and its axis", async () => {
      const drawn: Array<{ width: number; axis: number; middle: number }> = [];
      for (const tube of [10, 20]) {
        const node = await asNode("flowmeter_general", { tube });
        const frame = await vi.waitUntil(() =>
          node.querySelector<HTMLElement>(".pluto-custom-drawing__frame"),
        );
        expect(frame.style.getPropertyValue("--pluto-custom-drawing-frame-width")).toBe(
          "56.8px",
        );
        expect(
          frame.style.getPropertyValue("--pluto-custom-drawing-frame-height"),
        ).toBe("28.8px");
        const svg = frame.querySelector("svg");
        if (svg == null) throw new Error("expected the drawing in its frame");
        const handle = node.querySelector('.react-flow__handle[data-handleid="1"]');
        if (handle == null) throw new Error("expected handle 1");
        const box = node.getBoundingClientRect();
        const at = handle.getBoundingClientRect();
        drawn.push({
          width: svg.getBoundingClientRect().width,
          axis: at.top + at.height / 2 - box.top,
          middle: box.height / 2,
        });
      }
      expect(drawn[1].width / drawn[0].width).toBeCloseTo(2, 1);
      for (const { axis, middle } of drawn) expect(axis).toBeCloseTo(middle, 0);
    });

    describe.each(
      [6, 10, 20].flatMap((tube) => [0.5, 0.8, 1, 2].map((scale) => [tube, scale])),
    )("a Coriolis meter on a pipe %d wide at scale %d", (tube, scale) => {
      it("should keep its measuring tube within the radius of its bends", async () => {
        const node = await asNode("flowmeter_coriolis", { tube, scale });
        const path = await vi.waitUntil(() =>
          node.querySelector<SVGPathElement>(`path.pluto-meter__wall[d^="M-"]`),
        );
        const ctm = path.getScreenCTM();
        if (ctm == null) throw new Error("expected the tube on the screen");
        const width = parseFloat(computed(path, "stroke-width"));
        expect(width / 2).toBeLessThanOrEqual(BEND * ctm.a + 0.01);
      });
    });
  });
});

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

import { active, draw, find, MEDIUM, renderOnPipe } from "@/schematic/node/symboltest";

const shown = (el: Element): boolean => computed(el, "display") !== "none";

describe("Vacuum and cryogenics", () => {
  describe.each([
    ["cryopump", ".pluto-cryogenic__frost"],
    ["ion_pump", ".pluto-cryogenic__glow"],
    ["residual_gas_analyzer", ".pluto-cryogenic__glow"],
    ["superconducting_magnet", ".pluto-cryogenic__field"],
    ["heat_switch", ".pluto-cryogenic__gas"],
  ])("%s", (name, selector) => {
    it("should show its part only while on", async () => {
      const on = await find(await draw(name, active(1)), selector);
      await vi.waitFor(() => expect(shown(on)).toBe(true));
      const off = await find(await draw(name, active(0)), selector);
      await vi.waitFor(() => expect(shown(off)).toBe(false));
    });

    it("should hide its part while no source sets its state", async () => {
      const el = await find(await draw(name, new Map()), selector);
      await vi.waitFor(() => expect(shown(el)).toBe(false));
    });
  });

  describe.each([
    ["leak_detector", ".pluto-cryogenic__rotor"],
    ["cold_head", ".pluto-cryogenic__rotor"],
    ["bake_out_heater", ".pluto-cryogenic__heater"],
    ["temperature_stage", ".pluto-cryogenic__heater"],
    ["superconducting_magnet", ".pluto-cryogenic__heater"],
  ])("%s", (name, selector) => {
    it("should light its part only while on", async () => {
      const rest = resolve("var(--pluto-gray-l9)", "stroke");
      const off = await find(await draw(name, active(0)), selector);
      await vi.waitFor(() => expect(computed(off, "stroke")).toBe(rest));
      const on = await find(await draw(name, active(1)), selector);
      await vi.waitFor(() => expect(computed(on, "stroke")).not.toBe(rest));
    });
  });

  describe.each(["leak_detector", "residual_gas_analyzer"])("%s", (name) => {
    it("should light its display only while on", async () => {
      const quiet = resolve("var(--pluto-gray-l7)", "fill");
      const off = await find(await draw(name, active(0)), ".pluto-cryogenic__lamp");
      await vi.waitFor(() => expect(computed(off, "fill")).toBe(quiet));
      const on = await find(await draw(name, active(1)), ".pluto-cryogenic__lamp");
      await vi.waitFor(() => expect(computed(on, "fill")).not.toBe(quiet));
    });
  });

  describe("vacuum_gauge", () => {
    it.each([
      [0, "inset(0px 100% 0px 0px)"],
      [40, "inset(0px 60% 0px 0px)"],
      [100, "inset(0px 0% 0px 0px)"],
    ])("should light its display up to %d", async (value, clip) => {
      const container = await draw("vacuum_gauge", new Map([["value", value]]));
      const reading = await find(container, ".pluto-cryogenic__reading");
      await vi.waitFor(() => expect(computed(reading, "clip-path")).toBe(clip));
    });
  });

  it.each([
    ["dewar", new Map()],
    ["heat_switch", active(0)],
    ["heat_switch", active(1)],
  ])("should draw the walls of %s in the node color at %o", async (name, value) => {
    const wall = await find(await draw(name, value), ".pluto-cryogenic__wall");
    expect(shown(wall)).toBe(true);
    await vi.waitFor(() =>
      expect(computed(wall, "stroke")).toBe(resolve(color.hex(MEDIUM), "stroke")),
    );
  });

  it("should draw a vacuum's wall in the hollow gray, whatever its color", async () => {
    const container = await draw("vacuum_chamber", new Map());
    const walls = await find(container, '[stroke="var(--pluto-gray-l7)"]');
    await vi.waitFor(() =>
      expect(computed(walls, "stroke")).toBe(resolve("var(--pluto-gray-l7)", "stroke")),
    );
  });

  describe("on a pipe", () => {
    it("should wrap its jacket around the width of its pipe", async () => {
      const heights: number[] = [];
      for (const tube of [6, 20]) {
        const node = await renderOnPipe("bake_out_heater", tube);
        const heater = await vi.waitUntil(() =>
          node.querySelector<SVGGraphicsElement>(".pluto-cryogenic__heater"),
        );
        const jacket = heater.previousElementSibling?.previousElementSibling;
        if (!(jacket instanceof SVGGraphicsElement))
          throw new Error("expected the jacket before the seams and the element");
        heights.push(jacket.getBoundingClientRect().height);
      }
      expect(heights[1] - heights[0]).toBeCloseTo(14, 0);
    });
  });
});

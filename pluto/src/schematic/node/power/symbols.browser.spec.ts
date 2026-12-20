// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/Schematic.css";

import { computed, resolve } from "@synnaxlabs/lyra/styletest";
import { color } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";

import { active, draw, find, MEDIUM } from "@/schematic/node/symboltest";

const SHAPES = "path, circle, ellipse, rect, text";

/** shown returns whether every shape of el shows: el itself, or each shape in it when
 * it is a group, since looks hide shapes and never groups. */
const shown = (el: Element): boolean => {
  const shapes = el.matches(SHAPES) ? [el] : [...el.querySelectorAll(SHAPES)];
  if (shapes.length === 0) throw new Error("expected shapes to show");
  const showing = shapes.map((s) => computed(s, "display") !== "none");
  if (new Set(showing).size > 1) throw new Error("expected the shapes to show as one");
  return showing[0];
};

const COLORED = (): string => resolve(color.hex(MEDIUM), "stroke");

describe("Power", () => {
  describe.each(["circuit_breaker", "contactor", "disconnect_switch"])("%s", (name) => {
    it("should close its blade on the axis, and swing it up while open", async () => {
      // A part hides once the enumeration of its state loads, so each spec waits on the
      // part that hides.
      const closed = await draw(name, active(1));
      const open = await find(closed, ".pluto-power__off");
      await vi.waitFor(() => expect(shown(open)).toBe(false));
      expect(shown(await find(closed, ".pluto-power__on"))).toBe(true);
      const opened = await draw(name, active(0));
      const blade = await find(opened, ".pluto-power__on");
      await vi.waitFor(() => expect(shown(blade)).toBe(false));
      const swung = await find(opened, ".pluto-power__off");
      expect(shown(swung)).toBe(true);
      const [, load] = swung.querySelectorAll("path");
      await vi.waitFor(() => expect(computed(load, "stroke")).toBe(COLORED()));
    });

    it.each([0, 1])("should draw its qualifier in its color at %d", async (value) => {
      const container = await draw(name, active(value));
      const qualifier = await find(container, ".pluto-power__mark");
      await vi.waitFor(() => expect(computed(qualifier, "stroke")).toBe(COLORED()));
    });
  });

  it.each(["inverter", "transformer", "contactor", "battery"])(
    "should draw the conductors of %s in its color",
    async (name) => {
      const container = await draw(name, active(0));
      const conductor = await find(container, ".pluto-power__conductor");
      await vi.waitFor(() => expect(computed(conductor, "stroke")).toBe(COLORED()));
    },
  );

  it("should fill a contactor's coil in the brightest ink while on", async () => {
    const on = await draw("contactor", active(1));
    const coil = await find(on, ".pluto-power__on > path[fill-opacity]");
    await vi.waitFor(() => expect(shown(coil)).toBe(true));
    expect(computed(coil, "fill")).toBe(resolve("var(--pluto-gray-l11)", "fill"));
    const off = await draw("contactor", active(0));
    const dark = await find(off, ".pluto-power__on > path[fill-opacity]");
    await vi.waitFor(() => expect(shown(dark)).toBe(false));
  });

  it("should part a blown fuse's element and keep its color", async () => {
    const blown = await draw("fuse", active(1));
    const intact = await find(blown, ".pluto-power__off");
    await vi.waitFor(() => expect(shown(intact)).toBe(false));
    const parted = await find(blown, ".pluto-power__on");
    expect(shown(parted)).toBe(true);
    expect(computed(parted, "fill")).toBe(resolve(color.hex(MEDIUM), "fill"));
    const whole = await draw("fuse", active(0));
    const element = await find(whole, ".pluto-power__on");
    await vi.waitFor(() => expect(shown(element)).toBe(false));
    expect(shown(await find(whole, ".pluto-power__off"))).toBe(true);
  });

  it.each(
    [
      "inverter",
      "dc_power_supply",
      "battery_cycler_channel",
      "bms",
      "load_bank",
    ].flatMap((name) => [0, 1].map((value) => [name, value] as const)),
  )("should draw the marks of %s in its color at %d", async (name, value) => {
    const container = await draw(name, active(value));
    const mark = await find(container, ".pluto-power__mark");
    await vi.waitFor(() => expect(computed(mark, "stroke")).toBe(COLORED()));
  });

  it.each(["inverter", "power_meter", "load_bank", "circuit_breaker"])(
    "should tint the window of %s in its color only while on",
    async (name) => {
      const off = await draw(name, active(0));
      expect(computed(await find(off, ".pluto-power__glow"), "fill")).toBe("none");
      const on = await draw(name, active(1));
      const tint = await find(on, ".pluto-power__glow");
      await vi.waitFor(() =>
        expect(computed(tint, "fill")).toBe(resolve(color.hex(MEDIUM), "fill")),
      );
      expect(computed(tint, "fill-opacity")).toBe("0.22");
    },
  );

  it.each([
    ["power_meter", "kW", 0],
    ["power_meter", "kW", 1],
    ["insulation_monitor", "Ω", 0],
    ["insulation_monitor", "Ω", 1],
  ])(
    "should draw the word on %s's face, %s, in its color at %d",
    async (name, text, value) => {
      const container = await draw(name, active(value));
      const word = await find(container, "tspan.pluto-power__sign");
      expect(word.textContent).toBe(text);
      await vi.waitFor(() =>
        expect(computed(word, "fill")).toBe(resolve(color.hex(MEDIUM), "fill")),
      );
    },
  );

  it.each(["electronic_load", "load_bank"])(
    "should light the blades of %s's fan while it is on",
    async (name) => {
      const rest = resolve("var(--pluto-gray-l9)", "stroke");
      const off = await draw(name, active(0));
      expect(computed(await find(off, ".pluto-power__fan"), "stroke")).toBe(rest);
      const on = await draw(name, active(1));
      const blades = await find(on, ".pluto-power__fan");
      await vi.waitFor(() => expect(computed(blades, "stroke")).not.toBe(rest));
    },
  );

  describe("battery", () => {
    it.each([
      [64, "inset(0px 36% 0px 0px)"],
      [100, "inset(0px 0% 0px 0px)"],
    ])("should fill its charge from the left to %d", async (value, clip) => {
      const container = await draw("battery", new Map([["value", value]]));
      const charge = await find(container, ".pluto-power__charge");
      await vi.waitFor(() => expect(computed(charge, "clip-path")).toBe(clip));
    });

    it("should hold no charge while no value arrives", async () => {
      const container = await draw("battery", new Map());
      const charge = await find(container, ".pluto-power__charge");
      await vi.waitFor(() =>
        expect(computed(charge, "clip-path")).toBe("inset(0px 100% 0px 0px)"),
      );
    });

    it.each([
      [0, 0],
      [50, 23],
      [100, 46],
    ])("should move the front of its charge at %d by %d pixels", async (value, x) => {
      const container = await draw("battery", new Map([["value", value]]));
      const front = await find(container, ".pluto-power__front");
      const at = (): number =>
        (front as SVGGraphicsElement).transform.baseVal.consolidate()?.matrix.e ?? 0;
      await vi.waitFor(() => expect(at()).toBeCloseTo(x, 1));
    });

    it("should draw its body and charge in its color", async () => {
      const container = await draw("battery", new Map([["value", 50]]));
      const charge = await find(container, ".pluto-power__charge");
      await vi.waitFor(() =>
        expect(computed(charge, "fill")).toBe(resolve(color.hex(MEDIUM), "fill")),
      );
    });
  });
});

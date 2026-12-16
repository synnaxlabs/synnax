// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/Schematic.css";

import { computed, renderThemed, resolve } from "@synnaxlabs/lyra/styletest";
import { color } from "@synnaxlabs/x";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";

import { Node } from "@/schematic/node";
import { createSynnaxWrapper } from "@/testutil";
import { symbolNode } from "@/vis/symbolNode/aether";

const SynnaxWrapper = createSynnaxWrapper({
  client: null,
  additionalRegistry: symbolNode.REGISTRY,
});
const MEDIUM = color.construct("#2bc46b");

interface DrawnProps {
  name: string;
  values: Map<string, number>;
}

/** Drawn draws the built-in device with each state at its value, as a node does. */
const Drawn = ({ name, values }: DrawnProps): ReactElement => {
  const spec = Node.BUILTINS.get(name);
  if (spec == null) throw new Error(`${name} is not a built-in`);
  const paints = Node.Custom.usePaints(spec, values, {
    builtin: true,
    nodeColor: MEDIUM,
  });
  const readings = Object.fromEntries(
    [...values].map(([key, value]) => [key, { value }]),
  );
  return (
    <Node.Primitive.Div>
      <Node.Custom.Drawing spec={spec} builtin paints={paints} readings={readings} />
    </Node.Primitive.Div>
  );
};

const draw = async (name: string, values: Map<string, number>): Promise<Element> => {
  const { container } = await renderThemed(
    <SynnaxWrapper>
      <Drawn name={name} values={values} />
    </SynnaxWrapper>,
  );
  return container;
};

const find = async (container: Element, selector: string): Promise<SVGElement> =>
  await vi.waitUntil(() => container.querySelector<SVGElement>(selector));

const active = (value: number): Map<string, number> => new Map([["active", value]]);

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

const QUIET = (): string => resolve("var(--pluto-gray-l7)", "stroke");
const DEAD = (): string => resolve("var(--pluto-gray-l6)", "stroke");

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
      expect(computed(load, "stroke")).toBe(DEAD());
    });

    it("should light its qualifier only while closed", async () => {
      const closed = await draw(name, active(1));
      const lit = await find(closed, ".pluto-power__lit");
      await vi.waitFor(() =>
        expect(computed(lit, "stroke")).not.toBe(
          resolve("var(--pluto-gray-l9)", "stroke"),
        ),
      );
      const open = await draw(name, active(0));
      expect(computed(await find(open, ".pluto-power__lit"), "stroke")).toBe(
        resolve("var(--pluto-gray-l9)", "stroke"),
      );
    });
  });

  it.each(["inverter", "transformer", "contactor", "battery"])(
    "should draw the conductors of %s in its color",
    async (name) => {
      const container = await draw(name, active(0));
      const conductor = await find(container, ".pluto-power__conductor");
      await vi.waitFor(() =>
        expect(computed(conductor, "stroke")).toBe(
          resolve(color.hex(MEDIUM), "stroke"),
        ),
      );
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

  it("should part a blown fuse's element and kill its load side", async () => {
    const blown = await draw("fuse", active(1));
    const intact = await find(blown, ".pluto-power__off");
    await vi.waitFor(() => expect(shown(intact)).toBe(false));
    const parts = blown.querySelectorAll(".pluto-power__on");
    expect(parts).toHaveLength(2);
    expect([...parts].every(shown)).toBe(true);
    expect(computed(parts[1], "fill")).toBe(resolve("var(--pluto-gray-l6)", "fill"));
    const whole = await draw("fuse", active(0));
    const element = await find(whole, ".pluto-power__on");
    await vi.waitFor(() => expect(shown(element)).toBe(false));
    expect(shown(await find(whole, ".pluto-power__off"))).toBe(true);
  });

  it.each(["inverter", "dc_power_supply", "battery_cycler_channel", "bms"])(
    "should draw the marks of %s quiet while off and in its color while on",
    async (name) => {
      const off = await draw(name, active(0));
      const quiet = await find(off, ".pluto-power__lit");
      // The marks keep their quiet ink until the state's enumeration loads.
      await vi.waitFor(() => expect(computed(quiet, "stroke")).toBe(QUIET()));
      const on = await draw(name, active(1));
      const lit = await find(on, ".pluto-power__lit");
      await vi.waitFor(() =>
        expect(computed(lit, "stroke")).toBe(resolve(color.hex(MEDIUM), "stroke")),
      );
    },
  );

  it("should tint a converter's window in its color only while on", async () => {
    const off = await draw("inverter", active(0));
    expect(computed(await find(off, "path.pluto-power__glow"), "fill")).toBe("none");
    const on = await draw("inverter", active(1));
    const tint = await find(on, "path.pluto-power__glow");
    await vi.waitFor(() =>
      expect(computed(tint, "fill")).toBe(resolve(color.hex(MEDIUM), "fill")),
    );
    expect(computed(tint, "fill-opacity")).toBe("0.22");
  });

  it.each([
    ["power_meter", "kW"],
    ["insulation_monitor", "Ω"],
  ])("should light the word on %s's face only while on", async (name, text) => {
    const off = await draw(name, active(0));
    const word = await find(off, "tspan.pluto-power__glow");
    expect(word.textContent).toBe(text);
    expect(computed(word, "fill")).toBe(resolve("var(--pluto-gray-l7)", "fill"));
    const on = await draw(name, active(1));
    const lit = await find(on, "tspan.pluto-power__glow");
    await vi.waitFor(() =>
      expect(computed(lit, "fill")).toBe(resolve(color.hex(MEDIUM), "fill")),
    );
  });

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

  it("should carry power on a load bank's steps only while it is on", async () => {
    const off = await draw("load_bank", active(0));
    expect(computed(await find(off, ".pluto-power__lit"), "stroke")).toBe(DEAD());
    const on = await draw("load_bank", active(1));
    const steps = await find(on, ".pluto-power__lit");
    await vi.waitFor(() =>
      expect(computed(steps, "stroke")).toBe(resolve(color.hex(MEDIUM), "stroke")),
    );
  });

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

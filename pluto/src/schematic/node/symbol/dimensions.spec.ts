// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { describe, expect, it } from "vitest";

import { Node } from "@/schematic/node";
import { Agitators } from "@/schematic/node/agitators";
import { mountOf } from "@/schematic/node/builtins";
import { Region } from "@/schematic/node/common/region";
import { resolveBuiltin } from "@/schematic/node/symbol/resolve";

const createConfig = (
  name: string,
  fields: Partial<schematic.SymbolNodeConfig> = {},
): schematic.SymbolNodeConfig =>
  schematic.symbolNodeConfigZ.parse({
    variant: "symbol",
    spec: { type: "builtin", name },
    ...fields,
  });

describe("Schematic.Node.dimensionsOf", () => {
  it.each([...Agitators.MOUNTED])(
    "should draw %s from its dimensions at a fixed mount",
    (name) => {
      const original = createConfig(name);
      const base = Node.BUILTINS.get(name);
      expect(resolveBuiltin(name, undefined, 1, original).spec).toBe(base);
      const config = createConfig(name, { shaftLength: 110, impellerDiameter: 80 });
      const [shaft, diameter] = Node.dimensionsOf(config);
      const side = name === "side_entry_agitator";
      const mount = mountOf(name)!;
      expect(shaft).toMatchObject({
        key: "shaftLength",
        value: 110,
        axis: side ? "x" : "y",
        at: { x: mount.x + (side ? 110 : 0), y: mount.y + (side ? 0 : 110) },
      });
      expect(diameter).toMatchObject({
        key: "impellerDiameter",
        value: 80,
        axis: side ? "y" : "x",
        multiplier: 2,
        at: { x: shaft.at.x + (side ? 0 : 40), y: shaft.at.y + (side ? 40 : 0) },
      });
      const tubes = new Map([["4", 20]]);
      const resized = resolveBuiltin(name, tubes, 2, config);
      const spec = resized.spec!;
      expect(spec.drawing.markup).not.toEqual(base?.drawing.markup);
      const drawn = Region.measure(spec.drawing.markup)!;
      const { inset } = Node.Custom.placeInFrame({
        spec,
        frame: resized.frame,
        scale: 2,
      })!;
      const { position } = spec.handles[0];
      expect(inset.left + position.x * drawn.width * 2).toBeCloseTo(mount.x * 2);
      expect(inset.top + position.y * drawn.height * 2).toBeCloseTo(mount.y * 2);
      expect(resolveBuiltin(name, tubes, 2, config).spec).toBe(spec);
      expect(
        resolveBuiltin(name, tubes, 2, { ...config, shaftLength: 100 }).spec,
      ).not.toBe(spec);
      expect(
        resolveBuiltin(name, tubes, 2, { ...config, impellerDiameter: 40 }).spec,
      ).not.toBe(spec);
      expect(resolveBuiltin(name, undefined, 1, original).spec).toBe(base);
    },
  );

  it("should move only the upper impeller when spacing changes", () => {
    const name = "two_impeller_agitator";
    const narrow = createConfig(name, { shaftLength: 70, impellerSpacing: 20 });
    const wide = { ...narrow, impellerSpacing: 35 };
    const [shaft, diameter, upper] = Node.dimensionsOf(narrow);
    const [lower, blade, moved] = Node.dimensionsOf(wide);
    expect(lower.at).toEqual(shaft.at);
    expect(blade).toEqual(diameter);
    expect(moved).toMatchObject({ key: "impellerSpacing", axis: "y", multiplier: -1 });
    expect(moved.at.y).toBeCloseTo(upper.at.y - 15);
    expect(moved.max).toBeLessThan(lower.value);
    expect(resolveBuiltin(name, undefined, 1, narrow).spec?.drawing.markup).not.toEqual(
      resolveBuiltin(name, undefined, 1, wide).spec?.drawing.markup,
    );
  });

  it.each(["temperature_transmitter", "humidity_transmitter", "thermowell"])(
    "should keep the pipe centered and bound %s to its pipe at the drawn scale",
    (name) => {
      const config = createConfig(name, { scale: 2, probeDepth: 65 });
      const tubes = new Map([
        ["1", 6],
        ["2", 14],
      ]);
      const [loose] = Node.dimensionsOf(config);
      const [mounted] = Node.dimensionsOf(config, tubes);
      expect(loose).toMatchObject({ key: "probeDepth", value: 65, axis: "y" });
      expect(mounted).toMatchObject({ key: "probeDepth", value: 7, max: 7 });
      expect(config.probeDepth).toBe(65);
      const { spec, frame } = resolveBuiltin(name, undefined, 2, config);
      const base = Node.BUILTINS.get(name)!;
      expect(frame?.dimensions).toEqual(Region.measure(base.drawing.markup));
      expect(spec?.handles).toEqual(base.handles);
      expect(spec?.drawing.markup).not.toBe(base.drawing.markup);
      const body = Node.Custom.bodyInFrame({ spec: spec!, frame })!;
      expect(body.frame.height - body.inset.bottom).toBeCloseTo(loose.at.y + 1);
      expect(body.inset.top).toBeCloseTo(0);
      const bounded = resolveBuiltin(name, tubes, 2, config);
      const atWall = resolveBuiltin(name, tubes, 2, {
        ...config,
        probeDepth: mounted.max,
      });
      expect(bounded.spec).toEqual(atWall.spec);
    },
  );

  it.each([
    ["temperature_transmitter", 2],
    ["humidity_transmitter", 1.7],
    ["thermowell", 2],
  ] as const)("should place the grip at the original tip of %s", (name, tip) => {
    const config = createConfig(name, { scale: 2 });
    const base = Node.BUILTINS.get(name)!;
    const box = Region.measure(base.drawing.markup)!;
    for (const width of [6, 10, 14, 20]) {
      const [grip] = Node.dimensionsOf(config, new Map([["1", width]]));
      expect(grip.value).toBeCloseTo(width / 4 + tip);
      expect(grip.at.y).toBeCloseTo(box.height / 2 + tip);
    }
  });

  it.each(["vent_stack", "flare_stack"])(
    "should keep the foot of %s below a wide pipe at small scale",
    (name) => {
      const scale = 0.25;
      const config = createConfig(name, { scale, stackHeight: 1 });
      const tubes = new Map([["1", 20]]);
      const [grip] = Node.dimensionsOf(config, tubes);
      expect(grip.value).toBe(grip.min);
      const { spec } = resolveBuiltin(name, tubes, scale, config);
      const size = Region.measure(spec!.drawing.markup)!;
      const inlet = spec!.handles[0].position;
      // Both plates together stand 15 units tall with half a unit of padding.
      const foot = size.height * (1 - inlet.y) - 15.5;
      expect(foot * scale).toBeGreaterThanOrEqual(10);
    },
  );

  it.each(["vent_stack", "flare_stack"])(
    "changes the height of %s above the inlet without moving it",
    (name) => {
      const tubes = new Map([["1", 20]]);
      const original = createConfig(name);
      const position = (height: number) => {
        const config = { ...original, stackHeight: height };
        const [grip] = Node.dimensionsOf(config, tubes);
        expect(grip).toMatchObject({
          key: "stackHeight",
          value: height,
          multiplier: -1,
        });
        const { spec, frame } = resolveBuiltin(name, tubes, 1, config);
        const { inset } = Node.Custom.placeInFrame({ spec: spec!, frame, scale: 1 })!;
        const size = Region.measure(spec!.drawing.markup)!;
        const inlet = spec!.handles[0].position;
        expect(inset.top + size.height * inlet.y).toBeCloseTo(grip.at.y + height);
        expect(resolveBuiltin(name, tubes, 1, config).spec).toBe(spec);
        return {
          base: inset.top + size.height,
          tip: inset.top,
          x: inset.left + size.width * inlet.x,
        };
      };
      const a = position(80);
      const b = position(230);
      expect(a.x).toBeCloseTo(b.x);
      expect(a.base).toBeCloseTo(b.base);
      expect(a.tip - b.tip).toBeCloseTo(150);
      expect(Node.dimensionsOf(original)[0].value).toBe(266);
    },
  );

  it.each(["rotary_mixer", "instrument_bubble", "gate_valve", "unknown"])(
    "should omit mount dimensions for %s",
    (name) => {
      expect(Node.dimensionsOf(createConfig(name))).toEqual([]);
      expect(mountOf(name)).toBeUndefined();
    },
  );
});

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
import { Tube } from "@/schematic/tube";

/** OLD are the flowmeters that drew before this family, and the width of the box each
 * had, 28.8 pixels high: 71 or 72 by 36 units at the scale of built-in drawings. */
const OLD: Array<[name: string, width: number]> = [
  ["flowmeter_general", 56.8],
  ["flowmeter_coriolis", 56.8],
  ["flowmeter_electromagnetic", 56.8],
  ["flowmeter_turbine", 56.8],
  ["flowmeter_pulse", 56.8],
  ["flowmeter_positive_displacement", 57.6],
  ["flowmeter_ring_piston", 56.8],
  ["flowmeter_float_sensor", 56.8],
  ["flowmeter_variable_area", 56.8],
  ["flowmeter_orifice", 57.6],
  ["flowmeter_nozzle", 56.8],
  ["flowmeter_venturi", 56.8],
];
/** NEW are the flowmeters this family adds. */
const NEW = ["flowmeter_ultrasonic", "flowmeter_thermal_mass"];
const NAMES = [...OLD.map(([name]) => name), ...NEW];
/** UPRIGHT is the rotameter, whose pipe runs in at the bottom and out at the top. */
const UPRIGHT = "flowmeter_float_sensor";
const ACROSS = NAMES.filter((name) => name !== UPRIGHT);
/** WALL is the width of a pipe's wall. */
const WALL = 1.5;
/** SHARED are the meters that share the general meter's box and ports. */
const SHARED = [
  "flowmeter_general",
  "flowmeter_electromagnetic",
  "flowmeter_turbine",
  "flowmeter_pulse",
  "flowmeter_ultrasonic",
  "flowmeter_thermal_mass",
  "flowmeter_variable_area",
  "flowmeter_nozzle",
];

const specOf = (name: string): schematic.symbol.Spec => {
  const spec = Node.BUILTINS.get(name);
  if (spec == null) throw new Error(`expected a spec for ${name}`);
  return spec;
};

const on = (tube: number): Node.Custom.Tubes => new Map([["1", tube]]);

const pair = (inlet: number, outlet: number, a = "1", b = "2"): Node.Custom.Tubes =>
  new Map([
    [a, inlet],
    [b, outlet],
  ]);

const sizedOf = (name: string): Node.Custom.Sized => {
  const sized = Flowmeters.SIZED[name];
  if (sized == null) throw new Error(`expected ${name} to draw for its pipe`);
  return sized;
};

const handle = (spec: schematic.symbol.Spec, key: string): schematic.symbol.Handle => {
  const found = spec.handles.find((h) => h.key === key);
  if (found == null) throw new Error(`expected handle ${key}`);
  return found;
};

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
    const { x, y } = handle(spec, key).position;
    return [inset.left + x * width, inset.top + y * height];
  });
};

/** sharesPorts reports whether a meter's ports sit within a thousandth of a pixel of
 * the general meter's. */
const sharesPorts = (name: string): boolean => {
  const general = portsInBox("flowmeter_general");
  return portsInBox(name).every((p, i) =>
    p.every((v, axis) => Math.abs(v - general[i][axis]) < 1e-3),
  );
};

const lookOf = (spec: schematic.symbol.Spec, key: string): schematic.symbol.Look => {
  const look = spec.looks.find((l) => l.key === key);
  if (look == null) throw new Error(`expected the look ${key}`);
  return look;
};

const viewBox = (spec: schematic.symbol.Spec): [width: number, height: number] => {
  const match = /viewBox="0 0 ([\d.]+) ([\d.]+)"/.exec(spec.drawing.markup);
  if (match == null) throw new Error("expected a view box");
  return [Number(match[1]), Number(match[2])];
};

/** The first wall joins the two ports. Read its ends in handle order. */
const wallOffsets = (name: string, spec: schematic.symbol.Spec): number[] => {
  const { markup } = spec.drawing;
  const scale = Number(/scale\(([\d.]+)\)/.exec(markup)?.[1] ?? 1);
  const path = /class="pluto-meter__wall" d="M([^M"]+)/.exec(markup)?.[1];
  if (path == null) throw new Error("expected the walls of the pipe");
  const points = path.split("L");
  const ends = [points[0], points[points.length - 1]].map((p) =>
    p.split(" ").map(Number),
  );
  const upright = name === UPRIGHT;
  if (upright ? ends[0][1] < 0 : ends[0][0] > 0) ends.reverse();
  return ends.map((pt) => Math.abs(pt[upright ? 0 : 1]) * scale);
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

  describe.each(NAMES)("%s with unlike pipes", (name) => {
    it("should fit each process port and distinguish the reversed pair", () => {
      const sized = sizedOf(name);
      const widths = pair(6, 20);
      const reversed = pair(20, 6);
      for (const scale of [0.5, 1, 2]) {
        const forward = sized.draw(widths, scale);
        const backward = sized.draw(reversed, scale);
        expect(forward.drawing.markup).not.toEqual(backward.drawing.markup);
        expect(sized.draw(widths, scale)).toBe(forward);
        if (name === "flowmeter_coriolis") {
          const k = 2 * scale;
          const reducer = /class="pluto--solid" d="M-[\d.]+ (-?[\d.]+)/.exec(
            forward.drawing.markup,
          );
          expect(-Number(reducer?.[1]) * k).toBeCloseTo(3, 1);
          continue;
        }
        const [inlet, outlet] = wallOffsets(name, forward);
        expect(inlet * scale).toBeCloseTo((6 - WALL) / 2, 1);
        expect(outlet * scale).toBeCloseTo((20 - WALL) / 2, 1);
      }
    });

    it("should fit an open port to the other pipe and ignore unrelated handles", () => {
      const sized = sizedOf(name);
      const both = sized.draw(pair(6, 6));
      expect(sized.draw(on(6))).toBe(both);
      expect(sized.draw(new Map([["2", 6]]))).toBe(both);
      if (name === UPRIGHT)
        expect(sized.draw(pair(6, 20, "4", "3"))).toBe(sized.draw(pair(6, 20)));
      else expect(sized.draw(pair(6, 20, "1", "3"))).toBe(both);
    });
  });

  it("should list each meter in the flowmeters group, in the board's order", () => {
    expect(Flowmeters.GROUP.symbols).toEqual([
      "flowmeter_general",
      "flowmeter_coriolis",
      "flowmeter_electromagnetic",
      "flowmeter_turbine",
      "flowmeter_pulse",
      "flowmeter_ultrasonic",
      "flowmeter_thermal_mass",
      "flowmeter_positive_displacement",
      "flowmeter_ring_piston",
      "flowmeter_float_sensor",
      "flowmeter_variable_area",
      "flowmeter_orifice",
      "flowmeter_nozzle",
      "flowmeter_venturi",
    ]);
    expect(Object.keys(Flowmeters.BUILTINS).sort()).toEqual([...NAMES].sort());
    expect(Object.keys(Flowmeters.NAMES).sort()).toEqual([...NAMES].sort());
  });

  it.each([
    ["flowmeter_pulse", "Vortex", "Vortex flowmeter"],
    ["flowmeter_positive_displacement", "Oval gear", "Oval gear flowmeter"],
    ["flowmeter_float_sensor", "Rotameter", "Rotameter"],
    ["flowmeter_nozzle", "Flow nozzle", "Flow nozzle"],
    ["flowmeter_ultrasonic", "Ultrasonic", "Ultrasonic flowmeter"],
    ["flowmeter_thermal_mass", "Thermal mass", "Thermal mass flowmeter"],
  ] as const)("should name %s for the meter it draws", (key, name, label) => {
    expect(Flowmeters.NAMES[key]).toEqual({ name, label });
  });

  describe.each(NAMES)("%s", (name) => {
    const spec = specOf(name);

    it("should hold the flow it reads in one number state", () => {
      expect(spec.states).toEqual([
        {
          type: "number",
          key: "value",
          name: "Value",
          bounds: { lower: 0, upper: 100 },
        },
      ]);
    });

    it("should take no command and no click", () => {
      expect(spec.commands).toEqual([]);
      expect(spec.interactions).toEqual([]);
    });

    it("should draw its walls in the node color", () => {
      expect(lookOf(spec, "wall")).toEqual({
        key: "wall",
        part: "wall",
        stroke: { type: "node" },
      });
    });

    it("should draw in pixels, with strokes that keep their width", () => {
      expect(spec.scale).toBe(1);
      expect(spec.strokeScaled).toBe(false);
    });

    it("should keep each handle on the edge of its box or inside it", () => {
      for (const { position } of spec.handles) {
        expect(position.x).toBeGreaterThanOrEqual(0);
        expect(position.x).toBeLessThanOrEqual(1);
        expect(position.y).toBeGreaterThanOrEqual(0);
        expect(position.y).toBeLessThanOrEqual(1);
      }
    });

    it("should draw for a pipe of the default width", () => {
      expect(sizedOf(name).draw()).toBe(spec);
    });

    it("should draw for the width of its pipe", () => {
      const sized = sizedOf(name);
      expect(sized.draw(on(20)).drawing.markup).not.toBe(
        sized.draw(on(6)).drawing.markup,
      );
    });

    it("should grow with a pipe wider than the default", () => {
      // The span between its ports, which holds no overrun past them.
      const span = (s: schematic.symbol.Spec): number => {
        const [width, height] = viewBox(s);
        const [a, b] = [handle(s, "1").position, handle(s, "2").position];
        return Math.hypot((b.x - a.x) * width, (b.y - a.y) * height);
      };
      const wide = sizedOf(name).draw(on(20));
      expect(span(wide) / span(spec)).toBeCloseTo(2, 1);
      expect(viewBox(wide)[1] / viewBox(spec)[1]).toBeCloseTo(2, 1);
    });

    it("should center its drawing on the box it keeps", () => {
      expect(sizedOf(name).frame.anchor).toBeUndefined();
    });
  });

  describe.each(ACROSS)("%s", (name) => {
    const spec = specOf(name);

    it("should fill the display of its head from the left with the flow", () => {
      expect(lookOf(spec, "reading")).toEqual({
        key: "reading",
        part: "reading",
        stroke: { type: "node" },
        motion: { type: "level", state: "value", side: "left" },
      });
      expect(spec.parts).toContainEqual({
        key: "reading",
        name: "Reading",
        selectors: [".pluto-meter__reading"],
      });
    });

    it("should keep handles 1 to 4 on its left, right, top, and bottom", () => {
      expect(spec.handles.map(({ key, orientation }) => [key, orientation])).toEqual([
        ["1", "left"],
        ["2", "right"],
        ["3", "top"],
        ["4", "bottom"],
      ]);
    });

    it("should run its pipe through the middle of its box", () => {
      expect(handle(spec, "1").position.y).toBe(0.5);
      expect(handle(spec, "2").position.y).toBe(0.5);
      expect(handle(spec, "1").position.x).toBeLessThan(0.5);
      expect(handle(spec, "2").position.x).toBeGreaterThan(0.5);
    });

    it("should put handle 3 on top of its head and 4 under its body", () => {
      expect(handle(spec, "3").position.y).toBeLessThan(0.5);
      expect(handle(spec, "4").position.y).toBeGreaterThan(0.5);
    });
  });

  describe.each(
    NAMES.filter((name) => name !== "flowmeter_coriolis").flatMap((name) =>
      [6, 10, 14, 20].flatMap((tube) =>
        [0.8, 1, 2].map((scale): [string, number, number] => [name, tube, scale]),
      ),
    ),
  )("%s on a pipe %d wide at scale %d", (name, tube, scale) => {
    it("should meet the walls of its pipe", () => {
      for (const offset of wallOffsets(name, sizedOf(name).draw(on(tube), scale)))
        expect(offset * scale).toBeCloseTo(tube / 2 - WALL / 2, 1);
    });
  });

  describe.each(
    NAMES.flatMap((name) =>
      [10, 20].flatMap((tube) =>
        [0.5, 1, 2].map((scale): [string, number, number] => [name, tube, scale]),
      ),
    ),
  )("%s on a pipe %d wide at scale %d", (name, tube, scale) => {
    it("should run its walls a screen pixel past each port, over its pipe", () => {
      const spec = sizedOf(name).draw(on(tube), scale);
      const { markup } = spec.drawing;
      // A Coriolis reducer extends the measuring tube to its port.
      const walls =
        (name === "flowmeter_coriolis"
          ? /class="pluto--solid" d="M(-?[\d.]+) (-?[\d.]+)/.exec(markup)
          : null) ?? /class="pluto-meter__wall" d="M(-?[\d.]+) (-?[\d.]+)/.exec(markup);
      if (walls == null) throw new Error("expected the walls of the pipe");
      const k = Number(/scale\(([\d.]+)\)/.exec(markup)?.[1] ?? 1);
      const upright = name === UPRIGHT;
      const [width, height] = viewBox(spec);
      const { x, y } = handle(spec, "1").position;
      const port = upright
        ? Math.abs(y * height - height / 2)
        : Math.abs(x * width - width / 2);
      const end = Math.abs(Number(walls[upright ? 2 : 1])) * k;
      expect((end - port) * scale).toBeCloseTo(1, 1);
    });
  });

  it("should draw no clip path or mask", () => {
    for (const name of NAMES)
      expect({ name, markup: specOf(name).drawing.markup }).toEqual({
        name,
        markup: expect.not.stringMatching(/clip|mask/),
      });
  });

  describe.each(OLD)("%s", (name, width) => {
    it("should keep the box it had before it drew from code", () => {
      expect(sizedOf(name).frame).toEqual({
        dimensions: { width, height: 28.8 },
      });
    });

    it("should keep its middle where the middle of its old box was", () => {
      const spec = specOf(name);
      const placed = Node.Custom.placeInFrame({ spec, frame: sizedOf(name).frame });
      if (placed == null) throw new Error("expected the meter to draw in its frame");
      const { frame, inset } = placed;
      const width = frame.width - inset.left - inset.right;
      const height = frame.height - inset.top - inset.bottom;
      expect(inset.left + width / 2).toBeCloseTo(frame.width / 2, 6);
      expect(inset.top + height / 2).toBeCloseTo(14.4, 6);
    });
  });

  describe.each(NEW)("%s", (name) => {
    it("should keep the general meter's box", () => {
      expect(sizedOf(name).frame).toEqual(sizedOf("flowmeter_general").frame);
    });
  });

  describe.each(SHARED)("%s", (name) => {
    it("should share the general meter's ports, so a swap moves no pipe", () => {
      expect(sharesPorts(name)).toBe(true);
    });
  });

  describe.each(NAMES.filter((name) => !SHARED.includes(name)))("%s", (name) => {
    it("should not share the general meter's ports", () => {
      expect(sharesPorts(name)).toBe(false);
    });
  });

  describe.each(NAMES.filter((name) => name !== "flowmeter_coriolis"))("%s", (name) => {
    it("should fill its medium in the node color", () => {
      expect(lookOf(specOf(name), "solid")).toEqual({
        key: "solid",
        part: "solid",
        fill: { type: "node" },
      });
    });
  });

  describe("flowmeter_coriolis", () => {
    it("should tint the bore of its measuring tube in the node color", () => {
      const { markup } = specOf("flowmeter_coriolis").drawing;
      expect(markup).toMatch(
        /class="pluto-meter__wall" d="M-27 0[^"]*"[^>]*stroke-opacity="0.28"/,
      );
    });

    it("should draw its measuring tube as wide as its pipe", () => {
      for (const tube of [6, 20])
        expect(sizedOf("flowmeter_coriolis").draw(on(tube)).drawing.markup).toMatch(
          new RegExp(
            `class="pluto-meter__wall" d="M-2[^"]*"[^>]*stroke-width="${tube}"`,
          ),
        );
    });

    it("should narrow its measuring tube to its bends on a node scaled down", () => {
      const widthOf = (tube: number, scale: number): number => {
        const { markup } = sizedOf("flowmeter_coriolis").draw(on(tube), scale).drawing;
        const width =
          /class="pluto-meter__wall" d="M-2[^"]*"[^>]*stroke-width="([\d.]+)"/.exec(
            markup,
          )?.[1];
        if (width == null) throw new Error("expected the measuring tube");
        return Number(width);
      };
      // Its bends have a radius of 6 units, so they hold a tube 12 units wide.
      expect(widthOf(10, 1)).toBe(10);
      expect(widthOf(10, 0.8)).toBeCloseTo(9.6, 2);
      expect(widthOf(10, 0.5)).toBeCloseTo(6, 2);
      expect(widthOf(20, 0.5)).toBeCloseTo(12, 2);
    });
  });

  describe(UPRIGHT, () => {
    const spec = specOf(UPRIGHT);

    it("should take its pipe in below at 1 and 4, and out above at 2 and 3", () => {
      expect(spec.handles.map(({ key, orientation }) => [key, orientation])).toEqual([
        ["1", "bottom"],
        ["2", "top"],
        ["3", "top"],
        ["4", "bottom"],
      ]);
      const [inlet, outlet] = [handle(spec, "1").position, handle(spec, "2").position];
      expect(handle(spec, "4").position).toEqual(inlet);
      expect(handle(spec, "3").position).toEqual(outlet);
      expect(inlet.x).toBe(0.5);
      expect(outlet.x).toBe(0.5);
      expect(inlet.y).toBeGreaterThan(outlet.y);
    });

    it("should raise its float 22 pixels from its seat at the top of the flow", () => {
      const [, height] = viewBox(spec);
      const look = lookOf(spec, "mover");
      expect(look.motion).toMatchObject({
        type: "move",
        state: "value",
        from: { x: 0, y: 0 },
      });
      if (look.motion?.type !== "move") throw new Error("expected a move");
      expect(look.motion.to.x).toBe(0);
      expect(look.motion.to.y * height).toBeCloseTo(-22, 1);
      expect(spec.parts).toContainEqual({
        key: "mover",
        name: "Float",
        selectors: [".pluto-meter__mover"],
      });
    });
  });

  describe("flowmeter_variable_area", () => {
    it("should push its cone 7 pixels downstream at the top of the flow", () => {
      const spec = specOf("flowmeter_variable_area");
      const [width] = viewBox(spec);
      const { motion } = lookOf(spec, "mover");
      if (motion?.type !== "move") throw new Error("expected a move");
      expect(motion.to.x * width).toBeCloseTo(7, 1);
      expect(motion.to.y).toBe(0);
    });
  });

  it.each(
    NAMES.filter(
      (name) => !["flowmeter_float_sensor", "flowmeter_variable_area"].includes(name),
    ),
  )("should keep every part of %s still", (name) => {
    expect(specOf(name).looks.filter((l) => l.motion?.type === "move")).toEqual([]);
  });

  it("should draw a meter as before after a resize passes many scales", () => {
    const sized = sizedOf("flowmeter_general");
    for (let k = 0; k < 100; k++) sized.draw(on(10), 1 + k / 50);
    expect(sized.draw()).toEqual(specOf("flowmeter_general"));
  });
});

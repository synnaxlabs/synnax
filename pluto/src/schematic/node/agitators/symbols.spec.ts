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
import { Agitators } from "@/schematic/node/agitators";

/** OLD are the agitators that drew before this family, with the box each kept, in
 * pixels. */
const OLD: Array<[name: keyof typeof Agitators.SIZED, width: number, height: number]> =
  [
    ["agitator", 70.4, 68.8],
    ["propeller_agitator", 69.6, 69.6],
    ["flat_blade_agitator", 69.6, 69.6],
    ["paddle_agitator", 69.6, 69.6],
    ["cross_beam_agitator", 69.6, 69.6],
    ["helical_agitator", 69.6, 69.6],
  ];
/** HANDLES holds where each agitator's handle 4 sits in its box, as a share of its
 * size: where it sat on main for the agitators that drew before this family. */
const HANDLES: Record<string, { x: number; y: number }> = {
  agitator: { x: 0.5, y: 0.01 },
  propeller_agitator: { x: 0.51, y: 0.02 },
  flat_blade_agitator: { x: 0.51, y: 0.02 },
  paddle_agitator: { x: 0.51, y: 0.02 },
  cross_beam_agitator: { x: 0.51, y: 0.02 },
  helical_agitator: { x: 0.51, y: 0.02 },
  anchor_agitator: { x: 0.5, y: 0.02 },
  sawtooth_disperser: { x: 0.5, y: 0.02 },
  two_impeller_agitator: { x: 0.5, y: 0.02 },
  side_entry_agitator: { x: 0.02, y: 0.5 },
};
/** NEW are the agitators this family adds, which keep a box the size of the old. */
const NEW: Array<keyof typeof Agitators.SIZED> = [
  "anchor_agitator",
  "sawtooth_disperser",
  "two_impeller_agitator",
  "side_entry_agitator",
];
/** MOUNTED are the agitators that stand on a vessel's nozzle. */
const MOUNTED = [...OLD.map(([name]) => name), ...NEW];
/** MIXER is the mixer that sits on a line. */
const MIXER = "rotary_mixer";
/** ORDER is the order of the toolbar group, as the board shows the kinds. */
const ORDER = [
  "agitator",
  "propeller_agitator",
  "flat_blade_agitator",
  "paddle_agitator",
  "cross_beam_agitator",
  "anchor_agitator",
  "helical_agitator",
  "sawtooth_disperser",
  "two_impeller_agitator",
  "side_entry_agitator",
  MIXER,
];
/** FRAMES are the kinds whose impellers are bars that sweep the wall. */
const FRAMES = ["cross_beam_agitator", "anchor_agitator", "helical_agitator"];
/** SHAPES is the most shapes that an agitator draws. */
const SHAPES = 16;

const specOf = (name: string): schematic.symbol.Spec => {
  const spec = Node.BUILTINS.get(name);
  if (spec == null) throw new Error(`expected a spec for ${name}`);
  return spec;
};

const parse = (spec: schematic.symbol.Spec): Document =>
  new DOMParser().parseFromString(spec.drawing.markup, "image/svg+xml");

const lookOf = (spec: schematic.symbol.Spec, key: string): schematic.symbol.Look => {
  const look = spec.looks.find((l) => l.key === key);
  if (look == null) throw new Error(`expected a look keyed ${key}`);
  return look;
};

const RUNNING = { type: "equals", state: "active", values: [1] };
const REST = "var(--pluto-gray-l9)";
const LIT = { type: "color", value: { type: "fixed", value: expect.anything() } };

/** handleIn returns where the handle with the key sits in the box that the symbol of
 * the name keeps, in pixels from its top left. */
const handleIn = (name: keyof typeof Agitators.SIZED, key: string) => {
  const sized = Agitators.SIZED[name];
  const spec = sized.draw();
  const placed = Node.Custom.placeInFrame({ spec, frame: sized.frame });
  if (placed == null) throw new Error(`expected ${name} to draw in its frame`);
  const { frame, inset } = placed;
  const handle = spec.handles.find((h) => h.key === key);
  if (handle == null) throw new Error(`expected a handle keyed ${key}`);
  const [w, h] = [
    frame.width - inset.left - inset.right,
    frame.height - inset.top - inset.bottom,
  ];
  return {
    x: inset.left + handle.position.x * w,
    y: inset.top + handle.position.y * h,
    frame,
    inset,
  };
};

describe("Agitators", () => {
  it("should list each agitator in its group, in the order of the board", () => {
    expect(Agitators.GROUP.symbols).toEqual(ORDER);
    expect(Object.keys(Agitators.NAMES)).toEqual(ORDER);
  });

  it("should put the group after the heat exchangers, as the board does", () => {
    const order = Node.GROUPS.map((g) => g.key);
    expect(order.indexOf("agitators")).toBe(order.indexOf("exchangers") + 1);
  });

  it("should leave only the static mixer in the process group", () => {
    expect(Node.GROUPS.find((g) => g.key === "process")?.symbols).toEqual([
      "static_mixer",
    ]);
  });

  it("should name each agitator apart from the symbols of the other groups", () => {
    const own = new Set(Agitators.GROUP.symbols);
    const others = new Set(
      Node.GROUPS.flatMap(({ symbols }) => symbols)
        .filter((s) => !own.has(s))
        .map((s) => Node.builtinName(s)),
    );
    expect(
      Agitators.GROUP.symbols.filter((s) => others.has(Node.builtinName(s))),
    ).toEqual([]);
  });

  it.each([
    ["agitator", "Pitched blade turbine", "Agitator"],
    ["cross_beam_agitator", "Gate agitator", "Gate agitator"],
    ["helical_agitator", "Helical ribbon", "Helical ribbon agitator"],
    ["rotary_mixer", "Inline rotor stator", "Rotor stator mixer"],
    ["two_impeller_agitator", "Two impellers", "Agitator"],
  ] as const)("should name %s for the kind it draws", (key, name, label) => {
    expect(Agitators.NAMES[key]).toEqual({ name, label });
  });

  describe.each(ORDER)("%s", (name) => {
    const spec = specOf(name);

    it("should draw in pixels, with strokes that keep their width", () => {
      expect(spec.scale).toBe(1);
      expect(spec.strokeScaled).toBe(false);
    });

    it("should start and stop with a click, as a pump does", () => {
      expect(spec.states).toEqual([Node.Custom.createFamilyState("pump")]);
      expect(spec.commands.map((c) => [c.key, c.name])).toEqual([
        ["deactivate", "Stop"],
        ["activate", "Start"],
      ]);
      expect(spec.interactions).toEqual([
        { type: "next", key: "click", commands: ["deactivate", "activate"] },
      ]);
    });

    it("should keep every part still until a rate turns it", () => {
      expect(spec.looks.filter((l) => l.motion != null)).toEqual([]);
    });

    it(`should draw in at most ${SHAPES} shapes, with no mask or clip path`, () => {
      const svg = parse(spec);
      expect(
        svg.querySelectorAll("path, circle, ellipse, rect, line, polygon").length,
      ).toBeLessThanOrEqual(SHAPES);
      expect(svg.querySelectorAll("mask, clipPath, [mask], [clip-path]")).toHaveLength(
        0,
      );
    });

    it("should keep each handle inside its drawing", () => {
      for (const { position } of spec.handles) {
        expect(position.x).toBeGreaterThanOrEqual(0);
        expect(position.x).toBeLessThanOrEqual(1);
        expect(position.y).toBeGreaterThanOrEqual(0);
        expect(position.y).toBeLessThanOrEqual(1);
      }
    });
  });

  describe.each(MOUNTED)("%s", (name) => {
    const spec = specOf(name);

    it("should take one handle, its mount, where its pipe meets its flange", () => {
      const side = name === "side_entry_agitator" ? "right" : "bottom";
      expect(spec.handles.map((h) => [h.key, h.orientation])).toEqual([["4", side]]);
    });

    it("should draw its flange in the node color and light a running impeller", () => {
      expect(lookOf(spec, "solid")).toEqual({
        key: "solid",
        part: "solid",
        fill: { type: "node" },
      });
      const lit = spec.looks.filter((l) => l.key !== "solid");
      expect(lit.length).toBeGreaterThan(0);
      for (const look of lit) {
        expect(look.when).toEqual(RUNNING);
        expect(look.fill ?? look.stroke).toEqual(LIT);
      }
    });

    it("should draw its impeller in the gray of a still part", () => {
      const svg = parse(spec);
      const filled = [...svg.querySelectorAll(".pluto-agitator__impeller")];
      const bars = [...svg.querySelectorAll(".pluto-agitator__arms")];
      expect(filled.length + bars.length).toBeGreaterThan(0);
      for (const el of filled) expect(el.getAttribute("fill")).toBe(REST);
      for (const el of bars) expect(el.getAttribute("stroke")).toBe(REST);
    });

    it("should keep its handle where the box it keeps holds it", () => {
      const { x, y, frame } = handleIn(name, "4");
      expect(x / frame.width).toBeCloseTo(HANDLES[name].x, 4);
      expect(y / frame.height).toBeCloseTo(HANDLES[name].y, 4);
    });

    it("should draw its impellers inside its box, with its drive outside it", () => {
      const { inset } = handleIn(name, "4");
      if (name === "side_entry_agitator") {
        expect(inset.left).toBeLessThan(-20);
        for (const side of ["right", "top", "bottom"] as const)
          expect(inset[side]).toBeGreaterThanOrEqual(-0.5);
        return;
      }
      expect(inset.top).toBeLessThan(-25);
      expect(Math.abs(inset.bottom)).toBeLessThan(0.05);
      expect(inset.left).toBeGreaterThanOrEqual(-0.5);
      expect(inset.right).toBeGreaterThanOrEqual(-0.5);
    });

    it("should fit the flange it stands on to the pipe that holds its mount", () => {
      const sized = Agitators.SIZED[name];
      const tubes = new Map(specOf(name).handles.map((h) => [h.key, 20]));
      const ring = (s: schematic.symbol.Spec): string | null =>
        parse(s).querySelector(".pluto--solid")?.getAttribute("d") ?? null;
      // A ring stands 3 px out of each wall, with 0.75 px corners.
      expect(ring(sized.draw())).toMatch(/^M-7\.25 /);
      expect(ring(sized.draw(tubes))).toMatch(/^M-12\.25 /);
      expect(ring(sized.draw(tubes, 2))).toMatch(/^M-7\.25 /);
      expect(sized.draw(tubes)).toBe(sized.draw(tubes));
    });
  });

  describe.each(OLD)("%s", (name, width, height) => {
    it("should keep the box it had before it drew from code, and its handle 4", () => {
      const sized = Agitators.SIZED[name];
      expect(sized.frame.dimensions).toEqual({ width, height });
      expect(specOf(name).handles.map((h) => h.key)).toEqual(["4"]);
    });
  });

  it.each(NEW)("should keep %s in a box the size of the old agitators'", (name) => {
    expect(Agitators.SIZED[name].frame.dimensions).toEqual({
      width: 69.6,
      height: 69.6,
    });
  });

  it.each(FRAMES)("should light the bars of %s while it runs", (name) => {
    expect(lookOf(specOf(name), "arms")).toEqual({
      key: "arms",
      part: "arms",
      when: RUNNING,
      stroke: LIT,
    });
  });

  it("should draw two hubs on the shaft of two impellers", () => {
    const hubs = [
      ...parse(specOf("two_impeller_agitator")).querySelectorAll(
        '.pluto-agitator__impeller[stroke="none"]:not([fill-opacity])',
      ),
    ];
    expect(hubs).toHaveLength(2);
  });

  describe(MIXER, () => {
    const spec = specOf(MIXER);
    const sized = Agitators.SIZED[MIXER];

    it("should keep its handles on its line, inlet on the left", () => {
      expect(spec.handles.map((h) => [h.key, h.orientation])).toEqual([
        ["1", "left"],
        ["2", "right"],
      ]);
      expect(spec.handles[0].position.y).toBeCloseTo(spec.handles[1].position.y, 6);
    });

    it("should keep the box it had, centered on its line", () => {
      expect(sized.frame).toEqual({ dimensions: { width: 40, height: 26.4 } });
      const { y, frame } = handleIn(MIXER, "1");
      expect(y).toBeCloseTo(frame.height / 2, 3);
    });

    it("should look as a pump does, in the color of its state", () => {
      expect(spec.looks).toEqual([
        Node.Custom.STROKE_LOOK,
        Node.Custom.createFillLook(1, "casing"),
        { key: "running", part: "rotor", when: RUNNING, stroke: LIT },
      ]);
    });

    it("should draw its casing for the width of its pipe", () => {
      const tubes = new Map(spec.handles.map((h) => [h.key, 20]));
      const wide = sized.draw(tubes);
      expect(wide.drawing.markup).not.toEqual(spec.drawing.markup);
      const scaled = sized.draw(tubes, 2);
      // At twice the scale, the same stroke leaves 9.25 between wall centers.
      expect(scaled.drawing.markup).toContain(" 4.63");
      expect(scaled.drawing.markup).toContain(" -4.62");
    });
  });
});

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
import { Exchangers } from "@/schematic/node/exchangers";
import { Coil } from "@/schematic/node/vessels/coil";
import { handleOf, parseDrawing, sizedOf, specOf } from "@/schematic/testutil";
import { Tube } from "@/schematic/tube";

type CoilFields = Partial<schematic.SymbolNodeConfig>;

const COIL = Exchangers.DEFINITIONS.immersion_coil;
const coilConfig = (fields: CoilFields): schematic.SymbolNodeConfig =>
  Node.createConfig({
    ...fields,
    variant: "symbol",
    spec: { type: "builtin", name: "immersion_coil" },
  });
const limitsOf = (fields: CoilFields) => COIL.winding!(coilConfig(fields));
const lengthsOf = (fields: CoilFields) => COIL.dimensions!(coilConfig(fields));
const coil = (fields: CoilFields, tubes?: Node.Custom.Tubes, scale = fields.scale) =>
  COIL.draw!(tubes, scale, coilConfig(fields));

describe("Exchangers", () => {
  it.each([
    ["heat_exchanger_m", 4],
    ["heat_exchanger_straight_tube", 4],
    ["heat_exchanger_floating_head", 4],
    ["heat_exchanger_plate", 4],
    ["heat_exchanger_plate_fin", 6],
    ["heat_exchanger_kettle", 5],
    ["heat_exchanger_jacketed", 4],
    ["heat_exchanger_pipe_in_pipe", 4],
    ["heat_exchanger_air_cooled", 2],
    ["heat_exchanger_ambient_vaporizer", 2],
  ] as const)("should fit each opening of %s independently", (name, count) => {
    const part = sizedOf(name);
    const base = specOf(name);
    const keys = base.handles.slice(0, count).map((h) => h.key);
    for (const scale of [0.35, 1, 2]) {
      const tubes = new Map<string, number>(
        keys.map((key, i) => [key, Tube.WIDTHS[i % 4]]),
      );
      const sized = part.draw(tubes, scale);
      for (const key of keys) {
        const changed = new Map(tubes).set(key, tubes.get(key) === 20 ? 6 : 20);
        expect(part.draw(changed, scale).drawing.markup).not.toBe(sized.drawing.markup);
      }
      expect(part.draw(tubes, scale)).toBe(sized);
    }
  });

  it.each([
    "heat_exchanger_plate_fin",
    "heat_exchanger_kettle",
    "heat_exchanger_plate",
  ] as const)("should keep adjacent pipes on %s clear at small scales", (name) => {
    const scale = 0.35;
    const tubes = new Map(specOf(name).handles.map(({ key }) => [key, 20]));
    const spec = sizedOf(name).draw(tubes, scale);
    const { width, height } = Node.Region.measure(spec.drawing.markup)!;
    for (const a of spec.handles)
      for (const b of spec.handles) {
        if (a === b || a.orientation !== b.orientation) continue;
        const gap =
          scale *
          Math.hypot(
            width * (a.position.x - b.position.x),
            height * (a.position.y - b.position.y),
          );
        expect(gap).toBeGreaterThan(20);
      }
  });

  it("should size the two banks of plate fin headers in handle order", () => {
    const widths = [6, 10, 14, 20, 14, 10];
    const scale = 1.5;
    const spec = sizedOf("heat_exchanger_plate_fin").draw(
      new Map(widths.map((width, i) => [String(i + 1), width])),
      scale,
    );
    const wall = parseDrawing(spec).querySelector(
      `.pluto-exchanger__wall[stroke-width="${Tube.WALL}"]`,
    )!;
    const paths = wall.getAttribute("d")!.split("M").slice(1);
    expect(paths).toHaveLength(widths.length);
    // The drawing visits each pair from left to right, top first.
    for (const [i, path] of paths.entries()) {
      const index = Math.floor(i / 2) + (i % 2) * 3;
      const start = parseFloat(path);
      const end = parseFloat(path.split("L").at(-1)!);
      expect(Math.abs(start - end) * scale + Tube.WALL).toBeCloseTo(widths[index], 1);
    }
  });

  it.each(Tube.WIDTHS)("should wind an independent coil with %i px tubing", (width) => {
    const tubeSize = Tube.WIDTHS.indexOf(width) + 1;
    const spec = coil(
      { turns: 2, tubeSize },
      new Map([
        ["1", 6],
        ["2", 20],
      ]),
    );
    const svg = parseDrawing(spec);
    const path = svg.querySelector("path")!;
    expect(path.getAttribute("stroke-width")).toBe(String(width));
    expect(path.getAttribute("d")?.match(/a/g)).toHaveLength(4);
    expect(path.nextElementSibling?.getAttribute("stroke-width")).toBe(
      String(width - 2 * Tube.WALL),
    );
    expect(handleOf(spec, "1").position.x).toBe(0);
    expect(handleOf(spec, "2").position.x).toBe(1);
    expect(spec.drawing.markup).not.toContain("NaN");
  });

  it("should overlap both coil bores across the taper seams", () => {
    const svg = parseDrawing(coil({ scale: 0.5 }));
    const walls = svg.querySelector("path.pluto--solid:not([fill-opacity])")!;
    const starts = (path: Element) =>
      [...path.getAttribute("d")!.matchAll(/M(-?[\d.]+)/g)].map(([, x]) => Number(x));
    const [left, right] = starts(walls);
    const [inlet, outlet] = starts(walls.nextElementSibling!);
    expect((inlet - left) * 0.5).toBeCloseTo(1);
    expect((right - outlet) * 0.5).toBeCloseTo(1);
  });

  it.each([Coil.MIN_SCALE, 0.35, 0.6, 1, 1.5, 2])(
    "should hold the coil ports fixed and separate every turn at scale %d",
    (scale) => {
      const ports = coil({ scale }).handles;
      for (const tubeSize of [1, 2, 3, 4]) {
        const config = { turns: 12, tubeSize, scale };
        const limits = limitsOf(config);
        const spec = coil(
          config,
          new Map([
            ["1", 20],
            ["2", 6],
          ]),
        );
        expect(spec.handles).toEqual(ports);
        const svg = parseDrawing(spec);
        expect(svg.documentElement.getAttribute("viewBox")).toBe("0 0 125 128");
        const path = svg.querySelector("path")!;
        const size = Tube.WIDTHS[limits.tubeSize - 1];
        expect(path.getAttribute("stroke-width")).toBe(String(size));
        const bends = [...path.getAttribute("d")!.matchAll(/a([0-9.]+) /g)];
        expect(bends).toHaveLength(2 * limits.turns);
        for (const bend of bends)
          expect(Number(bend[1]) * 2 * scale).toBeGreaterThanOrEqual(
            size + Tube.WALL - 0.001,
          );
        expect(limits.turns).toBe(limits.maxTurns);
        expect(limits.tubeSize).toBeLessThanOrEqual(limits.maxTubeSize);
      }
    },
  );

  it("should resize the winding between fixed inlets without moving either port", () => {
    const config = { turns: 3, tubeSize: 2, coilDepth: 80, coilSpan: 52 };
    const tubes = new Map([
      ["1", 6],
      ["2", 20],
    ]);
    const spec = coil(config, tubes);
    const full = coil({ turns: 3, tubeSize: 2 }, tubes);
    expect(spec.handles).toEqual(full.handles);
    const [span, depth] = lengthsOf(config);
    expect(span).toMatchObject({
      key: "coilSpan",
      value: 52,
      axis: "x",
      multiplier: 2,
      at: { x: 88.5 },
    });
    expect(span.at.y).toBeCloseTo(57.15);
    expect(depth).toMatchObject({
      key: "coilDepth",
      value: 80,
      axis: "y",
      multiplier: 2,
      at: { x: 62.5, y: 104 },
      min: 69,
      max: 108,
    });
    expect(limitsOf(config)).toMatchObject({
      maxTurns: 3,
      maxTubeSize: 2,
    });
    const path = parseDrawing(spec).querySelector("path")!.getAttribute("d")!;
    expect(path).toContain("L20.25 -40a5.75");
    expect(path).toContain("L-20.25 28.5a5.75");
    expect(path).toContain("H20.25A");
    expect(path.match(/a/g)).toHaveLength(6);
    expect(path).not.toContain("NaN");
  });

  it.each([Coil.MIN_SCALE, 0.35, 0.6, 1, 1.5, 2])(
    "should keep the winding inside its frame and its turns separate at scale %d",
    (scale) => {
      const ports = coil({ scale }).handles;
      for (const tubeSize of [1, 2, 3, 4])
        for (const turns of [1, 4, 12]) {
          const config = { scale, tubeSize, turns, coilDepth: 0.1, coilSpan: 0.1 };
          const [span, depth] = lengthsOf(config);
          const limits = limitsOf(config);
          const size = Tube.WIDTHS[limits.tubeSize - 1];
          expect(span.value).toBe(span.min);
          expect(depth.value).toBe(depth.min);
          expect(span.max).toBeGreaterThanOrEqual(span.min);
          expect(depth.max).toBeGreaterThanOrEqual(depth.min);
          expect(depth.min * scale).toBeCloseTo(2 * limits.turns * (size + Tube.WALL));
          expect(limits.maxTurns).toBe(limits.turns);
          expect(limits.maxTubeSize).toBe(limits.tubeSize);
          const spec = coil(config);
          expect(spec.handles).toEqual(ports);
          expect(spec.drawing.markup).not.toMatch(/NaN|Infinity/);
          const large = { ...config, coilSpan: 10000, coilDepth: 10000 };
          const [wide, deep] = lengthsOf(large);
          expect(wide.value).toBe(span.max);
          expect(deep.value).toBe(depth.max);
        }
    },
  );

  it("should restore saved turns and size when the bath grows back", () => {
    const config = { turns: 6, tubeSize: 2 };
    expect(limitsOf({ ...config, scale: 1 })).toEqual({
      turns: 4,
      maxTurns: 4,
      tubeSize: 2,
      maxTubeSize: 2,
    });
    expect(limitsOf({ ...config, scale: 1.5 })).toMatchObject(config);
    const turnsAt = (scale: number): number => {
      const svg = parseDrawing(coil(config, undefined, scale));
      const path = svg.querySelector("path")!.getAttribute("d")!;
      return [...path.matchAll(/a/g)].length / 2;
    };
    expect(turnsAt(1.5)).toBe(6);
    expect(turnsAt(1)).toBe(4);
    expect(turnsAt(1.5)).toBe(6);
  });

  it.each([
    "heat_exchanger_general",
    "heat_exchanger_m",
    "heat_exchanger_straight_tube",
  ])("should hold the handles of %s in place for a wide pipe", (name) => {
    const { spec, draw } = sizedOf(name);
    expect(draw(new Map([["1", 20]]), 2).handles).toEqual(spec.handles);
  });

  describe.each([
    ["heat_exchanger_spiral", 8, 4],
    ["heat_exchanger_coil", 6, 2],
    ["heat_exchanger_general", 6, 2],
  ] as const)("%s", (name, passage, count) => {
    it.each([0.35, 0.5, 0.8, 1, 2])(
      "should taper each passage to its pipe at scale %d",
      (scale) => {
        const widths = [6, 14, 10, 20];
        const tubes = new Map(widths.map((width, i) => [String(i + 1), width]));
        const spec = sizedOf(name).draw(tubes, scale);
        expect(spec.handles).toEqual(specOf(name).handles);
        const svg = parseDrawing(spec);
        const strokes = svg.querySelectorAll(".pluto-exchanger__wall");
        const size = Math.max(
          ...[...strokes].map((s) => Number(s.getAttribute("stroke-width"))),
        );
        if (scale >= 1) expect(size).toBe(passage);
        const walls = svg.querySelector("path.pluto--solid:not([fill-opacity])");
        const ends = walls?.getAttribute("d")?.split("Z").filter(Boolean) ?? [];
        expect(ends).toHaveLength(count);
        for (const [i, end] of ends.entries()) {
          const points = [...end.matchAll(/[ML](-?[\d.]+) (-?[\d.]+)/g)].map(
            ([, x, y]) => [+x, +y],
          );
          const width = (a: number, b: number): number =>
            scale *
            Math.hypot(points[a][0] - points[b][0], points[a][1] - points[b][1]);
          expect(width(0, 1)).toBeCloseTo(size, 1);
          expect(width(3, 6)).toBeCloseTo(widths[i], 1);
        }
      },
    );
  });

  it.each(["heat_exchanger_general", "heat_exchanger_coil"] as const)(
    "should meet a wide pipe on the shell of a small %s",
    (name) => {
      const scale = 0.35;
      const tubes = new Map([
        ["3", 20],
        ["4", 20],
      ]);
      const spec = sizedOf(name).draw(tubes, scale);
      expect(spec.handles).toEqual(specOf(name).handles);
      const wall = parseDrawing(spec).querySelector(".pluto-exchanger__wall")!;
      const paths = wall
        .getAttribute("d")!
        .split("M")
        .slice(1, 1 + spec.handles.length);
      // Each wall starts at one nozzle and ends at the next.
      const points = paths.flatMap((path) =>
        [path.split("L")[0], path.split("L").at(-1)!].map((s) =>
          s.split(" ").map(Number),
        ),
      );
      for (const side of ["bottom", name === "heat_exchanger_coil" ? "right" : "top"]) {
        const axis = side === "right" ? 0 : 1;
        const end = (side === "top" ? Math.min : Math.max)(
          ...points.map((p) => p[axis]),
        );
        const ends = points.filter((p) => p[axis] === end).map((p) => p[1 - axis]);
        // The bath has a second port on the right, below the shell inlet.
        ends.sort((a, b) => a - b);
        expect((ends[1] - ends[0]) * scale + Tube.WALL).toBeCloseTo(20, 1);
      }
    },
  );
});

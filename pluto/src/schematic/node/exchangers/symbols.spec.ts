// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import type { location } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { COIL_MIN_SCALE } from "@/schematic/assembly/geometry";
import { Node } from "@/schematic/node";
import { Exchangers } from "@/schematic/node/exchangers";
import { Tube } from "@/schematic/tube";

/**
 * OLD are the exchangers that drew before this family, the size of the box each had,
 * in pixels, and each handle it had then, keyed as before, with the side its port
 * leaves now. The tubes of the U tube leave the top and bottom of its head, not its
 * end, as the tubes of Pluto's M exchanger did.
 */
const OLD: Array<
  [
    name: string,
    width: number,
    height: number,
    handles: Array<[string, location.Outer]>,
  ]
> = [
  [
    "heat_exchanger_general",
    52.8,
    52.8,
    [
      ["1", "left"],
      ["2", "right"],
      ["3", "top"],
      ["4", "bottom"],
    ],
  ],
  [
    "heat_exchanger_m",
    52.8,
    52.8,
    [
      ["1", "top"],
      ["2", "bottom"],
      ["3", "top"],
      ["4", "bottom"],
      ["5", "left"],
    ],
  ],
  [
    "heat_exchanger_straight_tube",
    159.2,
    38.4,
    [
      ["1", "top"],
      ["2", "bottom"],
      ["3", "top"],
      ["4", "bottom"],
      ["5", "left"],
      ["6", "right"],
    ],
  ],
];
/** NEW are the exchangers this family adds. */
const NEW = [
  "heat_exchanger_floating_head",
  "heat_exchanger_plate",
  "heat_exchanger_plate_fin",
  "heat_exchanger_spiral",
  "heat_exchanger_kettle",
  "heat_exchanger_coil",
  "immersion_coil",
  "heat_exchanger_jacketed",
  "heat_exchanger_pipe_in_pipe",
  "heat_exchanger_air_cooled",
  "heat_exchanger_ambient_vaporizer",
];
const NAMES = [...OLD.map(([name]) => name), ...NEW];
/** FAN is the air cooler, the one exchanger that runs. */
const FAN = "heat_exchanger_air_cooled";
const STILL = NAMES.filter((name) => name !== FAN);
/** SHAPES is the most shapes that an exchanger draws. */
const SHAPES = 12;

const specOf = (name: string): schematic.symbol.Spec => {
  const spec = Node.BUILTINS.get(name);
  if (spec == null) throw new Error(`expected a spec for ${name}`);
  return spec;
};

const handle = (spec: schematic.symbol.Spec, key: string): schematic.symbol.Handle => {
  const found = spec.handles.find((h) => h.key === key);
  if (found == null) throw new Error(`expected handle ${key}`);
  return found;
};

const lookOf = (spec: schematic.symbol.Spec, key: string): schematic.symbol.Look => {
  const look = spec.looks.find((l) => l.key === key);
  if (look == null) throw new Error(`expected the look ${key}`);
  return look;
};

const parse = (spec: schematic.symbol.Spec): Document =>
  new DOMParser().parseFromString(spec.drawing.markup, "image/svg+xml");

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
    const part = Exchangers.SIZED[name];
    const base = specOf(name);
    expect(part.draw()).toBe(base);
    const keys = base.handles.slice(0, count).map((h) => h.key);
    for (const scale of [0.35, 1, 2]) {
      const tubes = new Map<string, number>(
        keys.map((key, i) => [key, Tube.WIDTHS[i % 4]]),
      );
      const sized = part.draw(tubes, scale);
      expect(sized.drawing.markup).not.toMatch(/NaN|Infinity/);
      expect(sized.states).toEqual(base.states);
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
    const spec = Exchangers.SIZED[name].draw(tubes, scale);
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
    const spec = Exchangers.SIZED.heat_exchanger_plate_fin.draw(
      new Map(widths.map((width, i) => [String(i + 1), width])),
      scale,
    );
    const wall = parse(spec).querySelector(
      `.pluto-exchanger__wall[stroke-width="${Tube.WALL}"]`,
    )!;
    const paths = wall.getAttribute("d")!.split("M").slice(1);
    expect(paths).toHaveLength(widths.length);
    // The drawing visits each pair from left to right, top first.
    paths.forEach((path, i) => {
      const index = Math.floor(i / 2) + (i % 2) * 3;
      const start = parseFloat(path);
      const end = parseFloat(path.split("L").at(-1)!);
      expect(Math.abs(start - end) * scale + Tube.WALL).toBeCloseTo(widths[index], 1);
    });
  });

  it.each(Tube.WIDTHS)("should wind an independent coil with %i px tubing", (width) => {
    const tubeSize = Tube.WIDTHS.indexOf(width) + 1;
    const spec = Exchangers.coil(
      { turns: 2, tubeSize },
      new Map([
        ["1", 6],
        ["2", 20],
      ]),
    );
    const svg = parse(spec);
    const path = svg.querySelector("path")!;
    expect(path.getAttribute("stroke-width")).toBe(String(width));
    expect(path.getAttribute("d")?.match(/a/g)).toHaveLength(4);
    expect(path.nextElementSibling?.getAttribute("stroke-width")).toBe(
      String(width - 2 * Tube.WALL),
    );
    expect(handle(spec, "1").position.x).toBe(0);
    expect(handle(spec, "2").position.x).toBe(1);
    expect(spec.drawing.markup).not.toContain("NaN");
  });

  it("should overlap both coil bores across the taper seams", () => {
    const svg = parse(Exchangers.coil({ scale: 0.5 }));
    const walls = svg.querySelector("path.pluto--solid:not([fill-opacity])")!;
    const starts = (path: Element) =>
      [...path.getAttribute("d")!.matchAll(/M(-?[\d.]+)/g)].map(([, x]) => Number(x));
    const [left, right] = starts(walls);
    const [inlet, outlet] = starts(walls.nextElementSibling!);
    expect((inlet - left) * 0.5).toBeCloseTo(1);
    expect((right - outlet) * 0.5).toBeCloseTo(1);
  });

  it.each([COIL_MIN_SCALE, 0.35, 0.6, 1, 1.5, 2])(
    "should hold the coil ports fixed and separate every turn at scale %d",
    (scale) => {
      const ports = Exchangers.coil({ scale }).handles;
      for (const tubeSize of [1, 2, 3, 4]) {
        const config = { turns: 12, tubeSize, scale };
        const limits = Exchangers.coilLimits(config);
        const spec = Exchangers.coil(
          config,
          new Map([
            ["1", 20],
            ["2", 6],
          ]),
        );
        expect(spec.handles).toEqual(ports);
        const svg = parse(spec);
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
    const spec = Exchangers.coil(config, tubes);
    const full = Exchangers.coil({ turns: 3, tubeSize: 2 }, tubes);
    expect(spec.handles).toEqual(full.handles);
    const [span, depth] = Exchangers.coilDimensions(config);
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
    expect(Exchangers.coilLimits(config)).toMatchObject({
      maxTurns: 3,
      maxTubeSize: 2,
    });
    const path = parse(spec).querySelector("path")!.getAttribute("d")!;
    expect(path).toContain("L20.25 -40a5.75");
    expect(path).toContain("L-20.25 28.5a5.75");
    expect(path).toContain("H20.25A");
    expect(path.match(/a/g)).toHaveLength(6);
    expect(path).not.toContain("NaN");
  });

  it.each([COIL_MIN_SCALE, 0.35, 0.6, 1, 1.5, 2])(
    "should keep the winding inside its frame and its turns separate at scale %d",
    (scale) => {
      const ports = Exchangers.coil({ scale }).handles;
      for (const tubeSize of [1, 2, 3, 4])
        for (const turns of [1, 4, 12]) {
          const config = { scale, tubeSize, turns, coilDepth: 0.1, coilSpan: 0.1 };
          const [span, depth] = Exchangers.coilDimensions(config);
          const limits = Exchangers.coilLimits(config);
          const size = Tube.WIDTHS[limits.tubeSize - 1];
          expect(span.value).toBe(span.min);
          expect(depth.value).toBe(depth.min);
          expect(span.max).toBeGreaterThanOrEqual(span.min);
          expect(depth.max).toBeGreaterThanOrEqual(depth.min);
          expect(depth.min * scale).toBeCloseTo(2 * limits.turns * (size + Tube.WALL));
          expect(limits.maxTurns).toBe(limits.turns);
          expect(limits.maxTubeSize).toBe(limits.tubeSize);
          const spec = Exchangers.coil(config);
          expect(spec.handles).toEqual(ports);
          expect(spec.drawing.markup).not.toMatch(/NaN|Infinity/);
          const large = { ...config, coilSpan: 10000, coilDepth: 10000 };
          const [wide, deep] = Exchangers.coilDimensions(large);
          expect(wide.value).toBe(span.max);
          expect(deep.value).toBe(depth.max);
        }
    },
  );

  it("should restore saved turns and size when the bath grows back", () => {
    const config = { turns: 6, tubeSize: 2 };
    expect(Exchangers.coilLimits({ ...config, scale: 1 })).toEqual({
      turns: 4,
      maxTurns: 4,
      tubeSize: 2,
      maxTubeSize: 2,
    });
    expect(Exchangers.coilLimits({ ...config, scale: 1.5 })).toMatchObject(config);
    const turnsAt = (scale: number): number => {
      const svg = parse(Exchangers.coil(config, undefined, scale));
      const path = svg.querySelector("path")!.getAttribute("d")!;
      return [...path.matchAll(/a/g)].length / 2;
    };
    expect(turnsAt(1.5)).toBe(6);
    expect(turnsAt(1)).toBe(4);
    expect(turnsAt(1.5)).toBe(6);
  });

  it("should list each exchanger in its group, in the board's order", () => {
    expect(Node.GROUPS.find((g) => g.key === "exchangers")?.symbols ?? []).toEqual([
      "heat_exchanger_general",
      "heat_exchanger_m",
      "heat_exchanger_straight_tube",
      "heat_exchanger_floating_head",
      "heat_exchanger_plate",
      "heat_exchanger_plate_fin",
      "heat_exchanger_spiral",
      "heat_exchanger_kettle",
      "heat_exchanger_coil",
      "immersion_coil",
      "heat_exchanger_jacketed",
      "heat_exchanger_pipe_in_pipe",
      "heat_exchanger_air_cooled",
      "heat_exchanger_ambient_vaporizer",
      "heater_element",
      "bake_out_heater",
    ]);
    expect(Object.keys(Exchangers.BUILTINS).sort()).toEqual([...NAMES].sort());
    expect(Object.keys(Exchangers.NAMES).sort()).toEqual([...NAMES].sort());
  });

  it("should list each heat exchanger and heater in no other group", () => {
    const others = Node.GROUPS.filter(
      ({ key }) => key !== "exchangers" && key !== "iso_exchangers",
    ).flatMap((g) => g.symbols);
    expect(others.filter((name) => /heat_exchanger|heater/.test(name))).toEqual([]);
  });

  it.each([
    ["heat_exchanger_general", "General", "General heat exchanger"],
    ["heat_exchanger_m", "U tube", "U tube heat exchanger"],
    [
      "heat_exchanger_straight_tube",
      "Fixed tube sheet",
      "Fixed tube sheet heat exchanger",
    ],
  ] as const)("should name %s for the exchanger it draws", (key, name, label) => {
    expect(Exchangers.NAMES[key]).toEqual({ name, label });
  });

  describe.each(NAMES)("%s", (name) => {
    const spec = specOf(name);

    it("should draw its media and the walls that hold them in the node color", () => {
      // The vaporizer's medium fills only its passages, which are strokes.
      if (name !== "heat_exchanger_ambient_vaporizer")
        expect(lookOf(spec, "solid")).toEqual({
          key: "solid",
          part: "solid",
          fill: { type: "node" },
        });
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

    it("should keep every part still", () => {
      expect(spec.looks.filter((l) => l.motion != null)).toEqual([]);
    });

    it(`should draw in at most ${SHAPES} shapes, with no mask or clip path`, () => {
      const svg = parse(spec);
      expect(svg.querySelectorAll("path, circle, rect, line, polygon")).toSatisfy(
        (shapes: NodeListOf<Element>) => shapes.length <= SHAPES,
      );
      expect(svg.querySelectorAll("mask, clipPath, [mask], [clip-path]")).toHaveLength(
        0,
      );
    });
  });

  describe.each(STILL)("%s", (name) => {
    it("should show no state and take no command or click", () => {
      const spec = specOf(name);
      expect(spec.states).toEqual([]);
      expect(spec.commands).toEqual([]);
      expect(spec.interactions).toEqual([]);
    });
  });

  describe(FAN, () => {
    const spec = specOf(FAN);

    it("should start and stop its fan as a pump does", () => {
      expect(spec.states.map((s) => s.key)).toEqual(["active"]);
      expect(spec.commands.map((c) => c.name)).toEqual(["Stop", "Start"]);
      expect(spec.interactions).toEqual([
        { type: "next", key: "click", commands: ["deactivate", "activate"] },
      ]);
    });

    it("should light its fan's blades while it runs", () => {
      expect(lookOf(spec, "rotor")).toEqual({
        key: "rotor",
        part: "rotor",
        when: { type: "equals", state: "active", values: [1] },
        stroke: { type: "color", value: { type: "fixed", value: expect.anything() } },
      });
      expect(spec.parts).toContainEqual({
        key: "rotor",
        name: "Rotor",
        selectors: [".pluto-exchanger__rotor"],
      });
    });
  });

  describe.each(OLD)("%s", (name, width, height, handles) => {
    const spec = specOf(name);
    const sized = Exchangers.SIZED[name as keyof typeof Exchangers.SIZED];

    it("should keep the key of each handle it had", () => {
      expect(spec.handles.map(({ key, orientation }) => [key, orientation])).toEqual(
        handles,
      );
    });

    it("should keep the box it had before it drew from code", () => {
      expect(sized.frame).toEqual({ dimensions: { width, height } });
      expect(sized.draw()).toBe(spec);
      const resized = sized.draw(new Map([["1", 20]]), 2);
      expect(resized.handles).toEqual(spec.handles);
      expect(resized).not.toBe(spec);
    });

    it("should keep its center where the middle of its old box was", () => {
      const placed = Node.Custom.placeInFrame({ spec, frame: sized.frame });
      if (placed == null)
        throw new Error("expected the exchanger to draw in its frame");
      const { frame, inset } = placed;
      const drawn = {
        width: frame.width - inset.left - inset.right,
        height: frame.height - inset.top - inset.bottom,
      };
      expect(inset.left + drawn.width / 2).toBeCloseTo(width / 2, 6);
      expect(inset.top + drawn.height / 2).toBeCloseTo(height / 2, 6);
    });
  });

  it.each(NEW)("should draw %s at its own size", (name) => {
    const sized = Exchangers.SIZED[name as keyof typeof Exchangers.SIZED];
    if (sized != null)
      expect(sized.frame.dimensions).toEqual(
        Node.Region.measure(specOf(name).drawing.markup),
      );
    else expect(Node.frameOf(name)).toBeUndefined();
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
        const spec = Exchangers.SIZED[name].draw(tubes, scale);
        expect(spec.handles).toEqual(specOf(name).handles);
        const svg = parse(spec);
        const strokes = svg.querySelectorAll(".pluto-exchanger__wall");
        const size = Math.max(
          ...[...strokes].map((s) => Number(s.getAttribute("stroke-width"))),
        );
        if (scale >= 1) expect(size).toBe(passage);
        const walls = svg.querySelector("path.pluto--solid:not([fill-opacity])");
        const ends = walls?.getAttribute("d")?.split("Z").filter(Boolean) ?? [];
        expect(ends).toHaveLength(count);
        ends.forEach((end, i) => {
          const points = [...end.matchAll(/[ML](-?[\d.]+) (-?[\d.]+)/g)].map(
            ([, x, y]) => [+x, +y],
          );
          const width = (a: number, b: number): number =>
            scale *
            Math.hypot(points[a][0] - points[b][0], points[a][1] - points[b][1]);
          expect(width(0, 1)).toBeCloseTo(size, 1);
          expect(width(3, 6)).toBeCloseTo(widths[i], 1);
        });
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
      const spec = Exchangers.SIZED[name].draw(tubes, scale);
      expect(spec.handles).toEqual(specOf(name).handles);
      const wall = parse(spec).querySelector(".pluto-exchanger__wall")!;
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

  it("should join both center legs to the spiral at the winding width", () => {
    const svg = parse(specOf("heat_exchanger_spiral"));
    const walls = svg.querySelectorAll('.pluto-exchanger__wall[stroke-width="8"]');
    expect(walls).toHaveLength(2);
    const [winding, cover] = [...walls].map((wall) => wall.getAttribute("d") ?? "");
    expect(winding).toContain("L9 0L");
    expect(winding).toContain("L-9 0L");
    expect(cover).toContain("V0M-9 0V");
  });

  describe("heat_exchanger_m", () => {
    const spec = specOf("heat_exchanger_m");

    it("should take the tube side in on the right, as Pluto's M exchanger did", () => {
      expect(handle(spec, "1").position.x).toBeGreaterThan(0.5);
      expect(handle(spec, "2").position.x).toBe(handle(spec, "1").position.x);
      expect(handle(spec, "1").position.y).toBe(0);
      expect(handle(spec, "2").position.y).toBe(1);
    });

    it("should put handle 5 at the apex of the shell's far end", () => {
      expect(handle(spec, "5").position).toEqual({ x: 0, y: 0.5 });
    });
  });

  describe("heat_exchanger_straight_tube", () => {
    const spec = specOf("heat_exchanger_straight_tube");

    it("should put 1 on the front head, 4 on the rear one, and 2 and 3 between", () => {
      const xs = ["1", "2", "3", "4"].map((key) => handle(spec, key).position.x);
      expect(xs).toEqual([...xs].sort((a, b) => a - b));
      expect(xs[0]).toBeLessThan(0.25);
      expect(xs[3]).toBeGreaterThan(0.75);
    });

    it("should put 5 and 6 at the apex of each head, on its axis", () => {
      expect(handle(spec, "5").position).toEqual({ x: 0, y: 0.5 });
      expect(handle(spec, "6").position).toEqual({ x: 1, y: 0.5 });
    });
  });

  describe("heat_exchanger_plate", () => {
    const spec = specOf("heat_exchanger_plate");

    it("should take all four ports on the frame plate, from the left", () => {
      const ports = spec.handles.map(({ key, orientation, position }) => ({
        key,
        orientation,
        x: position.x,
      }));
      expect(ports.map(({ key }) => key)).toEqual(["1", "2", "3", "4"]);
      expect(new Set(ports.map(({ x }) => x)).size).toBe(1);
      expect(ports.every(({ orientation }) => orientation === "left")).toBe(true);
    });

    it("should center a flange pair on each port", () => {
      const { markup } = spec.drawing;
      const grounds = parse(spec).querySelectorAll('path[fill="var(--pluto-gray-l0)"]');
      const seams = grounds[grounds.length - 1].getAttribute("d") ?? "";
      const height = Number(/viewBox="0 0 [\d.]+ ([\d.]+)"/.exec(markup)?.[1]);
      const shift = Number(/translate\([\d.]+ ([\d.]+)\)/.exec(markup)?.[1]);
      const tops = [...seams.matchAll(/M-?[\d.]+ (-?[\d.]+)/g)].map(([, y]) => +y);
      const ports = spec.handles.map((h) => h.position.y * height - shift);
      expect(tops).toHaveLength(4);
      // Each seam stands 3 pixels out of each wall of its pipe, which is 10 wide.
      tops.forEach((top, i) => expect(ports[i] - top).toBeCloseTo(8, 1));
    });
  });

  it.each([
    ["heat_exchanger_spiral", ["1", "2", "3", "4"]],
    ["heat_exchanger_coil", ["1", "2", "3", "4"]],
    ["heat_exchanger_kettle", ["1", "2", "3", "4", "5"]],
    ["heat_exchanger_plate_fin", ["1", "2", "3", "4", "5", "6"]],
    ["heat_exchanger_ambient_vaporizer", ["1", "2"]],
  ])("should give %s a handle at each of its ports", (name, keys) => {
    expect(specOf(name).handles.map((h) => h.key)).toEqual(keys);
  });
});

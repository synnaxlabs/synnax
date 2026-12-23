// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { render } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Lines } from "@/schematic/edge/common/lines";
import { createSynnaxWrapper } from "@/testutil";

const wrapper = createSynnaxWrapper({ client: null });

const drawOf = (variant: string): "tube" | "jacketed" | "hose" =>
  variant === "jacketed" || variant === "hose" ? variant : "tube";

const line = (
  key: string,
  variant: string,
  points: Array<{ x: number; y: number }>,
): Lines.Line => ({
  key,
  points,
  bridges: [],
  gaps: [],
  variant,
  strokeWidth: 2,
  width: variant === "jacketed" ? Lines.jacketWidth(2) : Lines.tubeWidth(2),
  tubular: true,
  labels: [],
});

describe("Drawing", () => {
  const draw = (lines: Lines.Line[], faded?: Set<string>): SVGElement =>
    render(
      <svg>
        <Lines.Drawing lines={lines} drawOf={drawOf} faded={faded} />
      </svg>,
      { wrapper },
    ).container.querySelector("svg") as SVGElement;

  const widths = (svg: SVGElement): number[] =>
    Array.from(svg.querySelectorAll("path[stroke-width]")).map((el) =>
      Number(el.getAttribute("stroke-width")),
    );

  const radii = (svg: SVGElement): number[] =>
    Array.from(svg.querySelectorAll("circle")).map((el) =>
      Number(el.getAttribute("r")),
    );

  const across = [
    { x: 0, y: 20 },
    { x: 200, y: 20 },
  ];

  it("should draw a pipe as a wall and a core", () => {
    expect(widths(draw([line("a", "pipe", across)]))).toEqual([10, 7]);
  });

  it("should draw a jacketed line as a pipe inside a jacket", () => {
    expect(widths(draw([line("a", "jacketed", across)]))).toEqual([19, 16, 10, 7]);
  });

  it("should fade the wall and the wall mark of only the faded lines", () => {
    const crossed = (key: string): Lines.Line => ({
      ...line(key, "pipe", across),
      wallCrossings: [
        {
          wall: "c",
          mark: "gland",
          at: { x: 100, y: 20 },
          out: { x: 1, y: 0 },
          depth: 2,
          pins: [0],
        },
      ],
    });
    const inksOf = (svg: SVGElement): string[] =>
      [...svg.querySelectorAll("[stroke]")].map(
        (el) => el.getAttribute("stroke") ?? "",
      );
    const isMixed = (ink: string): boolean => ink.startsWith("color-mix(");
    const bright = inksOf(draw([crossed("a")]));
    expect(bright.length).toBeGreaterThan(1);
    expect(bright.some(isMixed)).toBe(false);
    expect(inksOf(draw([crossed("a")], new Set(["a"]))).every(isMixed)).toBe(true);
    expect(inksOf(draw([crossed("a")], new Set(["b"])))).toEqual(bright);
  });

  it("should draw no disc where lines meet", () => {
    const svg = draw([
      line("a", "jacketed", across),
      line("b", "jacketed", [
        { x: 200, y: 20 },
        { x: 200, y: 200 },
      ]),
    ]);
    expect(radii(svg)).toEqual([]);
  });

  const OPEN = { overlap: 0, stop: 0, reach: 0 };
  const shape = { wall: "M0,0L4,0L4,4Z", bore: "M1,1L3,1L3,3Z" };
  const joined = (variant: string, jacket: boolean): Lines.Line => ({
    ...line("a", variant, across),
    joint: { ends: [OPEN, OPEN], shapes: [{ ...shape, jacket }] },
  });
  /** passOf returns the index of the pass that draws the path d: jackets, linings,
   * walls, cores, tints, ribs, then paths. */
  const passOf = (svg: SVGElement, d: string): number =>
    Array.from(svg.querySelectorAll(":scope > g > g")).findIndex(
      (g) => g.querySelector(`path[d="${d}"]`) != null,
    );

  it("should draw a joint's shapes with the walls and cores of its line", () => {
    const svg = draw([joined("pipe", false)]);
    expect(passOf(svg, shape.wall)).toBe(2);
    expect(passOf(svg, shape.bore)).toBe(3);
  });

  it("should draw a jacket's shapes with the jackets and linings", () => {
    const svg = draw([joined("jacketed", true)]);
    expect(passOf(svg, shape.wall)).toBe(0);
    expect(passOf(svg, shape.bore)).toBe(1);
  });

  it("should keep a hose's ribs out of a bend that another line draws", () => {
    const bend = { toward: { x: 0, y: 1 }, radius: 30, share: "none" as const };
    const hose: Lines.Line = {
      ...line("a", "hose", across),
      joint: { ends: [{ ...OPEN, bend }, OPEN], shapes: [] },
    };
    const ribs = draw([hose]).querySelector("path[opacity='0.6']");
    const xs = [...(ribs?.getAttribute("d") ?? "").matchAll(/M([\d.]+),/g)].map((m) =>
      Number(m[1]),
    );
    expect(xs.length).toBeGreaterThan(0);
    expect(Math.min(...xs)).toBeGreaterThanOrEqual(bend.radius);
  });

  it("should keep a hose's ribs out of its own taper", () => {
    const hose: Lines.Line = {
      ...line("a", "hose", across),
      joint: { ends: [{ ...OPEN, reach: 24 }, OPEN], shapes: [] },
    };
    const ribs = draw([hose]).querySelector("path[opacity='0.6']");
    const xs = [...(ribs?.getAttribute("d") ?? "").matchAll(/M([\d.]+),/g)].map((m) =>
      Number(m[1]),
    );
    expect(xs.length).toBeGreaterThan(0);
    expect(Math.min(...xs)).toBeGreaterThanOrEqual(24);
  });

  describe("fittings", () => {
    const fitted = (fittings: Lines.Line["fittings"]): Lines.Line => ({
      ...line("f", "pipe", [
        { x: 10, y: 50 },
        { x: 200, y: 50 },
      ]),
      fittings,
    });

    /** passes returns the passes of a drawing: jackets, linings, walls, cores, tints,
     * ribs, paths, then what draws over every line. */
    const passes = (svg: SVGElement): Element[] =>
      Array.from(svg.querySelectorAll(":scope > g > g"));

    /** span returns the least and greatest x, then y, of the end points of a path of
     * M, L, A, and Z commands. */
    const span = (d: string | null): number[] => {
      const pts = [...(d ?? "").matchAll(/[MLA]([^MLAZ]*)/g)].map(([, args]) =>
        args.trim().split(/\s+/).map(Number).slice(-2),
      );
      const xs = pts.map(([x]) => x);
      const ys = pts.map(([, y]) => y);
      return [Math.min(...xs), Math.max(...xs), Math.min(...ys), Math.max(...ys)];
    };

    it("should draw a flange at the end that meets a flanged part, over every line", () => {
      const svg = draw([fitted([{ look: "flanged", at: 1 }, undefined])]);
      const over = passes(svg).at(-1)!.querySelectorAll("path");
      // The rings in the line's color, then the seam in the ground.
      expect(over).toHaveLength(2);
      expect(over[1].getAttribute("class")).toMatch(/ground/);
      expect(span(over[0].getAttribute("d"))[0]).toBe(11);
      expect(svg.querySelector("[transform]")).toBeNull();
    });

    it("should draw a socket in the walls of the line", () => {
      const svg = draw([fitted([undefined, { look: "socket_weld", at: 1 }])]);
      const walls = passes(svg)[2].querySelectorAll("path:not([stroke])");
      expect(walls).toHaveLength(1);
      expect(span(walls[0].getAttribute("d")).slice(0, 2)).toEqual([193.5, 199]);
      expect(svg.querySelector("[transform]")).toBeNull();
    });

    it("should flare an olet in the walls of the line, where it starts", () => {
      const svg = draw([fitted([{ look: "olet", at: 6 }, undefined])]);
      const olet = passes(svg)[2].querySelector("path:not([stroke-width])");
      expect(span(olet?.getAttribute("d") ?? null)).toEqual([14.5, 20, 42, 58]);
    });

    it("should draw a look at the half width it is given", () => {
      const svg = draw([fitted([{ look: "block", at: 0, half: 8 }, undefined])]);
      const block = passes(svg).at(-1)!.querySelector("path");
      expect(span(block?.getAttribute("d") ?? null)).toEqual([2, 18, 42, 58]);
    });

    it("should draw the color of both ends in one path, then their ground in one", () => {
      const flanged = { look: "flanged" as const, at: 1 };
      const svg = draw([fitted([flanged, flanged])]);
      expect(passes(svg).at(-1)!.querySelectorAll("path")).toHaveLength(2);
    });

    it("should draw nothing where a part joins pipes plainly", () => {
      const svg = draw([
        fitted([
          { look: "plain", at: 1 },
          { look: "plain", at: 1 },
        ]),
      ]);
      expect(passes(svg).at(-1)!.children).toHaveLength(0);
      expect(svg.querySelector("[transform]")).toBeNull();
    });
  });
});

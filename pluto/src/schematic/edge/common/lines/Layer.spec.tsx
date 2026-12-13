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
  const draw = (lines: Lines.Line[]): SVGElement =>
    render(
      <svg>
        <Lines.Drawing lines={lines} drawOf={drawOf} />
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

    it("should draw a flange at the end that meets a flanged part, over every line", () => {
      const svg = draw([fitted([{ look: "flanged", at: 1 }, undefined])]);
      const groups = svg.querySelectorAll("g[transform]");
      expect(groups).toHaveLength(1);
      expect(groups[0].getAttribute("transform")).toBe("matrix(1 0 0 1 11 50)");
      const passes = Array.from(svg.querySelectorAll(":scope > g > g"));
      expect(passes.indexOf(groups[0].parentElement!)).toBe(passes.length - 1);
    });

    it("should draw a socket in the walls of the line", () => {
      const svg = draw([fitted([undefined, { look: "socket_weld", at: 1 }])]);
      const socket = svg.querySelector("path[transform]");
      expect(socket?.getAttribute("transform")).toBe("matrix(-1 0 0 -1 199 50)");
      const passes = Array.from(svg.querySelectorAll(":scope > g > g"));
      expect(passes.indexOf(socket!.parentElement!)).toBe(2);
    });

    it("should flare an olet in the walls of the line, where it starts", () => {
      const svg = draw([fitted([{ look: "olet", at: 6 }, undefined])]);
      const olet = svg.querySelector("path[transform]");
      expect(olet?.getAttribute("transform")).toBe("matrix(1 0 0 1 16 50)");
      const passes = Array.from(svg.querySelectorAll(":scope > g > g"));
      expect(passes.indexOf(olet!.parentElement!)).toBe(2);
    });

    it("should draw a look at the half width it is given", () => {
      const svg = draw([fitted([{ look: "block", at: 0, half: 8 }, undefined])]);
      const group = svg.querySelector("g[transform]");
      expect(group?.getAttribute("transform")).toBe("matrix(1 0 0 1 10 50)");
      expect(group?.querySelector("path")?.getAttribute("d")).toMatch(/^M-6 -8H6/);
    });

    it("should draw nothing where a part joins pipes plainly", () => {
      const svg = draw([
        fitted([
          { look: "plain", at: 1 },
          { look: "plain", at: 1 },
        ]),
      ]);
      expect(svg.querySelector("[transform]")).toBeNull();
    });
  });
});

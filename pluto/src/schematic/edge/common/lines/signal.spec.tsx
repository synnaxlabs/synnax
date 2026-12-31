// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { xy } from "@synnaxlabs/x";
import { render } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Lines } from "@/schematic/edge/common/lines";
import type { Draw } from "@/schematic/edge/spec";
import { Flow } from "@/schematic/flow";
import { createSynnaxWrapper } from "@/testutil";

const wrapper = createSynnaxWrapper({ client: null });

/** END is the length at each end of a line that holds no glyph. */
const END = 8;

const line = (points: xy.XY[], overrides: Partial<Lines.Line> = {}): Lines.Line => ({
  key: "a",
  points,
  bridges: [],
  gaps: [],
  draw: "pneumatic",
  strokeWidth: 2,
  width: Lines.tubeWidth(2),
  labels: [],
  ...overrides,
});

const ACROSS = [
  { x: 0, y: 0 },
  { x: 400, y: 0 },
];

const drawn = (ln: Lines.Line, draw: Draw): SVGElement =>
  render(
    <svg>
      <Lines.Drawing lines={[{ ...ln, draw }]} />
    </svg>,
    { wrapper },
  ).container.querySelector("svg") as SVGElement;

/** draw returns the group that holds a signal line's strokes. */
const draw = (ln: Lines.Line, draw: Draw): SVGGElement =>
  drawn(ln, draw).querySelector("g[stroke-linecap='round']") as SVGGElement;

/** glyphs returns where each glyph sits and how far it turns. */
const glyphs = (g: SVGGElement): Array<{ x: number; y: number; angle: number }> =>
  Array.from(g.querySelectorAll("g[transform]")).map((el) => {
    const [x, y, angle] = (el.getAttribute("transform")!.match(/-?[\d.]+/g) ?? []).map(
      Number,
    );
    return { x, y, angle };
  });

const LABEL: Lines.Label = {
  text: "Signal",
  look: { size: 10, weight: 400 },
  at: { x: 200, y: -6 },
  angle: 0,
  along: 0.5,
  below: false,
  index: -1,
  group: "a",
  copies: 1,
};

describe("signal lines", () => {
  it("should ink a line with no color, and write its label in the text color", () => {
    const svg = drawn(line(ACROSS, { labels: [LABEL] }), {});
    expect(svg.querySelector("g[stroke-linecap='round']")!.getAttribute("stroke")).toBe(
      "var(--pluto-gray-l9)",
    );
    expect(svg.querySelector("text")!.style.fill).toBe("var(--pluto-gray-l10)");
  });

  it.each(["tube", "hose", "jacketed", "hydraulic", "pneumatic"] as const)(
    "should ink a %s with no color in the default color of a symbol",
    (variant) => {
      const svg = drawn(line(ACROSS), variant);
      expect(svg.querySelector("path[stroke]")!.getAttribute("stroke")).toBe(
        "var(--pluto-gray-l10)",
      );
    },
  );

  it.each(["tube", "hose", "jacketed", "hydraulic", "pneumatic"] as const)(
    "should tint a %s with no color at rest, as an empty tank with no color",
    (variant) => {
      const tint = drawn(line(ACROSS), variant).querySelector(
        `:scope > g > g[opacity="${Flow.TINT.rest}"] > path`,
      );
      expect(tint?.getAttribute("stroke")).toBe("var(--pluto-gray-l10)");
    },
  );

  it("should draw with a pen as wide as a tube wall", () => {
    expect(draw(line(ACROSS), {}).getAttribute("stroke-width")).toBe("1.5");
  });

  it("should draw a vacuum with quiet walls and an empty bore", () => {
    const svg = drawn(line(ACROSS), "vacuum");
    expect(svg.querySelectorAll("path[stroke]")).toHaveLength(1);
    expect(svg.querySelector("path[stroke]")!.getAttribute("stroke")).toBe(
      "var(--pluto-gray-l7)",
    );
  });

  it("should draw power with the width used to place crossings", () => {
    const g = draw(line(ACROSS, { width: 3 }), {
      heavy: true,
    });
    expect(g.getAttribute("stroke-width")).toBe("3");
  });
  it.each(["pneumatic", "hydraulic"] as const)(
    "should extend %s marks beyond a wide tube",
    (variant) => {
      const width = Lines.tubeWidth(4);
      const svg = drawn(line(ACROSS, { width, strokeWidth: 4 }), variant);
      expect(svg.querySelector(`path[stroke-width="${width}"]`)).not.toBeNull();
      const mark = svg.querySelector("g[transform]")!;
      const reach =
        variant === "pneumatic"
          ? Number(mark.querySelector("line")!.getAttribute("y1"))
          : Number(
              mark
                .querySelector("path")!
                .getAttribute("d")!
                .split("V")[1]
                .split("h")[0],
            );
      expect(reach).toBeGreaterThan(width / 2);
    },
  );

  it("should grow its pen with the stroke width", () => {
    const g = draw(line(ACROSS, { strokeWidth: 4 }), {});
    expect(g.getAttribute("stroke-width")).toBe("3");
  });

  it("should spread glyphs evenly along a run, clear of its ends", () => {
    const xs = glyphs(draw(line(ACROSS), "pneumatic")).map(({ x }) => x);
    expect(xs.length).toBe(10);
    const steps = xs.slice(1).map((x, i) => x - xs[i]);
    steps.forEach((s) => expect(s).toBeCloseTo(steps[0]));
    expect(xs[0]).toBeGreaterThan(END);
    expect(xs.at(-1)).toBeLessThan(400 - END);
  });

  it("should keep marks off a taper and the bore at a tee", () => {
    const ln = line(ACROSS, {
      joint: {
        ends: [
          { overlap: 0, stop: 0, reach: 55 },
          { overlap: 0, stop: 45, reach: 0 },
        ],
        shapes: [],
      },
    });
    const xs = glyphs(draw(ln, "pneumatic")).map(({ x }) => x);
    expect(xs[0]).toBeGreaterThan(65);
    expect(xs.at(-1)).toBeLessThan(345);
  });

  it("should draw two slashes per pneumatic glyph", () => {
    const g = draw(line(ACROSS), "pneumatic");
    expect(g.querySelectorAll("g[transform] line").length).toBe(2 * glyphs(g).length);
  });

  it("should keep glyphs clear of a line that passes over", () => {
    const ln = line(ACROSS, {
      gaps: [{ at: { x: 200, y: 0 }, over: 10, direction: { x: 0, y: 1 } }],
    });
    glyphs(draw(ln, { glyph: "cross" })).forEach(({ x }) =>
      expect(Math.abs(x - 200)).toBeGreaterThan(10),
    );
  });

  it("should keep glyphs farther from a line that passes over at a slant", () => {
    const direction = { x: 0.97, y: Math.sqrt(1 - 0.97 ** 2) };
    const ln = line(ACROSS, { gaps: [{ at: { x: 200, y: 0 }, over: 10, direction }] });
    const rest = (10 / 2 + 3) / direction.y;
    glyphs(draw(ln, { glyph: "cross" })).forEach(({ x }) =>
      expect(Math.abs(x - 200)).toBeGreaterThan(rest),
    );
  });

  it.each([
    ["out along the line", { x: 1, y: 0 }, [200 - 1.25, 200 + 25]],
    ["back along the line", { x: -1, y: 0 }, [200 - 25, 200 + 1.25]],
  ])(
    "should keep glyphs clear of the feedthrough of a wall the line leaves %s",
    (_, out, [lo, hi]) => {
      const crossing: Lines.WallCrossing = {
        wall: "c",
        mark: "feedthrough",
        at: { x: 200, y: 0 },
        out,
        depth: 0.75,
        pins: [0],
      };
      const found = glyphs(
        draw(line(ACROSS, { wallCrossings: [crossing] }), {
          glyph: "circle",
        }),
      );
      expect(found.length).toBeGreaterThan(0);
      found.forEach(({ x }) => expect(x < lo || x > hi).toBe(true));
    },
  );

  it("should keep glyphs clear of the line's label", () => {
    glyphs(draw(line(ACROSS, { labels: [LABEL] }), "hydraulic")).forEach(({ x }) =>
      expect(Math.abs(x - 200)).toBeGreaterThan(20),
    );
  });

  it("should turn glyphs with the run they sit on", () => {
    const down = [
      { x: 0, y: 0 },
      { x: 0, y: 200 },
    ];
    const angles = glyphs(draw(line(down), "pneumatic")).map((g) => g.angle);
    expect(angles.length).toBeGreaterThan(0);
    expect(new Set(angles)).toEqual(new Set([90]));
  });

  it("should give a short line one glyph at its center", () => {
    const short = [
      { x: 0, y: 0 },
      { x: 40, y: 0 },
    ];
    expect(glyphs(draw(line(short), { glyph: "circle" }))).toEqual([
      { x: 20, y: 0, angle: 0 },
    ]);
  });

  it("should draw no glyph on a line too short for one", () => {
    const short = [
      { x: 0, y: 0 },
      { x: 20, y: 0 },
    ];
    expect(glyphs(draw(line(short), "pneumatic"))).toEqual([]);
  });

  it("should clear the line around each data circle", () => {
    const g = draw(line(ACROSS), { glyph: "circle" });
    const [clear, circle] = Array.from(g.querySelectorAll("g[transform]")[0].children);
    expect(Number(clear.getAttribute("r"))).toBeGreaterThan(
      Number(circle.getAttribute("r")),
    );
    expect(clear.getAttribute("stroke")).toBe("none");
  });

  describe("dashed", () => {
    const ELL = [
      { x: 0, y: 0 },
      { x: 200, y: 0 },
      { x: 200, y: 100 },
    ];

    it("should draw a faint line under its dashes", () => {
      const paths = draw(line(ELL), { dashed: true }).querySelectorAll("path");
      expect(paths[0].getAttribute("opacity")).toBe("0.3");
    });

    it("should draw each corner solid", () => {
      const paths = Array.from(
        draw(line(ELL), { dashed: true }).querySelectorAll("path"),
      );
      const corner = paths.find((p) => p.getAttribute("d")!.startsWith("M190"))!;
      expect(corner.getAttribute("d")).toBe("M190,0Q200,0 200,10");
      expect(corner.getAttribute("stroke-dasharray")).toBeNull();
    });

    it("should fit a whole number of dashes to each run", () => {
      const runs = Array.from(
        draw(line(ELL), { dashed: true }).querySelectorAll("path[stroke-dasharray]"),
      );
      expect(runs).toHaveLength(2);
      runs.forEach((run) => {
        const [x0, y0, x1, y1] = run
          .getAttribute("d")!
          .match(/-?[\d.]+/g)!
          .map(Number);
        const length = Math.hypot(x1 - x0, y1 - y0);
        const [dash, gap] = run
          .getAttribute("stroke-dasharray")!
          .split(" ")
          .map(Number);
        const periods = length / (dash + gap);
        expect(periods).toBeCloseTo(Math.round(periods));
      });
    });
  });

  it("should rib a hose across its tube", () => {
    const hose = line(ACROSS, {
      width: Lines.tubeWidth(2),
    });
    const ribs = drawn(hose, "hose").querySelector("path[opacity='0.6']")!;
    expect(ribs.getAttribute("d")!.match(/M/g)!.length).toBeGreaterThan(80);
  });
});

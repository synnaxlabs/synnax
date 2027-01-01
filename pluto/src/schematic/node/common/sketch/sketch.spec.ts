// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Flow } from "@/schematic/flow";
import { Custom } from "@/schematic/node/common/custom";
import { Sketch } from "@/schematic/node/common/sketch";

const SQUARE: Sketch.Sketch = {
  shapes: '<path d="M0 0H10" />',
  x0: -4,
  x1: 16,
  y0: -5,
  y1: 5,
  handles: [
    ["1", "left", [-4, 0]],
    ["2", "top", [6, -5]],
  ],
};

describe("Sketch", () => {
  describe("rounded", () => {
    it("should draw square corners at a radius of zero", () => {
      expect(Sketch.rounded(0, 0, 4, 2, 0)).toBe("M-2 -1H2V1H-2Z");
    });

    it("should round each corner at a radius above zero", () => {
      expect(Sketch.rounded(0, 0, 4, 2, 0.5).match(/A0.5 0.5/g)).toHaveLength(4);
    });
  });

  describe("rect", () => {
    it("should draw a rectangle from its top left", () => {
      expect(Sketch.rect(1, 2, 4, 2)).toBe("M1 2H5V4H1Z");
    });

    it("should keep its corners within half of its shorter side", () => {
      expect(Sketch.rect(1, 2, 4, 2, 7)).toBe(Sketch.rounded(3, 3, 4, 2, 1));
    });
  });

  describe("rad", () => {
    it("should convert degrees to radians", () => {
      expect(Sketch.rad(180)).toBe(Math.PI);
      expect(Sketch.rad(-90)).toBe(-Math.PI / 2);
    });
  });

  describe("union", () => {
    it("should hold both boxes", () => {
      const a = { x0: 0, x1: 4, y0: -2, y1: 2 };
      const b = { x0: -1, x1: 3, y0: 0, y1: 5 };
      expect(Sketch.union(a, b)).toEqual({ x0: -1, x1: 4, y0: -2, y1: 5 });
    });
  });

  describe("marked", () => {
    it("should wrap a body in a group of the class", () => {
      expect(Sketch.marked("on", "<path />")).toBe('<g class="on"><path /></g>');
    });
  });

  describe("tint", () => {
    it("should tint as a pipe at rest does by default", () => {
      const d = "M0 0H1V1Z";
      expect(Sketch.tint(d)).toBe(Sketch.tint(d, Flow.TINT.rest, Custom.SOLID));
    });

    it("should fill at the opacity and mark the medium with the class", () => {
      const tinted = Sketch.tint("M0 0H1V1Z", Sketch.LIQUID, "medium");
      expect(tinted).toContain('class="medium"');
      expect(tinted).toContain('fill-opacity="0.3"');
    });
  });

  describe("inside", () => {
    it("should clear the ground under the medium", () => {
      const d = "M0 0H1V1Z";
      expect(Sketch.inside(d, Sketch.GAS, "medium")).toBe(
        Sketch.fill(d, Sketch.GROUND) + Sketch.tint(d, Sketch.GAS, "medium"),
      );
    });
  });

  describe("bore", () => {
    it("should clear the ground under the medium, both as wide as the bore", () => {
      const [ground, medium] = Sketch.bore("M0 0H9", 6, "wall").split(/(?<=\/>)/);
      expect(ground).toBe(Sketch.stroke("M0 0H9", Sketch.GROUND, 6, { cap: "butt" }));
      expect(medium).toContain('class="wall"');
      expect(medium).toContain('stroke-width="6"');
      expect(medium).toContain(`stroke-opacity="${Flow.TINT.rest}"`);
    });

    it("should take an opacity and a cap", () => {
      const drawn = Sketch.bore("M0 0H9", 6, "wall", Sketch.GAS, "round");
      expect(drawn).toContain('stroke-opacity="0.1"');
      expect(drawn.match(/stroke-linecap="round"/g)).toHaveLength(2);
    });
  });

  describe("surfaceOf", () => {
    it("should fill the share of the body from its floor", () => {
      expect(Sketch.surfaceOf(-10, 30, 0)).toBe(30);
      expect(Sketch.surfaceOf(-10, 30, 0.25)).toBe(20);
      expect(Sketch.surfaceOf(-10, 30, 1)).toBe(-10);
    });
  });

  describe("member", () => {
    it("should draw a bar w wide around the line between its ends", () => {
      expect(Sketch.member(0, 0, 0, 10, 2).d).toBe("M-1 0L-1 10L1 10L1 0Z");
    });

    it("should light its left edge whichever way it runs", () => {
      expect(Sketch.member(0, 0, 0, 10, 2).lit).toBe("M-0.4 0.6L-0.4 9.4");
      expect(Sketch.member(0, 10, 0, 0, 2).lit).toBe("M-0.4 9.4L-0.4 0.6");
    });

    it("should light the top edge of a level bar", () => {
      expect(Sketch.member(0, 0, 10, 0, 2).lit).toBe("M0.6 -0.4L9.4 -0.4");
    });
  });

  describe("paint", () => {
    it("should fill every shape in one path and draw their lit edges in another", () => {
      const markup = Sketch.paint(
        Sketch.STEEL,
        Sketch.plate(0, 0, 10, 4),
        Sketch.plate(0, 10, 10, 4),
      );
      expect(markup.match(/<path/g)).toHaveLength(2);
      expect(markup).toContain(`fill="${Sketch.STEEL.fill}"`);
      expect(markup).toContain(`stroke="${Sketch.STEEL.lit}"`);
    });

    it("should draw no lit edges for steel with no lit color", () => {
      const back: Sketch.Steel = { fill: "black", edge: "gray" };
      expect(
        Sketch.paint(back, Sketch.plate(0, 0, 10, 4)).match(/<path/g),
      ).toHaveLength(1);
    });
  });

  describe("svgOf", () => {
    const box = { x0: -10, x1: 20, y0: -5, y1: 7.00004 };

    it("should put the top left of the box at the origin of the view", () => {
      expect(Sketch.svgOf(box, "<path />")).toBe(
        '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 30 12">' +
          '<g transform="translate(10 5)"><path /></g></svg>',
      );
    });

    it("should scale the shapes, and not the box", () => {
      expect(Sketch.svgOf(box, "<path />", 1.375)).toBe(
        '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 30 12">' +
          '<g transform="translate(10 5) scale(1.375)"><path /></g></svg>',
      );
    });
  });

  describe("shareOf", () => {
    it("should measure a point from the top left of the box", () => {
      const box = { x0: -10, x1: 20, y0: -5, y1: 7 };
      expect(Sketch.shareOf(box, [-10, -5])).toEqual({ x: 0, y: 0 });
      expect(Sketch.shareOf(box, [20, 7])).toEqual({ x: 1, y: 1 });
      const { x, y } = Sketch.shareOf(box, [0, 1]);
      expect(x).toBeCloseTo(1 / 3, 6);
      expect(y).toBe(0.5);
    });
  });

  describe("layout", () => {
    it("should size the drawing to the box of its sketch", () => {
      const { svg, width, height } = Sketch.layout(SQUARE);
      expect(svg).toContain('viewBox="0 0 20 10"');
      expect(svg).toContain('transform="translate(4 5)"');
      expect({ width, height }).toEqual({ width: 20, height: 10 });
    });

    it("should place each handle as a share of the box", () => {
      expect(Sketch.layout(SQUARE).handles).toEqual([
        { key: "1", position: { x: 0, y: 0.5 }, orientation: "left" },
        { key: "2", position: { x: 0.5, y: 0 }, orientation: "top" },
      ]);
    });
  });

  describe("snap", () => {
    it("should keep a handle on the edge of a box that rounds", () => {
      const { x1, handles } = Sketch.snap({
        ...SQUARE,
        x1: 10.004,
        handles: [["1", "right", [10.004, 0.336]]],
      });
      expect(x1).toBe(10);
      expect(handles).toEqual([["1", "right", [10, 0.34]]]);
    });
  });

  describe("layoutOnLine", () => {
    it("should center the drawing on the point where its pipe meets it", () => {
      const { svg, width, height } = Sketch.layoutOnLine(SQUARE, [], 1);
      expect(svg).toContain('viewBox="0 0 34 12"');
      expect(svg).toContain('transform="translate(17 6)"');
      expect({ width, height }).toEqual({ width: 34, height: 12 });
    });

    it.each([
      ["left", "left", "right"],
      ["right", "right", "left"],
      ["top", "bottom", "top"],
      ["bottom", "top", "bottom"],
    ] as const)(
      "should turn the empty side of a line part facing %s with its drawing",
      (orientation, side, flipped) => {
        const spec = Sketch.createBuiltin(Sketch.layoutOnLine(SQUARE, [], 1), {});
        for (const scale of [0.5, 1, 2])
          for (const mirrored of [false, true]) {
            const placement = Custom.bodyInFrame({
              spec,
              orientation,
              scale,
              mirrored,
            });
            expect(placement?.inset).toEqual({
              top: 0,
              right: 0,
              bottom: 0,
              left: 0,
              [mirrored ? flipped : side]: 12 * scale,
            });
          }
      },
    );

    it("should place a handle on the middle of each side its ports name", () => {
      expect(
        Sketch.layoutOnLine(SQUARE, [
          ["1", "left"],
          ["2", "bottom"],
        ]).handles,
      ).toEqual([
        { key: "1", position: { x: 0, y: 0.5 }, orientation: "left" },
        { key: "2", position: { x: 0.5, y: 1 }, orientation: "bottom" },
      ]);
    });
  });

  describe("curve", () => {
    it("should run straight through two points", () => {
      expect(
        Sketch.curve(
          [
            [0, 0],
            [10, 0],
          ],
          3,
        ),
      ).toBe("M0 0L10 0");
    });

    it("should bend at each inner point on a curve of the radius", () => {
      expect(
        Sketch.curve(
          [
            [0, 0],
            [10, 0],
            [10, 10],
          ],
          3,
        ),
      ).toBe("M0 0L7 0Q10 0 10 3L10 10");
    });

    it("should shrink the curve to half of a short leg on that leg", () => {
      expect(
        Sketch.curve(
          [
            [0, 0],
            [2, 0],
            [2, 10],
          ],
          3,
        ),
      ).toBe("M0 0L1 0Q2 0 2 3L2 10");
    });
  });

  describe("capsulePoints", () => {
    const extent = (pts: Sketch.Point[]): number[] => [
      Math.min(...pts.map(([x]) => x)),
      Math.max(...pts.map(([x]) => x)),
      Math.min(...pts.map(([, y]) => y)),
      Math.max(...pts.map(([, y]) => y)),
    ];

    it("should fill the box of the capsule", () => {
      expect(extent(Sketch.capsulePoints(0, 0, 40, 20)).map(Math.round)).toEqual([
        -20, 20, -10, 10,
      ]);
      expect(extent(Sketch.capsulePoints(0, 0, 20, 40, 5)).map(Math.round)).toEqual([
        -10, 10, -20, 20,
      ]);
    });

    it("should end a capsule that lies down in domes as deep as dome", () => {
      const pts = Sketch.capsulePoints(0, 0, 40, 20, 5);
      // Only the domes reach past the straight sides, 15 out from the middle.
      expect(pts.filter(([x]) => Math.abs(x) > 15 + 1e-9).length).toBeGreaterThan(0);
      expect(pts.filter(([x]) => Math.abs(x) < 15 - 1e-9)).toEqual([]);
    });

    it("should run clockwise", () => {
      const pts = Sketch.capsulePoints(0, 0, 40, 20);
      const area = pts.reduce((sum, [x, y], i) => {
        const [nx, ny] = pts[(i + 1) % pts.length];
        return sum + x * ny - nx * y;
      }, 0);
      expect(area).toBeGreaterThan(0);
    });
  });

  describe("arcPoints", () => {
    it("should place count points on the ellipse from a0 to a1", () => {
      const pts = Sketch.arcPoints([10, 0], 4, 2, 0, Math.PI, 3);
      expect(pts).toHaveLength(3);
      for (const [i, [x, y]] of [
        [14, 0],
        [10, 2],
        [6, 0],
      ].entries()) {
        expect(pts[i][0]).toBeCloseTo(x, 9);
        expect(pts[i][1]).toBeCloseTo(y, 9);
      }
    });
  });

  describe("head", () => {
    const READING = "pluto-test__reading";

    it("should stand the housing 11.5 above the top of the neck", () => {
      const markup = Sketch.head(3, -10, READING);
      expect(markup).toContain('<circle cx="3" cy="-21.5" r="7.5"');
      expect(markup).toContain('<circle cx="3" cy="-21.5" r="4.8"');
      expect(Sketch.HEAD).toBe(19.5);
    });

    it("should mark the bar of its display with the reading class", () => {
      const markup = Sketch.head(0, 0, READING);
      expect(markup.match(new RegExp(READING, "g"))).toHaveLength(1);
      expect(markup).toContain('stroke="var(--pluto-gray-l7)"');
    });

    it("should draw its neck, housing, lit rim, window, track, and bar", () => {
      expect(Sketch.head(0, 0, READING).match(/<(path|circle)/g)).toHaveLength(6);
    });
  });

  describe("display", () => {
    it("should draw a quiet track and the bar along d", () => {
      const markup = Sketch.display("M0 0H10", 1.6, "pluto-test__reading");
      expect(markup.match(/d="M0 0H10"/g)).toHaveLength(2);
      expect(markup).toContain('class="pluto-test__reading"');
      expect(markup).toContain('stroke="var(--pluto-symbol-display)"');
    });
  });

  describe("boxPoints", () => {
    it("should round each corner of the box at the radius", () => {
      const pts = Sketch.boxPoints(0, 0, 20, 10, 2);
      expect(pts).toHaveLength(32);
      expect(pts[0][0]).toBeCloseTo(8, 9);
      expect(pts[0][1]).toBeCloseTo(-5, 9);
      expect(pts[7][0]).toBeCloseTo(10, 9);
      expect(pts[7][1]).toBeCloseTo(-3, 9);
    });
  });

  describe("open", () => {
    const BOX = Sketch.boxPoints(0, 0, 40, 40, 2);

    it("should keep a closed outline with no openings", () => {
      const opened = Sketch.open(BOX, []);
      expect(opened.walls).toBe(opened.outline);
      expect(opened.walls.endsWith("Z")).toBe(true);
      expect(opened.ports).toEqual([]);
      expect(opened.points).toBe(BOX);
    });

    it("should place the port of an opening past the fillets, on its axis", () => {
      const { ports } = Sketch.open(BOX, [{ side: "top", at: 4 }]);
      expect(ports).toEqual([[4, -20 - Sketch.FILLET]]);
    });

    it("should turn the outline into the pipe through the opening's fillet", () => {
      const at = (fillet?: number): number[] =>
        Sketch.open(BOX, [{ side: "top", at: 0, fillet }]).ports[0];
      expect(at(Sketch.VESSEL_FILLET)).toEqual([0, -20 - Sketch.VESSEL_FILLET]);
      const { walls } = Sketch.open(BOX, [
        { side: "top", at: 0, fillet: Sketch.VESSEL_FILLET },
      ]);
      // The pipe wall curves into the outline, which it meets VESSEL_FILLET along.
      expect(walls.startsWith("M4.25 -25L4.25 -25Q4.25 -20 9.25 -20")).toBe(true);
      expect(at()).toEqual([0, -20 - Sketch.FILLET]);
    });

    it("should run the walls of an opening out to its reach", () => {
      const { ports, walls } = Sketch.open(BOX, [{ side: "right", at: 0, reach: 9 }]);
      expect(ports).toEqual([[29, 0]]);
      // The walls leave the port on one pipe wall, go around, and come back on the
      // other.
      expect(walls.startsWith("M29 4.25L")).toBe(true);
      expect(walls.endsWith("L29 -4.25")).toBe(true);
    });

    it("should follow the opened outline with its points, across each port", () => {
      const { points, ports } = Sketch.open(BOX, [
        { side: "top", at: 0, size: 10 },
        { side: "bottom", at: 0, size: 6 },
      ]);
      const [top, bottom] = ports;
      expect(Math.min(...points.map(([, y]) => y))).toBeCloseTo(top[1], 9);
      expect(Math.max(...points.map(([, y]) => y))).toBeCloseTo(bottom[1], 9);
      const atTop = points.filter(([, y]) => Math.abs(y - top[1]) < 1e-9);
      expect([...new Set(atTop.map(([x]) => x))].sort((a, b) => a - b)).toEqual([
        -4.25, 4.25,
      ]);
    });

    it("should throw for an opening with no wall on its side", () => {
      expect(() => Sketch.open(BOX, [{ side: "top", at: 50 }])).toThrow(
        "no wall on the top side",
      );
    });
  });

  describe("reachTo", () => {
    const SQUARE: Sketch.Point[] = [
      [-5, -5],
      [5, -5],
      [5, 5],
      [-5, 5],
    ];

    it("should reach from the outline to a line past it, out of each side", () => {
      expect(Sketch.reachTo(SQUARE, { side: "bottom", at: 0, size: 4 }, 12)).toBe(7);
      expect(Sketch.reachTo(SQUARE, { side: "top", at: 0, size: 4 }, -12)).toBe(7);
      expect(Sketch.reachTo(SQUARE, { side: "left", at: 0, size: 4 }, -8)).toBe(3);
    });

    it("should place the port of an opening that reaches it on the line", () => {
      const opening: Sketch.Opening = { side: "right", at: 0, size: 4 };
      const reach = Sketch.reachTo(SQUARE, opening, 9);
      expect(Sketch.open(SQUARE, [{ ...opening, reach }]).ports).toEqual([[9, 0]]);
    });
  });

  describe("cut", () => {
    const SQUARE: Sketch.Point[] = [
      [0, 0],
      [10, 0],
      [10, 10],
      [0, 10],
    ];

    it("should keep the part of an outline at or past a line across it", () => {
      expect(Sketch.cut(SQUARE, "y", 4)).toEqual([
        [10, 4],
        [10, 10],
        [0, 10],
        [0, 4],
      ]);
    });

    it("should keep the part at or before the line on the other side", () => {
      expect(Sketch.cut(SQUARE, "x", 6, -1)).toEqual([
        [0, 0],
        [6, 0],
        [6, 10],
        [0, 10],
      ]);
    });

    it("should keep all of an outline on the kept side, and none past it", () => {
      expect(Sketch.cut(SQUARE, "y", -1)).toEqual(SQUARE);
      expect(Sketch.cut(SQUARE, "y", 11)).toEqual([]);
    });
  });

  describe("chord", () => {
    it("should draw the line across an outline at a height", () => {
      const circle = Sketch.arcPoints([0, 0], 10, 10, -Math.PI, Math.PI, 361);
      expect(Sketch.chord(circle, 0)).toBe("M-10 0H10");
      expect(Sketch.chord(Sketch.boxPoints(0, 0, 20, 10, 0), 2)).toBe("M-10 2H10");
    });
  });

  describe("createBuiltin", () => {
    it("should draw a built-in at one pixel to each unit of its sketch", () => {
      const spec = Sketch.createBuiltin(Sketch.layout(SQUARE), {});
      expect(spec.scale).toBe(1);
      expect(spec.strokeScaled).toBe(false);
      expect(spec.handles).toEqual(Sketch.layout(SQUARE).handles);
    });
  });
});

describe("Sketch.clearance", () => {
  it("should leave a wall between adjacent pipes, ignoring empty ports", () => {
    const ports: Sketch.Handle[] = [
      ["1", "right", [0, 0]],
      ["2", "right", [0, 40]],
    ];
    expect(Sketch.clearance(ports, [20, 20], 0.5)).toBe(21.5 / 40);
    expect(Sketch.clearance(ports, [20, undefined], 0.5)).toBe(0.5);
  });

  it("should keep both perpendicular mouths clear around a corner", () => {
    const ports: Sketch.Handle[] = [
      ["1", "left", [-19, 0]],
      ["2", "top", [-8, -18]],
    ];
    expect(Sketch.clearance(ports, [20, 20], 0.5)).toBe(11.5 / 18);
    expect(Sketch.clearance(ports, [6, 10], 0.5)).toBe(0.5);
  });
});

describe("drawing paths", () => {
  it("keeps the path open or closed and preserves coordinate precision", () => {
    const points: Sketch.Point[] = [
      [1.236, -0.005],
      [2.5, 2],
    ];
    expect(Sketch.polyline(points)).toBe("M1.24 0L2.5 2");
    expect(Sketch.polygon(points)).toBe("M1.24 0L2.5 2Z");
    expect(Sketch.polyline([])).toBe("");
    expect(Sketch.polygon([])).toBe("MZ");
    expect(Sketch.dot(2, 4, 0.5)).toBe(
      "M1.5 4A0.5 0.5 0 1 0 2.5 4A0.5 0.5 0 1 0 1.5 4Z",
    );
  });
  it("clamps a fitting corner to the smaller half dimension", () => {
    expect(Sketch.box(1, 5, 2, 4, 7)).toBe(Sketch.rounded(3, 3, 4, 2, 1));
    expect(Sketch.box(1, 5, 2, 4)).toBe("M1 2H5V4H1Z");
  });
});

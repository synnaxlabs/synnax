// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, type location, scale, xy } from "@synnaxlabs/x";
import { afterEach, describe, expect, it, vi } from "vitest";

import { axis } from "@/vis/axis";
import { canvasTest } from "@/vis/render/testutil";

const LOCATIONS: location.Outer[] = ["bottom", "top", "left", "right"];

const POSITION = xy.construct(20, 400);

// The space in pixels between tick labels and the outer edge of their axis.
const EDGE_PADDING = 6;

const PROPS: axis.AxisProps = {
  plot: box.construct({ x: 0, y: 0 }, { width: 300, height: 200 }),
  // Reaches 20 past the axis on each side.
  container: box.construct({ x: 0, y: 0 }, { width: 340, height: 450 }),
  position: POSITION,
  size: 30,
  decimalToDataScale: scale.Transform.scale<number>(0, 1).scale(0, 100),
};

// frame lays out and draws one frame of canvas.
const frame = (canvas: axis.Axis, props: axis.AxisProps): axis.Layout => {
  const layout = canvas.layout(props);
  canvas.draw(layout);
  return layout;
};

const state = (loc: location.Outer) =>
  axis.axisStateZ.parse({
    color: "#000000",
    gridColor: "#333333",
    font: "12px sans-serif",
    location: loc,
  });

// Two segments of 0 to 50 and 1000 to 1050 that meet at the middle of the axis.
const SEGMENTS = [
  {
    position: { lower: -Infinity, upper: 0.5 },
    decimalToDataScale: scale.Transform.scale<number>(0, 0.5).scale(0, 50),
  },
  {
    position: { lower: 0.5, upper: Infinity },
    decimalToDataScale: scale.Transform.scale<number>(0.5, 1).scale(1000, 1050),
  },
];

describe("axis/canvas", () => {
  describe("ambient canvas text state", () => {
    afterEach(() => {
      vi.unstubAllGlobals();
    });

    // The text alignment and baseline that another element can leave on a shared
    // canvas.
    const glyphsAfter = (
      loc: location.Outer,
      align: CanvasTextAlign,
      baseline: CanvasTextBaseline = "alphabetic",
    ): xy.XY[] => {
      const surface = canvasTest.atlasSurface();
      const canvas = axis.newCanvas(loc, surface.context, state(loc));
      surface.canvas.textAlign = align;
      surface.canvas.textBaseline = baseline;
      surface.clear();
      frame(canvas, PROPS);
      return surface.glyphs();
    };

    LOCATIONS.forEach((loc) =>
      it(`should place ${loc} tick labels the same after a centered text draw`, () => {
        const pinned = glyphsAfter(loc, "start");
        expect(pinned.length).toBeGreaterThan(0);
        expect(glyphsAfter(loc, "center", "middle")).toEqual(pinned);
        expect(glyphsAfter(loc, "right", "top")).toEqual(pinned);
      }),
    );

    (["left", "right"] as const).forEach((loc) =>
      it(`should keep ${loc} end tick labels inside the axis`, () => {
        const ys = glyphsAfter(loc, "start").map(({ y }) => y);
        const top = PROPS.position.y;
        expect(Math.min(...ys)).toBeGreaterThanOrEqual(top);
        expect(Math.max(...ys)).toBeLessThanOrEqual(top + box.height(PROPS.plot));
      }),
    );

    it("should center a tick label on its tick", () => {
      const [first] = glyphsAfter("bottom", "center", "middle");
      expect(first.x).toBeCloseTo(POSITION.x - canvasTest.ATLAS_ADVANCE / 2);
    });
  });

  describe("size", () => {
    afterEach(() => {
      vi.unstubAllGlobals();
    });

    (["bottom", "top"] as const).forEach((loc) =>
      it(`should keep ${loc} tick labels clear of the outer edge of the axis`, () => {
        const surface = canvasTest.atlasSurface();
        const canvas = axis.newCanvas(loc, surface.context, state(loc));
        const { size } = canvas.layout(PROPS);
        surface.clear();
        frame(canvas, { ...PROPS, size });
        const glyphs = surface.glyphs();
        expect(glyphs.length).toBeGreaterThan(0);
        const inkOffset =
          canvasTest.ATLAS_BASELINE_OFFSET - canvasTest.ATLAS_INK_HEIGHT;
        const [top, bottom] = loc === "top" ? [EDGE_PADDING, 0] : [0, EDGE_PADDING];
        glyphs.forEach(({ y }) => {
          expect(y + inkOffset).toBeGreaterThanOrEqual(POSITION.y + top);
          expect(y + canvasTest.ATLAS_BASELINE_OFFSET).toBeLessThanOrEqual(
            POSITION.y + size - bottom,
          );
        });
      }),
    );
  });

  describe("edges", () => {
    // An axis of one hour that ends at the right edge of its container.
    const HOUR: axis.AxisProps = {
      ...PROPS,
      plot: box.construct({ x: 0, y: 0 }, { width: 600, height: 200 }),
      container: box.construct({ x: 0, y: 0 }, { width: 620, height: 450 }),
      decimalToDataScale: scale.Transform.scale<number>(0, 1).scale(0, 3.6e12),
    };

    interface Label {
      text: string;
      left: number;
      right: number;
    }

    const layoutHour = (
      loc: location.Outer,
      props: axis.AxisProps,
      tickSpacing: number = 140,
    ) => {
      const r = canvasTest.record();
      const canvas = axis.newCanvas(loc, r.context, {
        ...state(loc),
        type: "relative",
        tickSpacing,
      });
      const layout = frame(canvas, props);
      const labels = r.lower2d.calls
        .filter((c) => c.op === "fillText")
        .map(({ args }): Label => {
          const text = args[0] as string;
          const left = args[1] as number;
          return { text, left, right: left + text.length * canvasTest.GLYPH_WIDTH };
        });
      return { layout, labels };
    };

    (["bottom", "top"] as const).forEach((loc) => {
      it(`should move the end label of a ${loc} axis inside its container`, () => {
        const { layout, labels } = layoutHour(loc, HOUR);
        expect(layout.ticks.at(-1)?.position).toEqual(600);
        expect(labels.at(-1)).toMatchObject({ text: "T+1:00:00", right: 620 });
      });

      it(`should move the first label of a ${loc} axis inside its container`, () => {
        const container = box.construct({ x: 20, y: 0 }, { width: 700, height: 450 });
        const { labels } = layoutHour(loc, { ...HOUR, container });
        expect(labels[0]).toMatchObject({ text: "T0", left: 20 });
      });

      it(`should center the end label of a ${loc} axis with room for it`, () => {
        const container = box.construct({ x: 0, y: 0 }, { width: 700, height: 450 });
        const end = layoutHour(loc, { ...HOUR, container }).labels.at(-1);
        if (end == null) throw new Error("the axis drew no label");
        expect(end.text).toEqual("T+1:00:00");
        expect((end.left + end.right) / 2).toEqual(POSITION.x + 600);
      });

      it(`should drop an end label of a ${loc} axis with no room beside it`, () => {
        const { labels } = layoutHour(loc, HOUR, 75);
        expect(labels.at(-1)?.text).toEqual("T+0:50:00");
      });

      it(`should drop the first label of a ${loc} axis with no room beside it`, () => {
        const container = box.construct({ x: 20, y: 0 }, { width: 700, height: 450 });
        const before = scale.Transform.scale<number>(0, 1).scale(-3.6e12, 0);
        const props = { ...HOUR, container, decimalToDataScale: before };
        const { layout, labels } = layoutHour(loc, props, 75);
        expect(layout.ticks[0].position).toEqual(0);
        expect(labels[0].text).toEqual("T-0:50:00");
      });

      it(`should keep the size of a ${loc} axis with no label that fits`, () => {
        const container = box.construct({ x: 20, y: 0 }, { width: 1, height: 450 });
        const { layout, labels } = layoutHour(loc, { ...HOUR, container });
        expect(labels).toEqual([]);
        expect(layout.size).toEqual(layoutHour(loc, HOUR).layout.size);
      });
    });
  });

  describe("breaks", () => {
    const render = (ticks: axis.Tick[]) => {
      const r = canvasTest.record();
      const canvas = new axis.Bottom(r.context, state("bottom"));
      vi.spyOn(canvas.tickFactory, "create").mockReturnValue(ticks);
      frame(canvas, { ...PROPS, segments: SEGMENTS });
      const { calls } = r.lower2d;
      const labels = calls.filter((c) => c.op === "fillText").map((c) => c.args[0]);
      const ends = calls.filter((c) => c.op === "lineTo").map((c) => c.args[0]);
      return { labels, ends, calls };
    };

    it("should draw a faint mark at each open break", () => {
      const r = canvasTest.record();
      const canvas = axis.newCanvas("bottom", r.context, state("bottom"));
      frame(canvas, { ...PROPS, openBreaks: [0.25] });
      const { calls } = r.lower2d;
      const faint = calls.findIndex(
        ({ op, args: [alpha] }) =>
          op === "set:globalAlpha" && typeof alpha === "number" && alpha < 1,
      );
      expect(faint).toBeGreaterThan(-1);
      const end = calls.findIndex((c, i) => i > faint && c.op === "set:globalAlpha");
      const marked = calls
        .slice(faint, end)
        .filter((c) => c.op === "lineTo")
        .map((c) => c.args[0]);
      expect(marked).toEqual([POSITION.x + 74.5, POSITION.x + 80.5]);
    });

    it("should stop the axis line at the mark of each seam", () => {
      const { ends } = render([]);
      expect(ends).toContain(POSITION.x + 150 - axis.BREAK_WIDTH / 2);
      expect(ends).toContain(POSITION.x + 300);
    });

    it("should draw no tick inside the mark of a seam", () => {
      const { labels } = render([{ position: 151, label: "x" }]);
      expect(labels).toEqual([]);
    });

    it("should not draw a label that overlaps a seam", () => {
      const { labels } = render([
        { position: 140, label: "long label" },
        { position: 60, label: "far" },
      ]);
      expect(labels).toEqual(["far"]);
    });

    it("should not draw a label that overlaps an anchor", () => {
      const { labels } = render([
        { position: 30, label: "10:00", anchorLabel: "Nov 17 10:00", segment: 0 },
        { position: 70, label: "10:01", anchorLabel: "Nov 17 10:01", segment: 0 },
        { position: 112, label: "10:02", anchorLabel: "Nov 17 10:02", segment: 0 },
      ]);
      expect(labels).toEqual(["Nov 17 10:00", "10:02"]);
    });

    it("should draw no label past an edge of its container", () => {
      const { labels } = render([
        { position: 5, label: "10:00", anchorLabel: "Nov 17 10:00", segment: 0 },
        { position: 60, label: "10:01", anchorLabel: "Nov 17 10:01", segment: 0 },
        { position: 295, label: "14:33", anchorLabel: "Nov 18 14:33", segment: 1 },
      ]);
      expect(labels).toEqual(["Nov 17 10:01", "14:33"]);
    });

    it("should anchor a segment at its first tick whose anchor label fits", () => {
      const { labels } = render([
        { position: 160, label: "14:30", anchorLabel: "Nov 18 14:30", segment: 1 },
        { position: 220, label: "14:31", anchorLabel: "Nov 18 14:31", segment: 1 },
      ]);
      expect(labels).toEqual(["Nov 18 14:31"]);
    });

    it("should draw no label before the anchor of its segment", () => {
      const { labels } = render([
        { position: 185, label: "14:30", anchorLabel: "Nov 18 14:30 long", segment: 1 },
        { position: 260, label: "14:31", anchorLabel: "Nov 18 14:31", segment: 1 },
      ]);
      expect(labels).toEqual(["Nov 18 14:31"]);
    });

    it("should measure each label in the font of the axis", () => {
      const r = canvasTest.record();
      const fonts: string[] = [];
      const dimensions = r.text.dimensions.bind(r.text);
      vi.spyOn(r.text, "dimensions").mockImplementation((value, font, opts) => {
        fonts.push(font);
        return dimensions(value, font, opts);
      });
      const canvas = new axis.Bottom(r.context, state("bottom"));
      vi.spyOn(canvas.tickFactory, "create").mockReturnValue([
        { position: 40, label: "10:00", anchorLabel: "Nov 17 10:00", segment: 0 },
      ]);
      frame(canvas, { ...PROPS, segments: SEGMENTS });
      expect(fonts.length).toBeGreaterThan(0);
      fonts.forEach((font) => expect(font).toEqual(state("bottom").font));
    });

    it("should draw every label of an axis with no breaks", () => {
      const r = canvasTest.record();
      const canvas = axis.newCanvas("bottom", r.context, state("bottom"));
      frame(canvas, PROPS);
      const labels = r.lower2d.calls.filter((c) => c.op === "fillText");
      expect(labels.length).toBeGreaterThan(0);
    });
  });

  describe("measures", () => {
    // counts returns how many times a frame of canvas measures each label.
    const counts = (
      loc: location.Outer,
      props: axis.AxisProps,
      ticks?: axis.Tick[],
    ): Map<string, number> => {
      const r = canvasTest.record();
      const measured = new Map<string, number>();
      const dimensions = r.text.dimensions.bind(r.text);
      vi.spyOn(r.text, "dimensions").mockImplementation((value, font, opts) => {
        measured.set(value, (measured.get(value) ?? 0) + 1);
        return dimensions(value, font, opts);
      });
      const canvas = axis.newCanvas(loc, r.context, state(loc));
      if (ticks != null)
        vi.spyOn((canvas as axis.Bottom).tickFactory, "create").mockReturnValue(ticks);
      frame(canvas, props);
      return measured;
    };

    LOCATIONS.forEach((loc) =>
      it(`should measure each ${loc} tick label once in a frame`, () => {
        const measured = counts(loc, PROPS);
        expect(measured.size).toBeGreaterThan(0);
        measured.forEach((n) => expect(n).toBe(1));
      }),
    );

    it("should measure each label once on an axis with breaks", () => {
      const measured = counts("bottom", { ...PROPS, segments: SEGMENTS }, [
        { position: 30, label: "10:00", anchorLabel: "Nov 17 10:00", segment: 0 },
        { position: 70, label: "10:01", anchorLabel: "Nov 17 10:01", segment: 0 },
        { position: 220, label: "14:31", anchorLabel: "Nov 18 14:31", segment: 1 },
      ]);
      expect([...measured.keys()]).toContain("Nov 17 10:00");
      expect([...measured.keys()]).toContain("10:01");
      measured.forEach((n) => expect(n).toBe(1));
    });
  });
});

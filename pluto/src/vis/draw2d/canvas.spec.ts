// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type border, box, color, scale, xy } from "@synnaxlabs/x";
import { afterEach, beforeEach, describe, expect, it, type Mock, vi } from "vitest";

import { text } from "@/text/aether";
import { draw2d } from "@/vis/draw2d";

/** The properties the canvas caches, so a repeat set never reaches the context. */
const CACHED_PROPS = [
  "font",
  "fillStyle",
  "strokeStyle",
  "lineWidth",
  "globalAlpha",
  "textAlign",
  "textBaseline",
  "lineCap",
  "lineJoin",
] as const;

const SAMPLE_VALUES: Record<(typeof CACHED_PROPS)[number], [unknown, unknown]> = {
  font: ["10px sans-serif", "12px serif"],
  fillStyle: ["#ff0000", "#00ff00"],
  strokeStyle: ["#0000ff", "#ffff00"],
  lineWidth: [2, 3],
  globalAlpha: [0.5, 0.75],
  textAlign: ["center", "right"],
  textBaseline: ["middle", "top"],
  lineCap: ["round", "square"],
  lineJoin: ["bevel", "round"],
};

interface Write {
  prop: string;
  value: unknown;
}

interface FakeGradient {
  stops: [offset: number, color: string][];
  addColorStop: (offset: number, color: string) => void;
}

/**
 * The slice of the context the canvas touches. Declared as plain properties rather
 * than extending the DOM interface so the spies stay unbound function values.
 */
interface FakeContext {
  writes: Write[];
  writesTo: (prop: string) => unknown[];
  reset: Mock<() => void>;
  scale: Mock<(x: number, y: number) => void>;
  setTransform: Mock<(...args: number[]) => void>;
  translate: Mock<(x: number, y: number) => void>;
  save: Mock<() => void>;
  restore: Mock<() => void>;
  clip: Mock<(path: Path2D) => void>;
  fillRect: Mock<(x: number, y: number, w: number, h: number) => void>;
  clearRect: Mock<(x: number, y: number, w: number, h: number) => void>;
  fillText: Mock<(t: string, x: number, y: number) => void>;
  moveTo: Mock<(x: number, y: number) => void>;
  lineTo: Mock<(x: number, y: number) => void>;
  arc: Mock<(...args: unknown[]) => void>;
  rect: Mock<(x: number, y: number, w: number, h: number) => void>;
  roundRect: Mock<(...args: unknown[]) => void>;
  beginPath: Mock<() => void>;
  closePath: Mock<() => void>;
  fill: Mock<() => void>;
  stroke: Mock<() => void>;
  setLineDash: Mock<(segments: number[]) => void>;
  drawImage: Mock<(image: unknown, ...args: number[]) => void>;
  createLinearGradient: Mock<
    (x0: number, y0: number, x1: number, y1: number) => FakeGradient
  >;
  font: string;
  fillStyle: string | CanvasGradient | CanvasPattern;
  strokeStyle: string | CanvasGradient | CanvasPattern;
  lineWidth: number;
  textAlign: CanvasTextAlign;
  textBaseline: CanvasTextBaseline;
}

const METRICS: TextMetrics = {
  width: 24,
  actualBoundingBoxLeft: 0,
  actualBoundingBoxRight: 24,
  actualBoundingBoxAscent: 8,
  actualBoundingBoxDescent: 2,
  fontBoundingBoxAscent: 10,
  fontBoundingBoxDescent: 3,
  emHeightAscent: 10,
  emHeightDescent: 3,
  alphabeticBaseline: 0,
  hangingBaseline: 8,
  ideographicBaseline: -3,
};

/**
 * Builds a stand-in for a 2D context that records every property write, so a spec can
 * assert that the canvas collapsed a repeat set instead of forwarding it.
 */
const createFakeContext = (): FakeContext => {
  const writes: Write[] = [];
  const saved: Record<string, unknown>[] = [];
  const values: Record<string, unknown> = {
    font: "10px sans-serif",
    fillStyle: "#000000",
    strokeStyle: "#000000",
    lineWidth: 1,
    globalAlpha: 1,
    textAlign: "start",
    textBaseline: "alphabetic",
    lineCap: "butt",
    lineJoin: "miter",
  };
  const ctx = {
    writes,
    writesTo: (prop: string) =>
      writes.filter((w) => w.prop === prop).map((w) => w.value),
    reset: vi.fn(() => {
      values.fillStyle = "#000000";
      values.lineWidth = 1;
      values.font = "10px sans-serif";
    }),
    scale: vi.fn(),
    setTransform: vi.fn(),
    translate: vi.fn(),
    save: vi.fn(() => saved.push({ ...values })),
    restore: vi.fn(() => {
      const state = saved.pop();
      if (state != null) Object.assign(values, state);
    }),
    clip: vi.fn(),
    fillRect: vi.fn(),
    clearRect: vi.fn(),
    fillText: vi.fn(),
    moveTo: vi.fn(),
    lineTo: vi.fn(),
    arc: vi.fn(),
    rect: vi.fn(),
    roundRect: vi.fn(),
    beginPath: vi.fn(),
    closePath: vi.fn(),
    fill: vi.fn(),
    stroke: vi.fn(),
    setLineDash: vi.fn(),
    drawImage: vi.fn(),
    createLinearGradient: vi.fn((): FakeGradient => {
      const stops: FakeGradient["stops"] = [];
      return { stops, addColorStop: (offset, c) => stops.push([offset, c]) };
    }),
  } as unknown as FakeContext;
  Object.keys(values).forEach((prop) =>
    Object.defineProperty(ctx, prop, {
      get: () => values[prop],
      set: (value: unknown) => {
        values[prop] = value;
        writes.push({ prop, value });
      },
    }),
  );
  return ctx;
};

/** A measure context that gives every text {@link METRICS}. */
const createMeasureContext = (
  measure: (t: string) => TextMetrics = () => METRICS,
): text.MeasureContext => ({
  font: "",
  textBaseline: "alphabetic",
  measureText: measure,
});

const create = (
  measure?: (t: string) => TextMetrics,
): [draw2d.Canvas, FakeContext, text.Service] => {
  const fake = createFakeContext();
  const texts = new text.Service(() => createMeasureContext(measure));
  const canvas = new draw2d.Canvas(
    fake as unknown as OffscreenCanvasRenderingContext2D,
    texts,
  );
  return [canvas, fake, texts];
};

describe("Canvas", () => {
  describe("image", () => {
    it("should draw the whole image, stretched to the region", () => {
      const [canvas, fake] = create();
      const image = {} as CanvasImageSource;
      canvas.image(image, box.construct(10, 20, 300, 200));
      expect(fake.drawImage).toHaveBeenCalledExactlyOnceWith(image, 10, 20, 300, 200);
    });
  });

  describe("property caching", () => {
    CACHED_PROPS.forEach((prop) => {
      const [first, second] = SAMPLE_VALUES[prop];
      describe(prop, () => {
        it("should forward the first write to the context", () => {
          const [canvas, fake] = create();
          // @ts-expect-error - indexing the union of cached props
          canvas[prop] = first;
          expect(fake.writesTo(prop)).toEqual([first]);
        });

        it("should not rewrite a value the context already holds", () => {
          const [canvas, fake] = create();
          // @ts-expect-error - indexing the union of cached props
          canvas[prop] = first;
          // @ts-expect-error - indexing the union of cached props
          canvas[prop] = first;
          expect(fake.writesTo(prop)).toEqual([first]);
        });

        it("should forward a write that changes the value", () => {
          const [canvas, fake] = create();
          // @ts-expect-error - indexing the union of cached props
          canvas[prop] = first;
          // @ts-expect-error - indexing the union of cached props
          canvas[prop] = second;
          expect(fake.writesTo(prop)).toEqual([first, second]);
        });

        it("should read back the value that was set", () => {
          const [canvas] = create();
          // @ts-expect-error - indexing the union of cached props
          canvas[prop] = first;
          expect(canvas[prop]).toEqual(first);
        });

        it("should keep the value across a save and its restore", () => {
          const [canvas, fake] = create();
          // @ts-expect-error - indexing the union of cached props
          canvas[prop] = first;
          canvas.save();
          // @ts-expect-error - indexing the union of cached props
          canvas[prop] = first;
          // @ts-expect-error - indexing the union of cached props
          canvas[prop] = second;
          canvas.restore();
          // @ts-expect-error - indexing the union of cached props
          canvas[prop] = first;
          expect(fake.writesTo(prop)).toEqual([first, second]);
          expect(fake[prop as keyof FakeContext]).toEqual(first);
        });
      });
    });

    it("should read through to the context before anything is cached", () => {
      const [canvas] = create();
      expect(canvas.fillStyle).toEqual("#000000");
    });
  });

  describe("save and restore", () => {
    it("should write a value set inside a save again after the restore", () => {
      const [canvas, fake] = create();
      canvas.fillStyle = "#ff0000";
      canvas.save();
      canvas.fillStyle = "#0000ff";
      canvas.restore();
      canvas.fillStyle = "#0000ff";
      expect(fake.writesTo("fillStyle")).toEqual(["#ff0000", "#0000ff", "#0000ff"]);
      expect(fake.fillStyle).toEqual("#0000ff");
    });

    it("should write a value first set inside a save again after the restore", () => {
      const [canvas, fake] = create();
      canvas.save();
      canvas.fillStyle = "#ff0000";
      canvas.restore();
      canvas.fillStyle = "#ff0000";
      expect(fake.writesTo("fillStyle")).toEqual(["#ff0000", "#ff0000"]);
    });

    it("should return to the value of each depth of nested saves", () => {
      const [canvas, fake] = create();
      canvas.font = "10px a";
      canvas.save();
      canvas.font = "11px b";
      canvas.save();
      canvas.font = "12px c";
      canvas.restore();
      canvas.font = "11px b";
      canvas.restore();
      canvas.font = "10px a";
      expect(fake.writesTo("font")).toEqual(["10px a", "11px b", "12px c"]);
      canvas.font = "12px c";
      expect(fake.writesTo("font")).toEqual(["10px a", "11px b", "12px c", "12px c"]);
      expect(fake.font).toEqual("12px c");
    });

    it("should write a value again after a restore that matches no save", () => {
      const [canvas, fake] = create();
      canvas.fillStyle = "#ff0000";
      canvas.restore();
      canvas.fillStyle = "#ff0000";
      expect(fake.writesTo("fillStyle")).toEqual(["#ff0000", "#ff0000"]);
    });

    it("should drop back to no saves on a reset inside nested saves", () => {
      const [canvas, fake] = create();
      canvas.font = "10px a";
      canvas.save();
      canvas.font = "11px b";
      canvas.save();
      canvas.font = "12px c";
      canvas.reset(1);
      expect(canvas.saves).toBe(0);
      canvas.font = "12px c";
      expect(fake.writesTo("font")).toEqual(["10px a", "11px b", "12px c", "12px c"]);
      expect(fake.font).toEqual("12px c");
    });

    it("should start a save after a reset from the reset state", () => {
      const [canvas, fake] = create();
      canvas.save();
      canvas.font = "12px serif";
      canvas.reset(1);
      canvas.save();
      canvas.font = "12px serif";
      expect(fake.writesTo("font")).toEqual(["12px serif", "12px serif"]);
    });
  });

  describe("reset", () => {
    it("should reset the context and scale it to the device pixel ratio", () => {
      const [canvas, fake] = create();
      canvas.reset(2);
      expect(fake.reset).toHaveBeenCalled();
      expect(fake.scale).toHaveBeenCalledWith(2, 2);
    });

    it("should re-apply a value the context held before the reset", () => {
      const [canvas, fake] = create();
      canvas.fillStyle = "#ff0000";
      canvas.reset(1);
      canvas.fillStyle = "#ff0000";
      expect(fake.writesTo("fillStyle")).toEqual(["#ff0000", "#ff0000"]);
      expect(fake.fillStyle).toEqual("#ff0000");
    });

    it("should clear every cached property", () => {
      const [canvas, fake] = create();
      canvas.font = "12px serif";
      canvas.lineWidth = 4;
      canvas.globalAlpha = 0.5;
      canvas.reset(1);
      canvas.font = "12px serif";
      canvas.lineWidth = 4;
      canvas.globalAlpha = 0.5;
      expect(fake.writesTo("font")).toHaveLength(2);
      expect(fake.writesTo("lineWidth")).toHaveLength(2);
      expect(fake.writesTo("globalAlpha")).toHaveLength(2);
    });
  });

  describe("saves", () => {
    it("should count the saves that no restore has matched", () => {
      const [canvas] = create();
      expect(canvas.saves).toBe(0);
      canvas.save();
      canvas.save();
      canvas.restore();
      expect(canvas.saves).toBe(1);
    });

    it("should count no saves after a reset", () => {
      const [canvas] = create();
      canvas.save();
      canvas.reset(1);
      expect(canvas.saves).toBe(0);
    });
  });

  describe("setTransform", () => {
    it("should map the units of the scale to device pixels", () => {
      const [canvas, fake] = create();
      canvas.reset(2);
      canvas.setTransform(scale.XY.magnify(xy.construct(3, 4)).translate(10, 20));
      expect(fake.setTransform).toHaveBeenCalledWith(6, 0, 0, 8, 20, 40);
    });

    it("should replace the transform before it, not compose with it", () => {
      const [canvas, fake] = create();
      canvas.setTransform(scale.XY.magnify(xy.construct(2, 2)));
      canvas.setTransform(scale.XY.magnify(xy.construct(3, 3)));
      expect(fake.setTransform).toHaveBeenLastCalledWith(3, 0, 0, 3, 0, 0);
    });

    it("should leave shapes in the units of the transform", () => {
      const [canvas, fake] = create();
      canvas.setTransform(scale.XY.magnify(xy.construct(2, 2)));
      canvas.fillRect(1, 2, 3, 4);
      canvas.lineWidth = 2;
      expect(fake.fillRect).toHaveBeenCalledWith(1, 2, 3, 4);
      expect(fake.lineWidth).toEqual(2);
    });
  });

  describe("fillText", () => {
    it("should draw text at its position", () => {
      const [canvas, fake] = create();
      canvas.fillText("hello", 1, 2);
      expect(fake.fillText).toHaveBeenCalledWith("hello", 1, 2);
      expect(fake.save).not.toHaveBeenCalled();
    });

    it("should count each text draw", () => {
      const fake = createFakeContext();
      const count = vi.fn();
      const canvas = new draw2d.Canvas(
        fake as unknown as OffscreenCanvasRenderingContext2D,
        new text.Service(() => createMeasureContext()),
        count,
      );
      canvas.fillText("a", 0, 0);
      canvas.fillText("b", 0, 0);
      expect(count).toHaveBeenCalledTimes(2);
    });

    it("should measure text dimensions in the current font", () => {
      const [canvas] = create();
      canvas.font = "12px serif";
      expect(canvas.textDimensions("hello")).toEqual({ width: 24, height: 10 });
    });

    describe("fade", () => {
      const fade = { end: 20, width: 5 };

      const gradientOf = (fake: FakeContext): FakeGradient =>
        fake.createLinearGradient.mock.results[0].value;

      it("should fade text from its fill color to transparent", () => {
        const [canvas, fake] = create();
        canvas.fillStyle = "#ff0000";
        let atFill: unknown;
        fake.fillText.mockImplementation(() => {
          atFill = fake.fillStyle;
        });
        canvas.fillText("hello", 1, 2, { fade });
        expect(fake.translate).toHaveBeenCalledWith(1, 2);
        expect(fake.createLinearGradient).toHaveBeenCalledWith(15, 0, 20, 0);
        expect(gradientOf(fake).stops).toEqual([
          [0, "#ff0000"],
          [1, "#ff000000"],
        ]);
        expect(atFill).toBe(gradientOf(fake));
        expect(fake.fillText).toHaveBeenCalledWith("hello", 0, 0);
      });

      it("should keep the fill color's alpha at the start of the fade", () => {
        const [canvas, fake] = create();
        canvas.fillStyle = "#ff000080";
        canvas.fillText("hello", 1, 2, { fade });
        expect(gradientOf(fake).stops[0]).toEqual([0, "#ff000080"]);
      });

      // The transform scales the fade with the text, so it stays in drawing units.
      it("should fade in drawing units under a transform", () => {
        const [canvas, fake] = create();
        canvas.setTransform(scale.XY.magnify(xy.construct(2, 3)));
        canvas.fillText("hello", 1, 2, { fade });
        expect(fake.createLinearGradient).toHaveBeenCalledWith(15, 0, 20, 0);
      });

      it("should restore the fill style after faded text", () => {
        const [canvas, fake] = create();
        canvas.fillStyle = "#ff0000";
        canvas.fillText("hello", 1, 2, { fade });
        expect(fake.fillStyle).toBe("#ff0000");
      });

      it("should throw when the atlas would draw a fade", () => {
        const [canvas] = create();
        expect(() => canvas.fillText("hello", 1, 2, { useAtlas: true, fade })).toThrow(
          "A text atlas cannot fade text",
        );
      });

      it("should throw when the fill is not a solid color", () => {
        const [canvas] = create();
        canvas.fillStyle = {} as CanvasGradient;
        expect(() => canvas.fillText("hello", 1, 2, { fade })).toThrow(
          "Text can fade only from a solid fill color",
        );
      });

      it("should leave no save open when a fade throws", () => {
        const [canvas, fake] = create();
        canvas.fillStyle = {} as CanvasGradient;
        expect(() => canvas.fillText("hello", 1, 2, { fade })).toThrow();
        expect(fake.save.mock.calls).toHaveLength(fake.restore.mock.calls.length);
      });
    });

    describe("atlas scale", () => {
      class StubCanvas {
        constructor(
          readonly width: number,
          readonly height: number,
        ) {}
        getContext() {
          return {
            font: "",
            textAlign: "left",
            textBaseline: "alphabetic",
            fillStyle: "",
            scale: () => {},
            clearRect: () => {},
            fillText: () => {},
          };
        }
      }
      beforeEach(() => vi.stubGlobal("OffscreenCanvas", StubCanvas));
      afterEach(() => vi.unstubAllGlobals());

      // The width an atlas copy reads for a glyph, which grows with the atlas scale.
      const sourceWidth = (dpr: number, zoom: number): number => {
        const [canvas, fake] = create();
        canvas.reset(dpr);
        canvas.save();
        canvas.setTransform(scale.XY.magnify(xy.construct(zoom, zoom)));
        canvas.fillStyle = "#ffffff";
        canvas.fillText("1", 0, 0, { useAtlas: true });
        canvas.restore();
        return fake.drawImage.mock.calls[0][3];
      };

      it.each([
        [1, 1, 2],
        [2, 1, 2],
        [2, 1.5, 4],
        [2, 2, 4],
        [2, 3, 8],
        [2, 4, 8],
        [1, 3, 4],
        [2, -2, 4],
      ])(
        "should read text at dpr %s and zoom %s from the %sx atlas",
        (dpr, zoom, k) => {
          expect(sourceWidth(dpr, zoom)).toEqual((sourceWidth(1, 1) * k) / 2);
        },
      );

      it("should return to the atlas of the outer transform after a restore", () => {
        const [canvas, fake] = create();
        canvas.reset(1);
        canvas.fillStyle = "#ffffff";
        canvas.save();
        canvas.setTransform(scale.XY.magnify(xy.construct(4, 4)));
        canvas.fillText("1", 0, 0, { useAtlas: true });
        canvas.restore();
        canvas.fillStyle = "#ffffff";
        canvas.fillText("1", 0, 0, { useAtlas: true });
        const [zoomed, outer] = fake.drawImage.mock.calls.map((c) => c[3]);
        expect(zoomed).toEqual(outer * 2);
      });
    });

    describe("atlas fallback", () => {
      let warn: ReturnType<typeof vi.spyOn>;
      beforeEach(() => {
        warn = vi.spyOn(console, "warn").mockImplementation(() => {});
        warn.mockClear();
      });
      afterEach(() => {
        warn.mockRestore();
      });

      it("should draw through the context when the fill style is a gradient", () => {
        const [canvas, fake] = create();
        canvas.fillStyle = {} as CanvasGradient;
        canvas.fillText("hello", 1, 2, { useAtlas: true });
        expect(fake.fillText).toHaveBeenCalled();
        expect(warn).toHaveBeenCalled();
      });

      it("should not warn when the atlas was not requested", () => {
        const [canvas, fake] = create();
        canvas.fillStyle = {} as CanvasGradient;
        canvas.fillText("hello", 1, 2);
        expect(fake.fillText).toHaveBeenCalled();
        expect(warn).not.toHaveBeenCalled();
      });
    });
  });

  describe("text", () => {
    const FONT = "12px serif";
    const RED = color.construct("#ff0000");

    it("should set the font, color, and placement before it draws", () => {
      const [canvas, fake] = create();
      canvas.text({
        text: "50",
        position: xy.construct(10, 20),
        font: FONT,
        color: RED,
        justify: "right",
        align: "bottom",
      });
      expect(fake.font).toEqual(FONT);
      expect(fake.fillStyle).toEqual("#ff0000");
      expect(fake.textAlign).toEqual("right");
      expect(fake.textBaseline).toEqual("bottom");
      expect(fake.fillText).toHaveBeenCalledWith("50", 10, 20);
    });

    describe("centered on a point", () => {
      const center = (canvas: draw2d.Canvas, value: string): void =>
        canvas.text({
          text: value,
          position: xy.construct(10, 20),
          font: FONT,
          color: RED,
          align: "center",
        });

      // Capital letters measure 8 tall, so the baseline sits 4 below the position.
      it("should drop the baseline half the cap height below the position", () => {
        const [canvas, fake] = create();
        center(canvas, "50");
        expect(fake.fillText).toHaveBeenCalledWith("50", 10, 24);
      });

      it("should draw on the alphabetic baseline", () => {
        const [canvas, fake] = create();
        center(canvas, "50");
        expect(fake.textBaseline).toEqual("alphabetic");
      });

      it("should center text with and without descenders on one baseline", () => {
        const [canvas, fake] = create((t) => ({
          ...METRICS,
          actualBoundingBoxDescent: /[gjpqy]/.test(t) ? 3 : 0,
        }));
        center(canvas, "gap");
        center(canvas, "Hat");
        expect(fake.fillText.mock.calls.map(([, , y]) => y)).toEqual([24, 24]);
      });
    });

    describe("fade", () => {
      // Every text measures 24 wide.
      it("should fade text wider than its width at its end", () => {
        const [canvas] = create();
        const fillText = vi.spyOn(canvas, "fillText").mockImplementation(() => {});
        canvas.text({
          text: "wide",
          position: xy.construct(10, 20),
          font: FONT,
          color: RED,
          fade: { width: 12, length: 4 },
        });
        expect(fillText).toHaveBeenCalledWith("wide", 10, 20, {
          fade: { end: 12, width: 4 },
        });
      });

      it("should draw text that fits without a fade", () => {
        const [canvas] = create();
        const fillText = vi.spyOn(canvas, "fillText").mockImplementation(() => {});
        canvas.text({
          text: "wide",
          position: xy.construct(10, 20),
          font: FONT,
          color: RED,
          fade: { width: 30, length: 4 },
        });
        expect(fillText).toHaveBeenCalledWith("wide", 10, 20, { useAtlas: false });
      });
    });
  });

  describe("textBox", () => {
    const FONT = "12px serif";
    const AT = xy.construct(10, 20);

    // Every text measures 24 wide, rises 8 above its baseline, and drops 2 below it.
    it("should hold text on the top baseline by default", () => {
      const [, , texts] = create();
      expect(draw2d.textBox(texts, { text: "50", position: AT, font: FONT })).toEqual(
        box.construct({ x: 10, y: 12 }, { x: 34, y: 22 }),
      );
    });

    it("should hold right-justified text left of its position", () => {
      const [, , texts] = create();
      expect(
        draw2d.textBox(texts, {
          text: "50",
          position: AT,
          font: FONT,
          justify: "right",
        }),
      ).toEqual(box.construct({ x: -14, y: 12 }, { x: 10, y: 22 }));
    });

    it("should hold centered text half the cap height below its position", () => {
      const [, , texts] = create();
      expect(
        draw2d.textBox(texts, {
          text: "50",
          position: AT,
          font: FONT,
          align: "center",
        }),
      ).toEqual(box.construct({ x: 10, y: 16 }, { x: 34, y: 26 }));
    });

    // Each glyph cell is 26 wide and starts a pixel left of its origin. A cell is 14
    // tall, with 10 above the baseline.
    it("should hold the glyph cells of text drawn from an atlas", () => {
      const [, , texts] = create();
      expect(
        draw2d.textBox(texts, { text: "50", position: AT, font: FONT, useAtlas: true }),
      ).toEqual(box.construct({ x: 9, y: 10 }, { x: 59, y: 24 }));
    });

    it("should hold faded text as measured, since a fade draws without the atlas", () => {
      const [, , texts] = create();
      expect(
        draw2d.textBox(texts, {
          text: "50",
          position: AT,
          font: FONT,
          useAtlas: true,
          fade: { width: 12, length: 4 },
        }),
      ).toEqual(box.construct({ x: 10, y: 12 }, { x: 34, y: 22 }));
    });
  });

  describe("scissor", () => {
    beforeEach(() =>
      vi.stubGlobal(
        "Path2D",
        class {
          rect(): void {}
        },
      ),
    );
    afterEach(() => vi.unstubAllGlobals());

    it("should clip inside a save that its destructor restores", () => {
      const [canvas, fake] = create();
      const restore = canvas.scissor(box.construct(0, 0, 10, 10));
      expect(fake.save).toHaveBeenCalledOnce();
      expect(fake.clip).toHaveBeenCalledOnce();
      expect(fake.restore).not.toHaveBeenCalled();
      restore();
      expect(fake.restore).toHaveBeenCalledOnce();
    });
  });

  describe("clipPath", () => {
    const paths: string[] = [];
    beforeEach(() => {
      paths.length = 0;
      vi.stubGlobal(
        "Path2D",
        class {
          constructor(d: string) {
            paths.push(d);
          }
        },
      );
    });
    afterEach(() => vi.unstubAllGlobals());

    it("should clip to the path at its origin inside a save that its destructor restores", () => {
      const [canvas, fake] = create();
      const restore = canvas.clipPath("M0,0H10V10Z", xy.construct(3, 4));
      expect(paths).toEqual(["M0,0H10V10Z"]);
      expect(fake.save).toHaveBeenCalledOnce();
      expect(fake.translate.mock.calls).toEqual([
        [3, 4],
        [-3, -4],
      ]);
      expect(fake.clip).toHaveBeenCalledOnce();
      expect(fake.translate.mock.invocationCallOrder[0]).toBeLessThan(
        fake.clip.mock.invocationCallOrder[0],
      );
      expect(fake.restore).not.toHaveBeenCalled();
      restore();
      expect(fake.restore).toHaveBeenCalledOnce();
    });
  });

  describe("line", () => {
    it("should stroke a path between the two points", () => {
      const [canvas, fake] = create();
      canvas.line({
        stroke: color.construct("#ff0000"),
        lineWidth: 2,
        lineDash: 0,
        start: xy.construct(1, 2),
        end: xy.construct(3, 4),
      });
      expect(fake.beginPath).toHaveBeenCalled();
      expect(fake.moveTo).toHaveBeenCalledWith(1, 2);
      expect(fake.lineTo).toHaveBeenCalledWith(3, 4);
      expect(fake.stroke).toHaveBeenCalled();
    });

    it("should apply the stroke color, width, and dash", () => {
      const [canvas, fake] = create();
      canvas.line({
        stroke: color.construct("#ff0000"),
        lineWidth: 3,
        lineDash: 4,
        start: xy.ZERO,
        end: xy.construct(1, 1),
      });
      expect(fake.strokeStyle).toEqual("#ff0000");
      expect(fake.lineWidth).toEqual(3);
      expect(fake.setLineDash).toHaveBeenCalledWith([4]);
    });
  });

  describe("rule", () => {
    const region = box.construct(0, 0, 100, 50);
    const RULE = { stroke: color.construct("#ff0000"), lineWidth: 1, lineDash: 0 };

    it("should span the region horizontally at the given y", () => {
      const [canvas, fake] = create();
      canvas.rule({ direction: "x", region, position: 10, ...RULE });
      expect(fake.moveTo).toHaveBeenCalledWith(0, 10);
      expect(fake.lineTo).toHaveBeenCalledWith(100, 10);
    });

    it("should span the region vertically at the given x", () => {
      const [canvas, fake] = create();
      canvas.rule({ direction: "y", region, position: 10, ...RULE });
      expect(fake.moveTo).toHaveBeenCalledWith(10, 0);
      expect(fake.lineTo).toHaveBeenCalledWith(10, 50);
    });
  });

  describe("box", () => {
    const REGION = box.construct(xy.construct(1, 2), { width: 10, height: 20 });

    it("should fill a rectangle with the fill color", () => {
      const [canvas, fake] = create();
      canvas.box({ region: REGION, fill: "#ff0000" });
      expect(fake.fillStyle).toEqual("#ff0000");
      expect(fake.rect).toHaveBeenCalledWith(1, 2, 10, 20);
      expect(fake.fill).toHaveBeenCalledOnce();
      expect(fake.stroke).not.toHaveBeenCalled();
    });

    it("should round the corners of a box with a radius", () => {
      const [canvas, fake] = create();
      canvas.box({ region: REGION, fill: "#ff0000", radius: 3 });
      expect(fake.roundRect).toHaveBeenCalledWith(1, 2, 10, 20, 3);
      expect(fake.rect).not.toHaveBeenCalled();
    });

    it("should outline a box one unit wide by default", () => {
      const [canvas, fake] = create();
      canvas.box({ region: REGION, stroke: "#00ff00" });
      expect(fake.strokeStyle).toEqual("#00ff00");
      expect(fake.lineWidth).toEqual(1);
      expect(fake.setLineDash).toHaveBeenCalledWith([]);
      expect(fake.stroke).toHaveBeenCalledOnce();
      expect(fake.fill).not.toHaveBeenCalled();
    });

    it("should start a new path before the outline", () => {
      const [canvas, fake] = create();
      canvas.box({ region: REGION, fill: "#ff0000", stroke: "#00ff00" });
      const [, outlinePath] = fake.beginPath.mock.invocationCallOrder;
      expect(outlinePath).toBeGreaterThan(fake.fill.mock.invocationCallOrder[0]);
      expect(outlinePath).toBeLessThan(fake.stroke.mock.invocationCallOrder[0]);
    });

    it("should outline only the edges it is given", () => {
      const [canvas, fake] = create();
      canvas.box({ region: REGION, stroke: "#00ff00", edges: ["top"] });
      expect(fake.moveTo).toHaveBeenCalledWith(1, 2);
      expect(fake.lineTo).toHaveBeenCalledWith(11, 2);
      expect(fake.stroke).toHaveBeenCalledOnce();
    });
  });

  describe("circle", () => {
    it("should draw a full circle when no angle is given", () => {
      const [canvas, fake] = create();
      canvas.circle({
        fill: color.construct("#ff0000"),
        radius: 5,
        position: xy.construct(10, 20),
      });
      expect(fake.arc).toHaveBeenCalledWith(10, 20, 5, 0, 2 * Math.PI, undefined);
      expect(fake.fill).toHaveBeenCalled();
    });

    it("should honor an explicit angle range", () => {
      const [canvas, fake] = create();
      canvas.circle({
        fill: color.construct("#ff0000"),
        radius: 5,
        position: xy.construct(10, 20),
        angle: { lower: 1, upper: 2 },
      });
      expect(fake.arc).toHaveBeenCalledWith(10, 20, 5, 1, 2, undefined);
    });

    it("should stroke a ring along its middle, as wide as the ring", () => {
      const [canvas, fake] = create();
      canvas.circle({
        stroke: color.construct("#ff0000"),
        radius: { inner: 4, outer: 8 },
        position: xy.construct(10, 20),
      });
      expect(fake.arc).toHaveBeenCalledWith(10, 20, 6, 0, 2 * Math.PI, false);
      expect(fake.lineWidth).toEqual(4);
      expect(fake.stroke).toHaveBeenCalledOnce();
    });
  });
});

describe("scissor radii", () => {
  const radii: unknown[] = [];
  beforeEach(() => {
    radii.length = 0;
    vi.stubGlobal(
      "Path2D",
      class {
        roundRect(...args: unknown[]): void {
          radii.push(args[4]);
        }
      },
    );
  });
  afterEach(() => vi.unstubAllGlobals());

  const scissor = (radius: border.CrudeRadius): unknown => {
    const [canvas] = create();
    canvas.scissor(box.construct(0, 0, 10, 10), xy.ZERO, radius);
    return radii[0];
  };

  it("should order the corners top-left, top-right, bottom-right, bottom-left", () => {
    const radius = {
      topLeft: { x: 1, y: 2 },
      topRight: { x: 3, y: 4 },
      bottomLeft: { x: 5, y: 6 },
      bottomRight: { x: 7, y: 8 },
    };
    expect(scissor(radius)).toEqual([
      radius.topLeft,
      radius.topRight,
      radius.bottomRight,
      radius.bottomLeft,
    ]);
  });

  it("should spread a scalar over every corner", () => {
    expect(scissor(4)).toEqual([
      { x: 4, y: 4 },
      { x: 4, y: 4 },
      { x: 4, y: 4 },
      { x: 4, y: 4 },
    ]);
  });

  it("should widen per-corner numbers into pairs", () => {
    expect(scissor({ topLeft: 1, topRight: 0, bottomRight: 3, bottomLeft: 0 })).toEqual(
      [
        { x: 1, y: 1 },
        { x: 0, y: 0 },
        { x: 3, y: 3 },
        { x: 0, y: 0 },
      ],
    );
  });
});

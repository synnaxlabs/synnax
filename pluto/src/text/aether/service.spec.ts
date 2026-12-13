// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, xy } from "@synnaxlabs/x";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { text } from "@/text/aether";

const FONT = "12px mono";

// Every character is 6 wide. Capitals rise 8 above the baseline, and a "g" drops 3
// below it.
const measure = (t: string): TextMetrics => ({
  width: t.length * 6,
  actualBoundingBoxLeft: 0,
  actualBoundingBoxRight: t.length * 6,
  actualBoundingBoxAscent: 8,
  actualBoundingBoxDescent: t.includes("g") ? 3 : 0,
  fontBoundingBoxAscent: 10,
  fontBoundingBoxDescent: 3,
  emHeightAscent: 10,
  emHeightDescent: 3,
  alphabeticBaseline: 0,
  hangingBaseline: 8,
  ideographicBaseline: -3,
});

interface Measured {
  service: text.Service;
  /** The font set on the context at each measure. */
  fonts: string[];
  /** How many times the service made its measure context. */
  created: () => number;
}

const setup = (): Measured => {
  const fonts: string[] = [];
  let created = 0;
  const service = new text.Service(() => {
    created++;
    const ctx: text.MeasureContext = {
      font: "",
      textBaseline: "alphabetic",
      measureText: (t: string) => {
        fonts.push(ctx.font);
        return measure(t);
      },
    };
    return ctx;
  });
  return { service, fonts, created: () => created };
};

describe("Service", () => {
  describe("measure context", () => {
    it("should not make its context until it first measures", () => {
      const { service, created } = setup();
      expect(created()).toEqual(0);
      service.width("a", FONT);
      service.width("b", FONT);
      expect(created()).toEqual(1);
    });

    it("should measure in the font it is given", () => {
      const { service, fonts } = setup();
      service.width("a", FONT);
      service.width("a", "14px serif");
      expect(fonts).toEqual([FONT, "14px serif"]);
    });
  });

  describe("width", () => {
    it("should return how far the text moves the cursor", () => {
      expect(setup().service.width("hello", FONT)).toEqual(30);
    });
  });

  describe("dimensions", () => {
    it("should return the ink box of the text", () => {
      expect(setup().service.dimensions("gap", FONT)).toEqual({
        width: 18,
        height: 11,
      });
    });
  });

  describe("capHeight", () => {
    it("should return the height of a capital above the baseline", () => {
      expect(setup().service.capHeight(FONT)).toEqual(8);
    });

    it("should measure each font once", () => {
      const { service, fonts } = setup();
      service.capHeight(FONT);
      service.capHeight(FONT);
      expect(fonts).toHaveLength(1);
    });
  });

  describe("wrap", () => {
    const wrap = (value: string, width: number): string[] =>
      setup().service.wrap(value, FONT, width);

    it("should break lines at spaces", () => {
      expect(wrap("alpha beta gamma", 66)).toEqual(["alpha beta", "gamma"]);
    });

    it("should break a word wider than the line between letters", () => {
      expect(wrap("abcdefghijkl", 30)).toEqual(["abcde", "fghij", "kl"]);
    });

    it("should not split a character between lines", () => {
      expect(wrap("ab😀cd", 18)).toEqual(["ab", "😀c", "d"]);
    });

    it("should not split a flag between lines", () => {
      expect(wrap("ab🇺🇸cd", 30)).toEqual(["ab", "🇺🇸c", "d"]);
    });

    it("should not split a joined emoji between lines", () => {
      expect(wrap("a👨‍👩‍👧b", 48)).toEqual(["a", "👨‍👩‍👧", "b"]);
    });

    it("should keep text that fits on one line", () => {
      expect(wrap("short", 66)).toEqual(["short"]);
    });

    it("should return one empty line for empty text", () => {
      expect(wrap("", 66)).toEqual([""]);
    });
  });

  describe("atlas", () => {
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

    it("should keep one atlas for a font, color, and scale", () => {
      const { service } = setup();
      expect(service.atlas(FONT, "#ffffff", 2)).toBe(service.atlas(FONT, "#ffffff", 2));
    });

    it("should build a new atlas for another color or scale", () => {
      const { service } = setup();
      const atlas = service.atlas(FONT, "#ffffff", 2);
      expect(service.atlas(FONT, "#000000", 2)).not.toBe(atlas);
      expect(service.atlas(FONT, "#ffffff", 4)).not.toBe(atlas);
    });

    it("should build a new atlas only after a clear", () => {
      const { service } = setup();
      const atlas = service.atlas(FONT, "#ffffff", 2);
      service.clear();
      expect(service.atlas(FONT, "#ffffff", 2)).not.toBe(atlas);
    });

    it("should measure text in an atlas as the sum of its glyphs' advances", () => {
      expect(setup().service.dimensions("14:05", FONT, { useAtlas: true })).toEqual({
        width: 30,
        height: 8,
      });
    });
  });

  describe("box", () => {
    // Text drawn with a top baseline sits 10 below its origin, and with a middle
    // baseline 4 below it. Canvas measures the ascent from the origin of the baseline.
    const SHIFTS: Partial<Record<CanvasTextBaseline, number>> = { top: 10, middle: 4 };
    const AT = xy.construct(100, 50);

    const boxSetup = (): text.Service =>
      new text.Service(() => {
        const ctx: text.MeasureContext = {
          font: "",
          textBaseline: "alphabetic",
          measureText: (t: string) => ({
            ...measure(t),
            actualBoundingBoxAscent: 8 - (SHIFTS[ctx.textBaseline] ?? 0),
          }),
        };
        return ctx;
      });

    describe("measured", () => {
      it.each<[CanvasTextAlign, box.Box]>([
        ["left", box.construct({ x: 100, y: 42 }, { x: 112, y: 50 })],
        ["start", box.construct({ x: 100, y: 42 }, { x: 112, y: 50 })],
        ["center", box.construct({ x: 94, y: 42 }, { x: 106, y: 50 })],
        ["right", box.construct({ x: 88, y: 42 }, { x: 100, y: 50 })],
        ["end", box.construct({ x: 88, y: 42 }, { x: 100, y: 50 })],
      ])("should hold the ink of text aligned %s", (align, expected) => {
        expect(boxSetup().box("12", FONT, AT, { align })).toEqual(expected);
      });

      it.each<[CanvasTextBaseline, box.Box]>([
        ["alphabetic", box.construct({ x: 100, y: 42 }, { x: 112, y: 50 })],
        ["top", box.construct({ x: 100, y: 52 }, { x: 112, y: 60 })],
        ["middle", box.construct({ x: 100, y: 46 }, { x: 112, y: 54 })],
      ])("should hold the ink of text on the %s baseline", (baseline, expected) => {
        expect(boxSetup().box("12", FONT, AT, { baseline })).toEqual(expected);
      });

      it("should hold the ink below the baseline", () => {
        expect(boxSetup().box("g", FONT, AT)).toEqual(
          box.construct({ x: 100, y: 42 }, { x: 106, y: 53 }),
        );
      });
    });

    // Each glyph cell starts a pixel left of its origin and is 8 wide. A cell holds
    // the tallest ascent and the lowest descent of the font, 15 tall with 10 above the
    // baseline.
    describe("in an atlas", () => {
      it.each<[CanvasTextAlign, box.Box]>([
        ["left", box.construct({ x: 99, y: 40 }, { x: 113, y: 55 })],
        ["center", box.construct({ x: 93, y: 40 }, { x: 107, y: 55 })],
        ["right", box.construct({ x: 87, y: 40 }, { x: 101, y: 55 })],
      ])("should hold each glyph cell of text aligned %s", (align, expected) => {
        expect(boxSetup().box("12", FONT, AT, { align, useAtlas: true })).toEqual(
          expected,
        );
      });

      it("should hold each glyph cell on the top baseline", () => {
        expect(
          boxSetup().box("12", FONT, AT, { baseline: "top", useAtlas: true }),
        ).toEqual(box.construct({ x: 99, y: 50 }, { x: 113, y: 65 }));
      });
    });

    it.each([false, true])(
      "should give empty text a box with no area when useAtlas is %s",
      (useAtlas) => {
        const b = boxSetup().box("", FONT, AT, { useAtlas });
        expect(box.areaIsZero(b)).toBe(true);
      },
    );
  });
});

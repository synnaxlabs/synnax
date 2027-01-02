// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color, unique } from "@synnaxlabs/x";

import { dimensionsFromMetrics } from "@/text/aether/dimensions";

/** The context a font is measured with. */
export type MeasureContext = Pick<
  OffscreenCanvasRenderingContext2D,
  "font" | "textBaseline" | "measureText"
>;

const PADDING = 2;
// Room left around a glyph's ink for its anti-aliasing.
const INK_MARGIN = 1;
const CHARACTERS =
  " 0123456789.:+-°μmsNa∞ᴇABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz%";

interface Glyph {
  /** Index of the glyph's cell in the atlas. */
  index: number;
  /** How far the glyph moves the cursor, as the font sets it. */
  advance: number;
  /**
   * Distance from the left of the glyph's cell to its origin. Negative when the ink
   * starts right of the origin.
   */
  origin: number;
  /** Width of the cell region that holds the glyph's ink. */
  width: number;
}

/**
 * Where the glyphs of one font sit in the cells of an atlas. It depends only on the
 * font, so every atlas of the font shares it, whatever its color and scale.
 */
export interface Layout {
  glyphs: Map<string, Glyph>;
  /** The advance of a "0", which a glyph outside the set moves the cursor by. */
  digitAdvance: number;
  /** Ink height of a "0", which callers center on. */
  inkHeight: number;
  cols: number;
  rows: number;
  /** Width of one atlas cell, wide enough to hold any glyph in the set. */
  cellWidth: number;
  /** Height of one grid cell, tall enough to hold any glyph in the set. */
  cellHeight: number;
  /** Distance from the top of a cell to the baseline the glyph is drawn on. */
  baselineOffset: number;
  /** Drop from the origin each text baseline sets to the alphabetic baseline. */
  baselineShifts: Record<CanvasTextBaseline, number>;
}

/** @returns the layout of the font's glyphs, measured with ctx. */
export const measureLayout = (ctx: MeasureContext, font: string): Layout => {
  ctx.font = font;
  ctx.textBaseline = "alphabetic";
  const metrics = ctx.measureText("0");

  // A digit carries neither the tallest ascender nor any descender, so a cell sized
  // from one clips glyphs like "g" and lets them paint into the cell below, which
  // then copies out with its neighbor. Size the cell from the whole set instead.
  const set = ctx.measureText(CHARACTERS);
  const baselineOffset = Math.ceil(Math.abs(set.actualBoundingBoxAscent)) + PADDING;
  const cellHeight =
    baselineOffset + Math.ceil(Math.abs(set.actualBoundingBoxDescent)) + PADDING;

  // Canvas measures ink from the origin the current baseline sets, so the drop to
  // the alphabetic baseline is the difference of the two ascents. Measuring beats
  // deriving it: engines disagree on where "middle" and "top" sit.
  const shift = (baseline: CanvasTextBaseline): number => {
    ctx.textBaseline = baseline;
    const { actualBoundingBoxAscent: ascent } = ctx.measureText("0");
    return metrics.actualBoundingBoxAscent - ascent;
  };
  const baselineShifts = {
    alphabetic: shift("alphabetic"),
    bottom: shift("bottom"),
    hanging: shift("hanging"),
    ideographic: shift("ideographic"),
    middle: shift("middle"),
    top: shift("top"),
  };
  ctx.textBaseline = "alphabetic";

  // A copy reads only the glyph's ink, which can start right of its origin and
  // reach past its advance.
  const glyphs = new Map<string, Glyph>();
  const chars = unique.unique(Array.from(CHARACTERS));
  for (const [index, char] of chars.entries()) {
    const m = ctx.measureText(char);
    const origin = Math.ceil(m.actualBoundingBoxLeft) + INK_MARGIN;
    const width = origin + Math.ceil(m.actualBoundingBoxRight) + INK_MARGIN;
    glyphs.set(char, { index, advance: m.width, origin, width });
  }
  const cols = Math.ceil(Math.sqrt(chars.length));
  return {
    glyphs,
    digitAdvance: metrics.width,
    inkHeight: dimensionsFromMetrics(metrics).height,
    cols,
    rows: Math.ceil(chars.length / cols),
    cellWidth: Math.max(...Array.from(glyphs.values(), (g) => g.width)),
    cellHeight,
    baselineOffset,
    baselineShifts,
  };
};

/** @returns the width text takes in the layout, the sum of its glyphs' advances. */
export const advance = (layout: Layout, text: string): number => {
  let width = 0;
  for (const char of text)
    width += layout.glyphs.get(char)?.advance ?? layout.digitAdvance;
  return width;
};

/**
 * A text atlas that caches glyphs and draws text from them. Each glyph is drawn once,
 * and text moves by each glyph's own advance, so it spaces as the font does. A font
 * with tabular digits keeps every digit one width.
 */
export class Atlas {
  private readonly atlas: OffscreenCanvas;
  private readonly layout: Layout;
  /** The device pixels per glyph pixel of the atlas. */
  private readonly scale: number;

  constructor(layout: Layout, font: string, textColor: color.Crude, scale: number) {
    this.layout = layout;
    this.scale = scale;
    const { cellWidth, cellHeight, cols, rows, baselineOffset } = layout;
    this.atlas = new OffscreenCanvas(
      cellWidth * cols * scale,
      cellHeight * rows * scale,
    );
    const ctx = this.atlas.getContext("2d") as OffscreenCanvasRenderingContext2D;
    ctx.scale(scale, scale);
    ctx.font = font;
    ctx.textBaseline = "alphabetic";
    ctx.textAlign = "left";
    ctx.fillStyle = color.hex(textColor);
    ctx.clearRect(0, 0, this.atlas.width, this.atlas.height);
    for (const [char, { index, origin }] of layout.glyphs) {
      const col = index % cols;
      const row = Math.floor(index / cols);
      ctx.fillText(char, col * cellWidth + origin, row * cellHeight + baselineOffset);
    }
  }

  fillText(
    ctx: OffscreenCanvasRenderingContext2D,
    text: string,
    x: number,
    y: number,
  ): void {
    const { layout, scale } = this;
    const { cols, cellWidth, cellHeight, glyphs } = layout;
    const totalWidth = advance(layout, text);
    if (ctx.textAlign === "center") x -= totalWidth / 2;
    else if (ctx.textAlign === "right" || ctx.textAlign === "end") x -= totalWidth;
    const top = y + layout.baselineShifts[ctx.textBaseline] - layout.baselineOffset;
    for (const char of text) {
      const glyph = glyphs.get(char);
      if (glyph == null) {
        x += layout.digitAdvance;
        continue;
      }
      const { index, origin, width } = glyph;
      const col = index % cols;
      const row = Math.floor(index / cols);
      ctx.drawImage(
        this.atlas,
        col * cellWidth * scale,
        row * cellHeight * scale,
        width * scale,
        cellHeight * scale,
        x - origin,
        top,
        width,
        cellHeight,
      );
      x += glyph.advance;
    }
  }
}

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, color, type dimensions, map, type xy } from "@synnaxlabs/x";

import {
  advance,
  Atlas,
  type Layout,
  type MeasureContext,
  measureLayout,
} from "@/text/aether/atlas";
import { dimensionsFromMetrics } from "@/text/aether/dimensions";

export type { MeasureContext };

const GRAPHEMES = new Intl.Segmenter(undefined, { granularity: "grapheme" });

export interface DimensionsOptions {
  /**
   * useAtlas measures text as an atlas draws it: the sum of its glyphs' advances, and
   * the ink height of a digit.
   */
  useAtlas?: boolean;
}

export interface BoxOptions extends DimensionsOptions {
  /** The alignment that the canvas draws the text with. */
  align?: CanvasTextAlign;
  /** The baseline that the canvas draws the text with. */
  baseline?: CanvasTextBaseline;
}

/**
 * Measures text and keeps the glyph atlases that draw it. A render context builds one
 * service for all of its canvases, so each font is measured once.
 */
export class Service {
  private readonly newContext: () => MeasureContext;
  private context: MeasureContext | null = null;
  private font: string | null = null;
  private readonly layouts = new Map<string, Layout>();
  private readonly atlases = new Map<string, Atlas>();
  private readonly capHeights = new Map<string, number>();

  /**
   * @param newContext - Makes the context the service measures with, on the first
   * measure, so a render context that draws no text never makes one. The service draws
   * nothing on it.
   */
  constructor(newContext: () => MeasureContext) {
    this.newContext = newContext;
  }

  private get ctx(): MeasureContext {
    this.context ??= this.newContext();
    return this.context;
  }

  /** @returns the metrics of text in font. */
  metrics(text: string, font: string): TextMetrics {
    if (font !== this.font) {
      this.ctx.font = font;
      this.ctx.textBaseline = "alphabetic";
      this.font = font;
    }
    return this.ctx.measureText(text);
  }

  private layout(font: string): Layout {
    return map.getOrInsert(this.layouts, font, () => {
      this.font = null;
      return measureLayout(this.ctx, font);
    });
  }

  /** @returns the width and height of the ink of text in font. */
  dimensions(
    text: string,
    font: string,
    { useAtlas = false }: DimensionsOptions = {},
  ): dimensions.Dimensions {
    if (!useAtlas) return dimensionsFromMetrics(this.metrics(text, font));
    const layout = this.layout(font);
    return { width: advance(layout, text), height: layout.inkHeight };
  }

  /**
   * @returns a box that holds every pixel that text in font draws at position, with the
   * alignment and baseline of the options. An atlas draws whole glyph cells, so its box
   * holds each cell. Text that draws nothing has a box with no area.
   */
  box(
    text: string,
    font: string,
    position: xy.XY,
    { align = "left", baseline = "alphabetic", useAtlas = false }: BoxOptions = {},
  ): box.Box {
    const layout = this.layout(font);
    const metrics = useAtlas || text.length === 0 ? null : this.metrics(text, font);
    const width = metrics?.width ?? advance(layout, text);
    let { x } = position;
    if (align === "center") x -= width / 2;
    else if (align === "right" || align === "end") x -= width;
    const y = position.y + layout.baselineShifts[baseline];
    if (metrics != null)
      return box.construct(
        {
          x: x - metrics.actualBoundingBoxLeft,
          y: y - metrics.actualBoundingBoxAscent,
        },
        {
          x: x + metrics.actualBoundingBoxRight,
          y: y + metrics.actualBoundingBoxDescent,
        },
      );
    let left = Infinity;
    let right = -Infinity;
    for (const char of useAtlas ? text : "") {
      const glyph = layout.glyphs.get(char);
      if (glyph == null) {
        x += layout.digitAdvance;
        continue;
      }
      left = Math.min(left, x - glyph.origin);
      right = Math.max(right, x - glyph.origin + glyph.width);
      x += glyph.advance;
    }
    if (left > right) return box.construct(position, position);
    const top = y - layout.baselineOffset;
    return box.construct({ x: left, y: top }, { x: right, y: top + layout.cellHeight });
  }

  /** @returns how far text in font moves the cursor. */
  width(text: string, font: string): number {
    return this.metrics(text, font).width;
  }

  /** @returns the height of a capital letter of font above the baseline. */
  capHeight(font: string): number {
    return map.getOrInsert(
      this.capHeights,
      font,
      () => this.metrics("H", font).actualBoundingBoxAscent,
    );
  }

  /**
   * @returns text broken at spaces into lines no wider than width. A word wider than
   * width breaks between letters.
   */
  wrap(text: string, font: string, width: number): string[] {
    const fits = (v: string): boolean => this.width(v, font) <= width;
    const lines: string[] = [];
    let line = "";
    text
      .split(/\s+/)
      .filter((word) => word.length > 0)
      .forEach((word) => {
        const next = line === "" ? word : `${line} ${word}`;
        if (fits(next)) {
          line = next;
          return;
        }
        if (line !== "") lines.push(line);
        let rest = Array.from(GRAPHEMES.segment(word), (s) => s.segment);
        while (rest.length > 1 && !fits(rest.join(""))) {
          let n = rest.length - 1;
          while (n > 1 && !fits(rest.slice(0, n).join(""))) n--;
          lines.push(rest.slice(0, n).join(""));
          rest = rest.slice(n);
        }
        line = rest.join("");
      });
    if (line !== "" || lines.length === 0) lines.push(line);
    return lines;
  }

  /**
   * @returns the atlas that draws font in textColor, with scale device pixels per glyph
   * pixel. An atlas is drawn once and kept until {@link clear}.
   */
  atlas(font: string, textColor: color.Crude, scale: number): Atlas {
    const key = `${font}-${color.hex(textColor)}-${scale}`;
    return map.getOrInsert(
      this.atlases,
      key,
      () => new Atlas(this.layout(font), font, textColor, scale),
    );
  }

  /**
   * Drops every measure and atlas, so that fonts that loaded since are measured and
   * drawn again.
   */
  clear(): void {
    this.layouts.clear();
    this.atlases.clear();
    this.capHeights.clear();
    this.font = null;
  }
}

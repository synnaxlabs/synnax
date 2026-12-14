// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { theme } from "@synnaxlabs/lyra/theme";
import { box, color, xy } from "@synnaxlabs/x";

import {
  columnsOf,
  CONTENT_PADDING,
  type Lines,
  type Row,
  type Scrollbar,
  SCROLLBAR_WIDTH,
} from "@/log/aether/layout";
import type { draw2d } from "@/vis/draw2d";

// Per-theme prefix color muting — multiplied with the base color's HSLA.
const DARK_PREFIX = { hue: 1, saturation: 0.8, lightness: 0.85, alpha: 0.95 };
const LIGHT_PREFIX = { hue: 1, saturation: 0.8, lightness: 0.8, alpha: 0.8 };

const muteColor = (c: color.Crude, t: theme.Theme): color.Color => {
  const p = t.dark ? DARK_PREFIX : LIGHT_PREFIX;
  const [h, s, l, a] = color.hsla(c);
  return color.fromHSLA([
    Math.min(360, Math.round(h * p.hue)),
    Math.min(100, Math.round(s * p.saturation)),
    Math.min(100, Math.round(l * p.lightness)),
    Math.min(1, a * p.alpha),
  ]);
};

/** The colors of the prefix and the value of the lines of each channel. */
export interface Palette {
  defaultPrefixColor: color.Color;
  prefixColors: Record<string, color.Color>;
  valueColors: Record<string, color.Color>;
}

/** @returns the palette of lines in textColor, or in the color of their channel. */
export const paletteOf = (
  t: theme.Theme,
  textColor: color.Color,
  channelColors: Record<string, color.Color>,
): Palette => {
  const prefixColors: Record<string, color.Color> = {};
  const valueColors: Record<string, color.Color> = {};
  for (const [key, c] of Object.entries(channelColors)) {
    prefixColors[key] = muteColor(c, t);
    valueColors[key] = c;
  }
  return { defaultPrefixColor: muteColor(textColor, t), prefixColors, valueColors };
};

/**
 * @returns the offset that centers code-font ink in a row drawn from its top. Canvas
 * positions the em box, not the ink, which sits a few pixels lower.
 */
export const inkOffsetY = (m: TextMetrics, rowHeight: number): number => {
  const inkTop = m.fontBoundingBoxAscent - m.actualBoundingBoxAscent;
  const inkHeight = m.actualBoundingBoxAscent + m.actualBoundingBoxDescent;
  return inkTop - (rowHeight - inkHeight) / 2;
};

/** How a log paints its lines. */
export interface Paint extends Palette {
  theme: theme.Theme;
  // The code font of the entries.
  font: string;
  textColor: color.Color;
  selectionColor: color.Color;
  matchColor: color.Color;
  // Downward nudge aligning the selection band with glyph ink (see inkOffsetY).
  selectionOffsetY: number;
}

/**
 * Draws one band behind the rows from the first to the last that shows an entry from
 * first to last.
 */
export const drawSelection = (
  canvas: draw2d.Canvas,
  { region, lineHeight: lh }: Lines,
  { selectionColor, selectionOffsetY }: Paint,
  rows: Row[],
  [first, last]: [number, number],
): void => {
  const selected = ({ entry, day }: Row) =>
    day !== true && entry >= first && entry <= last;
  const start = rows.findIndex(selected);
  if (start === -1) return;
  const end = rows.findLastIndex(selected);
  canvas.box({
    region: box.construct(
      xy.translate(box.topLeft(region), {
        x: 0,
        y: start * lh + CONTENT_PADDING + selectionOffsetY,
      }),
      { width: box.width(region), height: (end - start + 1) * lh },
    ),
    fill: selectionColor,
  });
};

// Returns the column of the character at index in the row's value. A negative number
// draws its sign one column left of the value.
const columnOf = (row: Row, index: number): number => {
  const sign = row.first && row.value[0] === "-" ? -1 : 0;
  const columns = row.wide ? columnsOf(row.value, 0, index) : index;
  return row.prefix.length + sign + columns;
};

/** The matches of a search in the name and value of a line, as start and end indices. */
export interface Matches {
  text: string;
  spans: Array<[number, number]>;
}

/**
 * Draws a box behind each match in the rows. A row's text ends with its whole value,
 * after the name column when the row draws one.
 */
export const drawMatches = (
  canvas: draw2d.Canvas,
  { region, lineHeight: lh, charWidth }: Lines,
  { matchColor, selectionOffsetY }: Paint,
  rows: Row[],
  matchesOf: (row: Row) => Matches,
): void => {
  const x = box.left(region) + CONTENT_PADDING;
  rows.forEach((row, i) => {
    if (row.day === true) return;
    const { text, spans } = matchesOf(row);
    const name = text.length - row.whole.length;
    const end = row.start + row.value.length;
    const y = box.top(region) + i * lh + CONTENT_PADDING + selectionOffsetY;
    const fill = (a: number, b: number): void =>
      canvas.box({
        region: box.construct(
          { x: x + a * charWidth, y },
          { width: (b - a) * charWidth, height: lh },
        ),
        fill: matchColor,
      });
    for (const [from, to] of spans) {
      // An empty match has nothing to draw.
      if (from === to) continue;
      // The name column ends the prefix of the first row.
      if (row.first && from < name) {
        const at = row.prefix.length - name;
        fill(at + from, at + Math.min(to, name));
      }
      const [start, stop] = [
        Math.max(from - name, row.start),
        Math.min(to - name, end),
      ];
      if (start < stop)
        fill(columnOf(row, start - row.start), columnOf(row, stop - row.start));
    }
  });
};

/** Draws the text of the rows. A leading minus sign hangs one column left. */
export const drawRows = (
  canvas: draw2d.Canvas,
  { region, lineHeight: lh, charWidth }: Lines,
  { font, prefixColors, defaultPrefixColor, textColor, valueColors }: Paint,
  rows: Row[],
): void => {
  const x = box.left(region) + CONTENT_PADDING;
  rows.forEach(({ prefix, value, channelKey, first }, i) => {
    const valueColor = valueColors[channelKey] ?? textColor;
    const y = box.top(region) + i * lh + CONTENT_PADDING;
    const prefixColor = prefixColors[channelKey] ?? defaultPrefixColor;
    canvas.text({ text: prefix, font, color: prefixColor, position: { x, y } });
    const valueX = x + prefix.length * charWidth;
    const hanging = first && value[0] === "-";
    if (hanging)
      canvas.text({
        text: "-",
        font,
        color: valueColor,
        position: { x: valueX - charWidth, y },
      });
    canvas.text({
      text: hanging ? value.slice(1) : value,
      font,
      color: valueColor,
      position: { x: valueX, y },
    });
  });
};

/** Draws the thumb of a paused view's scrollbar. */
export const drawScrollbar = (
  canvas: draw2d.Canvas,
  { region }: Lines,
  { theme: t }: Paint,
  { y, height }: Scrollbar,
): void =>
  canvas.box({
    region: box.construct(
      { x: box.right(region) - SCROLLBAR_WIDTH, y },
      { width: SCROLLBAR_WIDTH, height },
    ),
    fill: t.colors.gray.l6,
    radius: Math.round(t.sizes.border.radius.tiny * t.sizes.base),
  });

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { theme } from "@synnaxlabs/lyra/theme";
import {
  array,
  box,
  color,
  type destructor,
  type direction,
  location,
  map,
  type text,
  xy,
} from "@synnaxlabs/x";

import type {
  FillTextOptions,
  SugaredOffscreenCanvasRenderingContext2D,
} from "@/vis/draw2d/canvas";

export {
  applyOverScan,
  domRadii,
  type FillTextOptions,
  SugaredOffscreenCanvasRenderingContext2D,
} from "@/vis/draw2d/canvas";

export interface Draw2DLineProps {
  stroke: color.Color;
  lineWidth: number;
  lineDash: number;
  start: xy.XY;
  end: xy.XY;
}

export interface Draw2DRuleProps extends Omit<Draw2DLineProps, "start" | "end"> {
  direction: direction.Direction;
  region: box.Box;
  position: number;
}

export interface Draw2DCircleProps {
  fill?: color.Color;
  stroke?: color.Color;
  strokeWidth?: number;
  lineDash?: number;
  radius: number | { inner: number; outer: number };
  position: xy.XY;
  angle?: { lower: number; upper: number };
  lineCap?: CanvasLineCap;
}

export interface Draw2DContainerProps {
  region: box.Box;
  bordered?: boolean | location.Outer | location.Outer[];
  rounded?: boolean;
  borderColor?: ColorSpec;
  borderRadius?: number;
  borderWidth?: number;
  backgroundColor?: ColorSpec;
}

export interface DrawTextProps extends Pick<FillTextOptions, "useAtlas"> {
  text: string;
  position: xy.XY;
  level: text.Level;
  justify?: CanvasTextAlign;
  /**
   * Vertical placement. The canvas baselines place the em box, which the engines
   * disagree on, so "center" centers the font's cap height instead. Texts centered on
   * one point share a baseline, whatever letters they hold.
   */
  align?: CanvasTextBaseline | "center";
  weight?: text.Weight;
  shade?: theme.Shade;
  maxWidth?: number;
  /** fade fades text cut at maxWidth over this many pixels, in place of a hard cut. */
  fade?: number;
  variant?: theme.FontVariant;
  color?: ColorSpec;
}

export interface Draw2DBorderProps {
  region: box.Box;
  color?: ColorSpec;
  width?: number;
  radius?: number;
  location?: true | location.Outer | location.Outer[];
}

export interface DrawList {
  length: number;
  position: xy.XY;
  itemHeight: number;
  spacing?: number;
  width: number;
  draw: (index: number, box: box.Box) => void;
  root?: location.Corner;
  offset?: xy.XY;
  padding?: xy.XY;
  /** The box the list stays inside. A list taller than it starts at its top. */
  bound?: box.Box;
}

type ColorSpec = color.Crude | ((t: theme.Theme) => color.Color);

export class Draw2D {
  readonly canvas: SugaredOffscreenCanvasRenderingContext2D;
  readonly theme: theme.Theme;
  private readonly capHeights = new Map<string, number>();

  constructor(canvas: SugaredOffscreenCanvasRenderingContext2D, theme: theme.Theme) {
    this.canvas = canvas;
    this.theme = theme;
  }

  rule({ direction, region, position, ...rest }: Draw2DRuleProps): void {
    if (direction === "x")
      return this.line({
        start: xy.construct(box.left(region), position),
        end: xy.construct(box.right(region), position),
        ...rest,
      });
    return this.line({
      start: xy.construct(position, box.top(region)),
      end: xy.construct(position, box.bottom(region)),
      ...rest,
    });
  }

  line({ stroke, lineWidth, lineDash, start, end }: Draw2DLineProps): void {
    const ctx = this.canvas;
    ctx.strokeStyle = color.hex(stroke);
    ctx.lineWidth = lineWidth;
    ctx.setLineDash([lineDash]);
    ctx.beginPath();
    ctx.moveTo(...xy.couple(start));
    ctx.lineTo(...xy.couple(end));
    ctx.stroke();
  }

  circle({
    fill,
    stroke,
    strokeWidth,
    lineDash,
    radius,
    position,
    angle,
    lineCap,
  }: Draw2DCircleProps): void {
    const ctx = this.canvas;
    ctx.beginPath();
    const startAngle = angle?.lower ?? 0;
    const endAngle = angle?.upper ?? 2 * Math.PI;

    if (stroke != null && typeof radius === "object") {
      const { inner, outer } = radius;
      const midRadius = (inner + outer) / 2;
      const arcWidth = outer - inner;

      ctx.arc(...xy.couple(position), midRadius, startAngle, endAngle, false);
      ctx.strokeStyle = color.hex(stroke);
      ctx.lineWidth = strokeWidth ?? arcWidth;
      if (lineCap) ctx.lineCap = lineCap;
      if (lineDash != null) ctx.setLineDash([lineDash]);
      ctx.stroke();
      if (lineDash != null) ctx.setLineDash([]);
    } else if (stroke != null && typeof radius === "number") {
      ctx.arc(...xy.couple(position), radius, startAngle, endAngle, false);
      ctx.strokeStyle = color.hex(stroke);
      ctx.lineWidth = strokeWidth ?? 1;
      if (lineCap) ctx.lineCap = lineCap;
      if (lineDash != null) ctx.setLineDash([lineDash]);
      ctx.stroke();
      if (lineDash != null) ctx.setLineDash([]);
    } else if (fill != null) {
      ctx.fillStyle = color.hex(fill);

      if (typeof radius === "number") {
        ctx.arc(...xy.couple(position), radius, startAngle, endAngle);
        ctx.fill();
      } else {
        const { inner, outer } = radius;
        ctx.arc(...xy.couple(position), outer, startAngle, endAngle, false);
        const innerStartX = position.x + inner * Math.cos(endAngle);
        const innerStartY = position.y + inner * Math.sin(endAngle);
        ctx.lineTo(innerStartX, innerStartY);
        ctx.arc(...xy.couple(position), inner, endAngle, startAngle, true);
        ctx.closePath();
        ctx.fill();
      }
    }
  }

  resolveColor(c: ColorSpec | undefined, fallback: ColorSpec): color.Color;

  resolveColor(c: ColorSpec): color.Color;

  resolveColor(c: ColorSpec | undefined, fallback?: ColorSpec): color.Color {
    if (c == null) {
      if (fallback == null) return this.theme.colors.text;
      return this.resolveColor(fallback);
    }
    if (typeof c === "function") return c(this.theme);
    return color.construct(c);
  }

  border({
    region,
    color: colorVal,
    width,
    radius,
    location,
  }: Draw2DBorderProps): void {
    const ctx = this.canvas;
    ctx.beginPath();
    ctx.strokeStyle = color.hex(this.resolveColor(colorVal, this.theme.colors.border));
    ctx.lineWidth = width ?? ctx.hairlineWidth;
    radius ??= Math.round(this.theme.sizes.border.radius.tiny * this.theme.sizes.base);
    if (location == null || location === true)
      if (radius > 0) {
        ctx.roundRect(
          ...xy.couple(box.topLeft(region)),
          ...xy.couple(box.dims(region)),
          radius,
        );

        ctx.stroke();
      } else {
        ctx.rect(...xy.couple(box.topLeft(region)), ...xy.couple(box.dims(region)));
        ctx.stroke();
      }
    else
      array.toArray(location).forEach((loc) => {
        const [start, end] = box.edgePoints(region, loc);
        ctx.beginPath();
        ctx.moveTo(...xy.couple(start));
        ctx.lineTo(...xy.couple(end));
        ctx.stroke();
      });
  }

  container({
    region,
    bordered = true,
    rounded = true,
    borderColor,
    borderRadius,
    borderWidth,
    backgroundColor,
  }: Draw2DContainerProps): void {
    borderRadius ??= Math.round(
      this.theme.sizes.border.radius.tiny * this.theme.sizes.base,
    );
    borderWidth ??= 1;
    const ctx = this.canvas;
    ctx.fillStyle = color.hex(
      this.resolveColor(backgroundColor, this.theme.colors.gray.l1),
    );
    ctx.strokeStyle = color.hex(
      this.resolveColor(borderColor, this.theme.colors.border),
    );
    ctx.setLineDash([]);
    ctx.lineWidth = 1;
    ctx.beginPath();
    if (rounded)
      ctx.roundRect(
        ...xy.couple(box.topLeft(region)),
        ...xy.couple(box.dims(region)),
        borderRadius,
      );
    else ctx.rect(...xy.couple(box.topLeft(region)), ...xy.couple(box.dims(region)));
    ctx.fill();
    if (bordered)
      this.border({
        region,
        color: borderColor,
        radius: borderRadius,
        width: borderWidth,
        location: bordered,
      });
  }

  list({
    length,
    itemHeight,
    width,
    spacing = 0,
    position,
    draw,
    root = location.TOP_LEFT,
    offset = xy.ZERO,
    padding = xy.ZERO,
    bound,
  }: DrawList): void {
    const height = length * itemHeight + padding.y * 2 + spacing * (length - 1);
    const wid = width + padding.x * 2;
    const pos = { ...position };
    if (root.x === "right") pos.x -= width + offset.x * 2;
    else pos.x += offset.x;
    if (root.y === "top") pos.y -= height + offset.y * 2;
    else pos.y += offset.y;
    if (bound != null) {
      pos.x = Math.max(box.left(bound), Math.min(pos.x, box.right(bound) - wid));
      pos.y = Math.max(box.top(bound), Math.min(pos.y, box.bottom(bound) - height));
    }
    this.container({
      region: box.construct(pos, { width: wid, height }),
      backgroundColor: (t) => t.colors.gray.l1,
    });
    for (let i = 0; i < length; i++) {
      const itemBox = box.construct(
        xy.construct(
          pos.x + padding.x,
          pos.y + i * itemHeight + padding.y + spacing * i,
        ),
        width,
        itemHeight,
      );
      draw(i, itemBox);
    }
  }

  text({
    text,
    position,
    level = "p",
    weight,
    shade,
    maxWidth,
    variant,
    justify = "left",
    align = "top",
    useAtlas,
    fade,
    color: colorVal,
  }: DrawTextProps): void {
    this.canvas.font = theme.fontString(this.theme, { level, weight, variant });
    if (colorVal != null)
      this.canvas.fillStyle = color.hex(this.resolveColor(colorVal));
    else if (shade == null) this.canvas.fillStyle = color.hex(this.theme.colors.text);
    else this.canvas.fillStyle = color.hex(this.theme.colors.gray[`l${shade}`]);
    this.canvas.textAlign = justify;
    const centered = align === "center";
    this.canvas.textBaseline = centered ? "alphabetic" : align;
    let y = position.y;
    if (centered) y += this.capHeight() / 2;
    let removeScissor: destructor.Destructor | undefined;
    if (maxWidth != null && fade != null) {
      if (this.canvas.textDimensions(text).width > maxWidth)
        return this.canvas.fillText(text, position.x, y, undefined, {
          fade: { end: maxWidth, width: fade },
        });
    } else if (maxWidth != null)
      removeScissor = this.canvas.scissor(box.construct(position, maxWidth, 1000));
    this.canvas.fillText(text, position.x, y, undefined, { useAtlas });
    removeScissor?.();
  }

  /**
   * @returns text broken at spaces into lines no wider than width. A word wider than
   * width breaks between letters.
   */
  wrap({
    text,
    width,
    level,
    weight,
    variant,
  }: Pick<DrawTextProps, "text" | "level" | "weight" | "variant"> & {
    width: number;
  }): string[] {
    this.canvas.font = theme.fontString(this.theme, { level, weight, variant });
    const fits = (v: string): boolean => this.canvas.measureText(v).width <= width;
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
        let rest = word;
        while (rest.length > 1 && !fits(rest)) {
          let n = rest.length - 1;
          while (n > 1 && !fits(rest.slice(0, n))) n--;
          lines.push(rest.slice(0, n));
          rest = rest.slice(n);
        }
        line = rest;
      });
    if (line !== "" || lines.length === 0) lines.push(line);
    return lines;
  }

  private capHeight(): number {
    return map.getOrInsert(
      this.capHeights,
      this.canvas.font,
      () => this.canvas.measureText("H").actualBoundingBoxAscent,
    );
  }
}

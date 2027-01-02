// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  bounds,
  box,
  color,
  type destructor,
  endpoints,
  type scale,
  xy,
} from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { color as aetherColor } from "@/color/aether";
import { telem } from "@/telem/aether";
import type { draw2d } from "@/vis/draw2d";
import { fade } from "@/vis/fade/aether";
import { live } from "@/vis/live/aether";
import { render } from "@/vis/render";

export const levelStateZ = live.stateZ.extend({
  box: box.box,
  telem: telem.numberSourceSpecZ.default(telem.noopNumericSourceSpec),
  bounds: endpoints.endpointsZ.default({ lower: 0, upper: 100 }),
  // Colors the liquid. Absent uses the theme.
  color: color.colorZ.optional(),
  // Colors the inside of the vessel behind the liquid. Absent paints nothing.
  backgroundColor: color.colorZ.optional(),
  // Colors the line along the top of the liquid. Absent derives it from the color of
  // the liquid.
  surfaceColor: color.colorZ.optional(),
  // Draws nothing, and still reports whether the data is stale.
  hidden: z.boolean().default(false),
  // The outline of the vessel, as SVG path data from the top left of the box. The
  // liquid and its surface stay inside it.
  outline: z.string(),
  // An outline can extend beyond the box. The value is still read against the box.
  extent: z.object({ origin: xy.xyZ, box: box.box }).optional(),
});

// The level goes on the lower canvas so a symbol's own container paints over it. Both
// edges then quantize independently without opening a seam, which is only visible at a
// device pixel ratio of 1.
const PASSES = [render.LOWER_2D];

/** What a view gives a level to lay out. */
interface LayoutContext extends render.LayoutContext {
  /** Maps the coordinates of the level's box to canvas pixels. */
  viewportScale: scale.XY;
}

interface Layout extends render.BoxedLayout {
  transform: scale.XY;
  /** Where the value sits between the bounds, from 0 to 1. */
  ratio: number;
  /** Whether to draw a surface across the liquid at the value. */
  surface: boolean;
}

// Width of the line along the top of the fill.
const SURFACE_WIDTH = 1.5;
// How far the surface line's lightness sits from the fill's, in OKLCH.
const SURFACE_LIGHTNESS = 0.2;
// The largest OKLab distance that clipping into sRGB may add before the chroma is
// lowered instead: the just noticeable difference of CSS Color 4 gamut mapping.
const JND = 0.02;

/** @returns how far clipping into sRGB moves the color, in OKLab. */
const clipDistance = ([l, c, h, a]: color.OKLCH): number => {
  const rad = (h * Math.PI) / 180;
  const [cl, ca, cb] = color.oklab(color.fromOKLCH([l, c, h, a]));
  return Math.hypot(cl - l, ca - c * Math.cos(rad), cb - c * Math.sin(rad));
};

/**
 * @returns the color for an OKLCH tuple, with its chroma lowered until sRGB holds it,
 * so its lightness and hue stay. Clipping alone shifts both on a saturated color.
 */
const fitOKLCH = ([l, c, h, a]: color.OKLCH): color.Color => {
  let [lo, hi] = [0, c];
  for (let i = 0; i < 16; i++) {
    const mid = (lo + hi) / 2;
    if (clipDistance([l, mid, h, a]) < JND) lo = mid;
    else hi = mid;
  }
  return color.fromOKLCH([l, lo, h, a]);
};

/**
 * @returns the color of the line along the top of a fill of the given color, with the
 * fill's opacity, so a fill that is still transparent draws no line.
 */
const surfaceColor = (fill: color.Color): color.Color => {
  const [l, c, h, a] = color.oklch(fill);
  const lighter = l + SURFACE_LIGHTNESS <= 1;
  return fitOKLCH([lighter ? l + SURFACE_LIGHTNESS : l - SURFACE_LIGHTNESS, c, h, a]);
};

interface InternalState {
  live: live.Live<number>;
  color: color.Color;
  surfaceColor: color.Color;
  backgroundColor?: color.Color;
}

/** Level draws the liquid in a vessel, up to the value between its bounds. */
export class Level
  extends aether.Leaf<typeof levelStateZ, InternalState>
  implements render.Element<LayoutContext, Layout>
{
  static readonly TYPE = "level";
  static readonly z = levelStateZ;
  override schema = Level.z;
  readonly passes = PASSES;

  override afterUpdate(ctx: aether.Context): void {
    const { internal: i } = this;
    i.live = new live.Live(ctx, i.live, this, { source: this.state.telem });
    const { backgroundColor, faded } = this.state;
    const liquid =
      this.state.color ?? aetherColor.useSeries(ctx).at(0) ?? color.TRANSPARENT;
    i.color = fade.ink(liquid, faded);
    i.surfaceColor = fade.ink(this.state.surfaceColor ?? surfaceColor(liquid), faded);
    i.backgroundColor =
      backgroundColor == null ? undefined : fade.ink(backgroundColor, faded);
  }

  override afterDelete(): void {
    this.internal.live.cleanup();
  }

  layout({ viewportScale }: LayoutContext): Layout {
    const { live } = this.internal;
    live.fade.step();
    const { data: value, status, mismatched } = live.source.value();
    const { lower, upper } = this.state.bounds;
    const range = upper - lower;
    // The bounds are in the unit that the source was asked for, so a number in another
    // unit has no level. A deleted channel has none either.
    const leveled =
      range !== 0 &&
      !Number.isNaN(value) &&
      mismatched !== true &&
      status !== telem.DELETED_STATUS;
    const clamped = bounds.clamp(bounds.construct(this.state.bounds), value);
    return {
      box: viewportScale.box(this.area),
      transform: viewportScale,
      ratio: leveled ? (clamped - lower) / range : 0,
      // With no level, a surface at the bottom would read as an empty tank.
      surface: leveled,
    };
  }

  draw({ transform, ratio, surface }: Layout): void {
    if (this.state.hidden) return;
    const { live } = this.internal;
    const { lower2d } = live.renderCtx;
    lower2d.setTransform(transform);
    lower2d.globalAlpha = live.fade.opacity;
    this.drawLiquid(lower2d, ratio);
    if (surface) this.drawSurface(lower2d, ratio);
  }

  /** What the outline of the vessel holds. */
  private get area(): box.Box {
    return this.state.extent?.box ?? this.state.box;
  }

  /** Keeps what draws inside the vessel until the returned destructor runs. */
  private clip(canvas: draw2d.Canvas): destructor.Destructor {
    const { box: b, outline, extent } = this.state;
    return canvas.clipPath(outline, extent?.origin ?? box.topLeft(b));
  }

  /** @returns where the surface of the liquid is. */
  private heightOf(ratio: number): number {
    const { box: b } = this.state;
    return box.bottom(b) - box.height(b) * ratio;
  }

  private drawLiquid(canvas: draw2d.Canvas, ratio: number): void {
    const { area } = this;
    const { color: liquid, backgroundColor } = this.internal;
    const bottom = box.bottom(ratio > 0 ? area : this.state.box);
    const top = this.heightOf(ratio);
    // The filled rectangle keeps the surface of the liquid flat, and the outline keeps
    // the shape of the vessel at its edges.
    const restore = this.clip(canvas);
    if (backgroundColor != null) canvas.box({ region: area, fill: backgroundColor });
    canvas.box({
      region: box.construct(xy.construct(box.left(area), Math.min(bottom, top)), {
        width: box.width(area),
        height: Math.abs(top - bottom),
      }),
      fill: liquid,
    });
    restore();
  }

  /**
   * Draws the surface of the liquid: a line across the vessel at the value, lighter
   * than the liquid, or darker where the liquid is already light.
   */
  private drawSurface(canvas: draw2d.Canvas, ratio: number): void {
    const { area } = this;
    const y = this.heightOf(ratio);
    const restore = this.clip(canvas);
    canvas.beginPath();
    canvas.moveTo(box.left(area), y);
    canvas.lineTo(box.right(area), y);
    canvas.strokeStyle = color.hex(this.internal.surfaceColor);
    canvas.lineWidth = SURFACE_WIDTH;
    canvas.stroke();
    restore();
  }

  afterDraw(): void {
    this.internal.live.continueFade();
  }
}

export const REGISTRY: aether.ComponentRegistry = { [Level.TYPE]: Level };

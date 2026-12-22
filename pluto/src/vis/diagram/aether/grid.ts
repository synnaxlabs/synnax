// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { theme } from "@synnaxlabs/lyra/theme";
import { bounds, box, color, scale, xy } from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { theming } from "@/theming/aether";
import { snap } from "@/vis/diagram/snap";
import { render } from "@/vis/render";

export const gridStateZ = z.object({
  /**
   * snap is "none" for a diagram with no snap state, "disabled" while snap is off, and
   * "enabled" while it snaps.
   */
  snap: z.enum(["none", "disabled", "enabled"]),
});

export type GridState = z.input<typeof gridStateZ>;

interface LayoutContext extends render.LayoutContext {
  /** Maps the coordinates of the diagram to canvas pixels. */
  viewportScale: scale.XY;
}

interface Dots {
  pattern: CanvasPattern;
  opacity: number;
}

interface Layout extends render.BoxedLayout {
  dots: Dots[];
}

interface InternalState {
  render: render.Context;
  requestRender: render.Requestor;
  theme: theme.Theme;
}

/** One dot grid: its gap and dot diameter in diagram units, and its opacity. */
interface Spec {
  gap: number;
  size: number;
  opacity: number;
}

/** DEFAULT_GAP is the gap of the grid of a diagram that does not snap. */
const DEFAULT_GAP = 20;

/**
 * @returns the dot grids at zoom. While the diagram snaps, it shows the snap grid:
 * major dots that fade out below 50%, and a dot on each grid line that fades in from
 * 100% to 200%. Above 100%, the dots grow with the square root of the zoom.
 */
const specsOf = (mode: GridState["snap"], zoom: number): Spec[] => {
  if (mode === "none") return [{ gap: DEFAULT_GAP, size: 1, opacity: 1 }];
  if (mode === "disabled")
    return [{ gap: DEFAULT_GAP, size: 1 / Math.max(zoom, 1), opacity: 1 }];
  const k = 1 / Math.sqrt(Math.max(zoom, 1));
  const major = bounds.clamp(bounds.DECIMAL, (zoom - 0.35) / 0.15);
  const minor = bounds.clamp(bounds.DECIMAL, zoom - 1) * 0.75;
  return [
    { gap: snap.MAJOR_GRID, size: 1.4 * k, opacity: major },
    { gap: snap.GRID, size: 0.8 * k, opacity: minor },
  ].filter(({ opacity }) => opacity > 0);
};

/**
 * @returns a pattern with a dot every gap, centered at (size - gap) / 2 in diagram
 * units, where React Flow put its dots. The tile holds the part of a device pixel that
 * the dot is off the pixel grid, so a tile of one device pixel per tile pixel draws the
 * dot with no resampling.
 */
const patternOf = (
  { gap, size }: Spec,
  viewportScale: scale.XY,
  zoom: number,
  dpr: number,
  fill: string,
): CanvasPattern | null => {
  const period = gap * zoom;
  const n = Math.max(1, Math.round(period * dpr));
  // The canvas pixels of one tile pixel.
  const k = period / n;
  const center = viewportScale.pos(xy.construct((size - gap) / 2));
  const origin = xy.scale(xy.translate(center, xy.construct(-period / 2)), dpr);
  const whole = { x: Math.floor(origin.x), y: Math.floor(origin.y) };
  const tile = new OffscreenCanvas(n, n);
  const ctx = tile.getContext("2d");
  if (ctx == null) return null;
  ctx.fillStyle = fill;
  ctx.beginPath();
  ctx.arc(
    n / 2 + (origin.x - whole.x) / (k * dpr),
    n / 2 + (origin.y - whole.y) / (k * dpr),
    (size * zoom) / 2 / k,
    0,
    2 * Math.PI,
  );
  ctx.fill();
  const pattern = ctx.createPattern(tile, "repeat");
  pattern?.setTransform({ a: k, b: 0, c: 0, d: k, e: whole.x / dpr, f: whole.y / dpr });
  return pattern;
};

const PASSES = [render.BACK_2D];

/**
 * Grid draws the dot grid of an editable diagram first on the lower canvas, so every
 * backdrop and fill covers it.
 */
export class Grid
  extends aether.Leaf<typeof gridStateZ, InternalState>
  implements render.Element<LayoutContext, Layout>
{
  static readonly TYPE = "diagram-grid";
  static readonly z = gridStateZ;
  override schema = Grid.z;
  readonly passes = PASSES;
  readonly order = Number.MIN_SAFE_INTEGER;

  override afterUpdate(ctx: aether.Context): void {
    const { internal: i } = this;
    i.render = render.Context.use(ctx);
    i.theme = theming.use(ctx);
    i.requestRender = render.useRequestor(ctx, this.key);
    i.requestRender("layout");
  }

  override afterDelete(): void {
    this.internal.requestRender("layout");
  }

  layout({ region, viewportScale }: LayoutContext): Layout {
    const zoom = viewportScale.dim(xy.ONE).x;
    const { dpr } = this.internal.render;
    const fill = color.hex(this.internal.theme.colors.gray.l7);
    const dots = specsOf(this.state.snap, zoom).flatMap((spec) => {
      const pattern = patternOf(spec, viewportScale, zoom, dpr, fill);
      return pattern == null ? [] : [{ pattern, opacity: spec.opacity }];
    });
    return { box: region, dots };
  }

  draw({ box: b, dots }: Layout): void {
    const canvas = this.internal.render.lower2d;
    canvas.setTransform(scale.XY.IDENTITY);
    const { x, y } = box.topLeft(b);
    const { width, height } = box.dims(b);
    for (const { pattern, opacity } of dots) {
      canvas.globalAlpha = opacity;
      canvas.fillStyle = pattern;
      canvas.fillRect(x, y, width, height);
    }
  }
}

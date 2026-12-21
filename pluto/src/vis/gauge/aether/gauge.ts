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
  bounds,
  box,
  color,
  endpoints,
  location,
  notation,
  type scale,
  text,
  xy,
} from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { color as aetherColor } from "@/color/aether";
import { telem } from "@/telem/aether";
import { theming } from "@/theming/aether";
import { draw2d } from "@/vis/draw2d";
import { render } from "@/vis/render";
import { staleness } from "@/vis/staleness/aether";

const gaugeState = staleness.stateZ.extend({
  box: box.box,
  telem: telem.stringSourceSpecZ.default(telem.noopStringSourceSpec),
  level: text.levelZ.default("p"),
  color: color.colorZ.optional(),
  precision: z.number().default(2),
  minWidth: z.number().default(60),
  width: z.number().optional(),
  notation: notation.notationZ.default("standard"),
  location: location.xy.default({ x: "left", y: "center" }),
  units: z.string().default(""),
  bounds: endpoints.endpointsZ.default({ lower: 0, upper: 100 }),
  barWidth: z.number().default(12), // Width of the gauge bar in pixels
});

/**
 * @returns the stroke color a gauge paints while its color is absent: the first series
 * color, or transparent while the series colors load.
 */
export const colorFallback = (
  _theme: theme.Theme,
  colors: color.Color[],
): color.Color => colors.at(0) ?? color.TRANSPARENT;

// The source sends the value as notation.stringifyNumber writes it, which uses "ᴇ" for
// the exponent and "∞" for an infinite value.
const parseValue = (value: string): number =>
  Number(value.replace("ᴇ", "e").replace("∞", "Infinity"));

const PASSES = [render.UPPER_2D];

/** What a view gives a gauge to lay out. */
interface LayoutContext extends render.LayoutContext {
  /** Maps the coordinates of the gauge's box to canvas pixels. */
  viewportScale: scale.XY;
}

interface Layout extends render.BoxedLayout {
  transform: scale.XY;
  /** The value, the units, and the bounds. */
  labels: draw2d.TextProps[];
  /** The angle where the value arc ends. */
  valueAngle: number;
}

interface InternalState {
  theme: theme.Theme;
  render: render.Context;
  telem: telem.StringSource;
  stopListening?: () => void;
  staleness: staleness.Registration;
  requestRender: render.Requestor;
  textColor: color.Color;
  strokeColor: color.Color;
  gaugeStartAngle: number;
  gaugeEndAngle: number;
  gaugeAngleRange: number;
  outerRadius: number;
  innerRadius: number;
  labelRadius: number;
  labelInwardShift: number;
  minLabelPos: xy.XY;
  maxLabelPos: xy.XY;
  centerPos: xy.XY;
  valueTextPos: xy.XY;
  unitsTextPos: xy.XY;
  valueFont: string;
  unitsFont: string;
  labelFont: string;
}

export class Gauge
  extends aether.Leaf<typeof gaugeState, InternalState>
  implements render.Element<LayoutContext, Layout>
{
  static readonly TYPE = "gauge";
  static readonly z = gaugeState;
  override schema = Gauge.z;
  readonly passes = PASSES;

  override afterUpdate(ctx: aether.Context): void {
    const { internal: i } = this;
    i.render = render.Context.use(ctx);
    i.theme = theming.use(ctx);
    i.requestRender = render.useRequestor(ctx, this.key);
    i.textColor = this.state.color ?? i.theme.colors.gray.l9;
    i.telem = telem.useSource(ctx, this.state.telem, i.telem);
    i.staleness = staleness.useStateRegistration(ctx, i.staleness, this, i.telem);
    i.stopListening?.();
    i.stopListening = i.telem.onChange(() => {
      i.staleness.received();
      i.requestRender("data");
    });

    i.strokeColor =
      this.state.color ?? colorFallback(i.theme, aetherColor.useSeries(ctx));

    const b = this.state.box;
    const baseRadius = box.width(b) / 2;
    const { barWidth } = this.state;

    i.outerRadius = baseRadius - 8;
    i.innerRadius = i.outerRadius - barWidth;

    // The arc spans 270 degrees, with a 90 degree gap at the bottom. It starts at the
    // lower left (135 degrees) and runs clockwise.
    const gapSize = Math.PI / 2;
    i.gaugeStartAngle = (3 * Math.PI) / 4;
    i.gaugeAngleRange = 2 * Math.PI - gapSize;
    i.gaugeEndAngle = i.gaugeStartAngle + i.gaugeAngleRange;

    i.labelRadius = i.outerRadius + 12;
    i.labelInwardShift = 12;
    i.centerPos = box.center(b);

    const labelY = i.centerPos.y + i.labelRadius * Math.sin(i.gaugeStartAngle) + 6;

    i.minLabelPos = xy.construct(
      i.centerPos.x + i.labelRadius * Math.cos(i.gaugeStartAngle) + i.labelInwardShift,
      labelY,
    );

    i.maxLabelPos = xy.construct(
      i.centerPos.x + i.labelRadius * Math.cos(i.gaugeEndAngle) - i.labelInwardShift,
      labelY,
    );

    i.valueTextPos = xy.translateY(i.centerPos, -6);
    i.unitsTextPos = xy.translateY(i.centerPos, box.height(b) / 9);

    const { level } = this.state;
    i.valueFont = theme.fontString(i.theme, { level, weight: 450, variant: "numeric" });
    i.unitsFont = theme.fontString(i.theme, {
      level: text.downLevel(level),
      variant: "numeric",
    });
    i.labelFont = theme.fontString(i.theme, {
      level: text.downLevel(text.downLevel(level)),
      variant: "numeric",
    });

    i.requestRender("layout");
  }

  override afterDelete(): void {
    const { internal: i } = this;
    i.stopListening?.();
    i.staleness?.cleanup();
    i.telem.cleanup?.();
    i.requestRender("layout");
  }

  layout({ viewportScale }: LayoutContext): Layout {
    const { internal: i } = this;
    const value = i.telem.value().data;
    const { lower, upper } = this.state.bounds;
    const clampedValue = bounds.clamp(
      bounds.construct(this.state.bounds),
      parseValue(value),
    );
    const range = upper - lower;
    const valueRatio = range === 0 ? 0 : (clampedValue - lower) / range;
    const { gray } = i.theme.colors;
    const label = (
      text: string,
      position: xy.XY,
      font: string,
      c: color.Color,
    ): draw2d.TextProps => ({
      text,
      position,
      font,
      color: c,
      justify: "center",
      align: "center",
      useAtlas: true,
    });
    const labels = [
      label(value, i.valueTextPos, i.valueFont, gray.l10),
      label(this.state.units, i.unitsTextPos, i.unitsFont, gray.l8),
      label(lower.toString(), i.minLabelPos, i.labelFont, gray.l7),
      label(upper.toString(), i.maxLabelPos, i.labelFont, gray.l7),
    ];
    const r = i.outerRadius;
    const ring = box.construct(xy.translate(i.centerPos, { x: -r, y: -r }), {
      width: 2 * r,
      height: 2 * r,
    });
    const drawn = box.bound([
      ring,
      ...labels.map((l) => draw2d.textBox(i.render.text, l)),
    ]);
    return {
      box: viewportScale.box(drawn),
      transform: viewportScale,
      labels,
      valueAngle: i.gaugeStartAngle + valueRatio * i.gaugeAngleRange,
    };
  }

  draw({ transform, labels, valueAngle }: Layout): void {
    const { internal: i } = this;
    const { gray } = i.theme.colors;
    const canvas = i.render.upper2d;
    canvas.setTransform(transform);
    labels.forEach((l) => canvas.text(l));
    canvas.circle({
      stroke: gray.l5,
      radius: { inner: i.innerRadius, outer: i.outerRadius },
      position: i.centerPos,
      angle: { lower: i.gaugeStartAngle, upper: i.gaugeEndAngle },
      lineCap: "round",
    });
    canvas.circle({
      stroke: i.strokeColor,
      radius: { inner: i.innerRadius, outer: i.outerRadius },
      position: i.centerPos,
      angle: { lower: i.gaugeStartAngle, upper: valueAngle },
      lineCap: "round",
    });
  }
}

export const REGISTRY: aether.ComponentRegistry = { [Gauge.TYPE]: Gauge };

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { theme } from "@synnaxlabs/lyra/theme";
import {
  bounds,
  box,
  color,
  endpoints,
  location,
  math,
  notation,
  type scale,
  text,
  xy,
} from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { color as aetherColor } from "@/color/aether";
import { telem } from "@/telem/aether";
import { draw2d } from "@/vis/draw2d";
import { fade } from "@/vis/fade/aether";
import { live } from "@/vis/live/aether";
import { render } from "@/vis/render";

const gaugeState = live.stateZ.extend({
  box: box.box,
  telem: telem.numberSourceSpecZ,
  level: schematic.gaugeSymbolConfigZ.shape.level,
  color: color.colorZ.optional(),
  precision: z.number().default(2),
  minWidth: z.number().default(60),
  width: z.number().optional(),
  notation: notation.notationZ.default("standard"),
  location: location.xy.default({ x: "left", y: "center" }),
  units: z.string().default(""),
  bounds: endpoints.endpointsZ.default({ lower: 0, upper: 100 }),
  // Width of the gauge bar in pixels
  barWidth: schematic.gaugeSymbolConfigZ.shape.barWidth,
});

/**
 * @returns the stroke color a gauge paints while its color is absent: the first series
 * color, or transparent while the series colors load.
 */
export const colorFallback = (
  _theme: theme.Theme,
  colors: color.Color[],
): color.Color => colors.at(0) ?? color.TRANSPARENT;

const PASSES = [render.UPPER_2D];

// The arc spans 270 degrees, with a 90 degree gap at the bottom. It starts at the lower
// left (135 degrees) and runs clockwise.
const START_ANGLE = (3 * Math.PI) / 4;
const ANGLE_RANGE = 2 * Math.PI - Math.PI / 2;
const END_ANGLE = START_ANGLE + ANGLE_RANGE;
const LABEL_INWARD_SHIFT = 12;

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
  live: live.Live<number>;
  strokeColor: color.Color;
  outerRadius: number;
  innerRadius: number;
  labelRadius: number;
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
    i.live = new live.Live(ctx, i.live, this, { source: this.state.telem });
    const { theme: t } = i.live;

    i.strokeColor = fade.ink(
      this.state.color ?? colorFallback(t, aetherColor.useSeries(ctx)),
      this.state.faded,
    );

    const b = this.state.box;
    const baseRadius = box.width(b) / 2;
    const { barWidth } = this.state;

    i.outerRadius = baseRadius - 8;
    i.innerRadius = i.outerRadius - barWidth;

    i.labelRadius = i.outerRadius + 12;
    i.centerPos = box.center(b);

    const labelY = i.centerPos.y + i.labelRadius * Math.sin(START_ANGLE) + 6;

    i.minLabelPos = xy.construct(
      i.centerPos.x + i.labelRadius * Math.cos(START_ANGLE) + LABEL_INWARD_SHIFT,
      labelY,
    );

    i.maxLabelPos = xy.construct(
      i.centerPos.x + i.labelRadius * Math.cos(END_ANGLE) - LABEL_INWARD_SHIFT,
      labelY,
    );

    i.valueTextPos = xy.translateY(i.centerPos, -6);
    i.unitsTextPos = xy.translateY(i.centerPos, box.height(b) / 9);

    const { level } = this.state;
    i.valueFont = theme.fontString(t, { level, weight: 450, variant: "numeric" });
    i.unitsFont = theme.fontString(t, {
      level: text.downLevel(level),
      variant: "numeric",
    });
    i.labelFont = theme.fontString(t, {
      level: text.downLevel(text.downLevel(level)),
      variant: "numeric",
    });
  }

  override afterDelete(): void {
    this.internal.live.cleanup();
  }

  layout({ viewportScale }: LayoutContext): Layout {
    const { internal: i } = this;
    i.live.fade.step();
    const { data: value, unit: units, mismatched } = i.live.source.value();
    const { precision, notation: n } = this.state;
    const { lower, upper } = this.state.bounds;
    // The bounds are in the unit that the source was asked for. With no data, or with a
    // number in another unit, the arc is empty.
    const clampedValue =
      Number.isNaN(value) || mismatched === true
        ? lower
        : bounds.clamp(bounds.construct(this.state.bounds), value);
    const range = upper - lower;
    const valueRatio = range === 0 ? 0 : (clampedValue - lower) / range;
    const { gray } = i.live.theme.colors;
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
      label(
        Number.isNaN(value) ? "" : notation.stringifyNumber(value, precision, n),
        i.valueTextPos,
        i.valueFont,
        gray.l10,
      ),
      label(units ?? this.state.units, i.unitsTextPos, i.unitsFont, gray.l8),
      label(
        math.smartRound(lower, this.state.bounds).toString(),
        i.minLabelPos,
        i.labelFont,
        gray.l7,
      ),
      label(
        math.smartRound(upper, this.state.bounds).toString(),
        i.maxLabelPos,
        i.labelFont,
        gray.l7,
      ),
    ];
    const r = i.outerRadius;
    const ring = box.construct(xy.translate(i.centerPos, { x: -r, y: -r }), {
      width: 2 * r,
      height: 2 * r,
    });
    const drawn = box.bound([
      ring,
      ...labels.map((l) => draw2d.textBox(i.live.renderCtx.text, l)),
    ]);
    return {
      box: viewportScale.box(drawn),
      transform: viewportScale,
      labels,
      valueAngle: START_ANGLE + valueRatio * ANGLE_RANGE,
    };
  }

  draw({ transform, labels, valueAngle }: Layout): void {
    const { internal: i } = this;
    const { gray } = i.live.theme.colors;
    const canvas = i.live.renderCtx.upper2d;
    canvas.setTransform(transform);
    canvas.globalAlpha = i.live.fade.opacity;
    labels.forEach((l) => canvas.text(l));
    canvas.circle({
      stroke: gray.l5,
      radius: { inner: i.innerRadius, outer: i.outerRadius },
      position: i.centerPos,
      angle: { lower: START_ANGLE, upper: END_ANGLE },
      lineCap: "round",
    });
    canvas.circle({
      stroke: i.strokeColor,
      radius: { inner: i.innerRadius, outer: i.outerRadius },
      position: i.centerPos,
      angle: { lower: START_ANGLE, upper: valueAngle },
      lineCap: "round",
    });
  }

  afterDraw(): void {
    this.internal.live.continueFade();
  }
}

export const REGISTRY: aether.ComponentRegistry = { [Gauge.TYPE]: Gauge };

// Copyright 2027 Synnax Labs, Inc.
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
  math,
  scale,
  TimeSpan,
  TimeStamp,
  xy,
} from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { theming } from "@/theming/aether";
import { axis } from "@/vis/axis";
import { card } from "@/vis/card/aether";
import type { draw2d } from "@/vis/draw2d";
import type { line } from "@/vis/line/aether";
import { render } from "@/vis/render";

export const modeZ = z.enum(["one", "two"]);
export type Mode = z.infer<typeof modeZ>;

export const measureStateZ = z.object({
  one: xy.xyZ.nullable(),
  two: xy.xyZ.nullable(),
  mode: modeZ.default("one"),
  color: z
    .union([
      color.colorZ,
      z.object({
        verticalLine: color.colorZ.optional(),
        horizontalLine: color.colorZ.optional(),
        obliqueLine: color.colorZ.optional(),
      }),
    ])
    .optional(),
  strokeWidth: z.number().default(1),
  strokeDash: z.number().default(2),
  /** True when x is a span from a zero, shown as T+ time. */
  relative: z.boolean().default(false),
});

interface InternalState {
  renderCtx: render.Context;
  theme: theme.Theme;
  labelFont: string;
  valueFont: string;
  modeFont: string;
  valueColor: color.Color;
  dataOne: xy.XY | null;
  dataTwo: xy.XY | null;
  clickOne: xy.XY | null;
  clickTwo: xy.XY | null;
  dotColor: color.Color;
  dotColorContrast: color.Color;
}

// A line with no known unit measures in the label of its axis, which often names one.
const unitsOf = ({ units, axisLabel = "" }: line.FindResult): string =>
  units === "" ? axisLabel : units;

interface PointLabelParams {
  pointNumber: number;
  position: xy.XY;
  value: xy.XY;
  units: string;
  bounds: bounds.Bounds;
  toTop: boolean;
  viewRegion: box.Box;
  xDist: TimeSpan;
}

interface PointText {
  point: string;
  x: string;
  y: string;
}

interface PointLabelRowParams {
  region: box.Box;
  label: string;
  value: string;
  labelColor: color.Color;
  yOffset: number;
  leftOffset: number;
}

interface SlopeLabelPositionParams {
  basePos: xy.XY;
  yLabelPos: xy.XY;
  isVeryClose: boolean;
  isHorizontal: boolean;
  xPixelDist: number;
  yPixelDist: number;
}

const measureModeText = (mode: Mode): string => {
  if (mode === "one") return "1";
  return "2";
};

const xLabelColor = (t: theme.Theme) => t.colors.error.z;
const yLabelColor = (t: theme.Theme) => t.colors.secondary.z;
const slopeLabelColor = (t: theme.Theme) => t.colors.gray.l9;

const LABEL_CONTAINER_PADDING = 6;
const LABEL_CONTAINER_HEIGHT = 14;
const LABEL_VALUE_SPACING = 3;

const HOVER_CIRCLE_OUTER_RADIUS = 9;
const HOVER_CIRCLE_INNER_RADIUS = 8;
const HOVER_CIRCLE_STROKE_WIDTH = 2;
const HOVER_CIRCLE_LINE_DASH = 2;

const POINT_CIRCLE_RADIUS_OUTER = 8;
const POINT_CIRCLE_RADIUS_MID = 5;
const POINT_CIRCLE_RADIUS_INNER = 2;
const POINT_CIRCLE_ALPHA_OUTER = 0.5;
const POINT_CIRCLE_ALPHA_MID = 0.8;

const PROXIMITY_THRESHOLD = 50;
const LABEL_OFFSET_VERY_CLOSE_X = 80;
const LABEL_OFFSET_VERY_CLOSE_Y = 30;
const LABEL_OFFSET_VERTICAL_Y = 30;
const LABEL_OFFSET_HORIZONTAL_X = 10;
const LABEL_OFFSET_HORIZONTAL_SLOPE = 35;
const LABEL_OFFSET_VERY_CLOSE_X_DOWN = 40;

const LABEL_OVERLAP_X_THRESHOLD = 100;
const LABEL_OVERLAP_Y_THRESHOLD = 30;

const POINT_LABEL_OFFSET = 15;
const POINT_LABEL_SPACING = 8;

const TIME_FORMAT_THRESHOLD = TimeSpan.milliseconds(10);

// found drops the results of lines with no value at the target.
const found = (results: line.FindResult[]): line.FindResult[] =>
  results.filter((r) => Number.isFinite(r.value.x) && Number.isFinite(r.value.y));

export interface MeasureProps {
  findByXDecimal: (target: number) => line.FindResult[];
  findByXValue: (target: number) => line.FindResult[];
  /** @returns true when a closed break lies between the points one and two. */
  closedBetween: (one: line.FindResult, two: line.FindResult) => boolean;
  region: box.Box;
}

export interface LayoutContext extends render.LayoutContext, MeasureProps {}

// Cached is a point that the measure found, and the click that placed it.
interface Cached {
  data: xy.XY;
  click: xy.XY;
}

/** What the measure draws in a frame, and the points it keeps after the frame. */
export interface Layout {
  region: box.Box;
  /** The value nearest the pointer, or null. */
  hover: line.FindResult | null;
  /** The two points of the measure, or null when it has fewer. */
  points: [line.FindResult, line.FindResult] | null;
  /** True when a closed break lies between the two points. */
  broken: boolean;
  /** The first point to keep, or null to keep the kept one. */
  one: Cached | null;
  /** The second point to keep, or null to keep the kept one. */
  two: Cached | null;
}

/** The pass of the points of a measure and the lines between them, under the legend. */
export const MARKS: render.Pass = { key: "measureMarks", canvas: "upper2d" };
/** The pass of the labels of a measure, over the legend. */
export const CARDS: render.Pass = { key: "measureCards", canvas: "overlay2d" };
const PASSES = [MARKS, CARDS];

/** @returns whether both distances between the points are finite. */
const isMeasurable = ([one, two]: [line.FindResult, line.FindResult]): boolean =>
  Number.isFinite(two.value.x - one.value.x) &&
  Number.isFinite(two.value.y - one.value.y);

export class Measure
  extends aether.Leaf<typeof measureStateZ, InternalState>
  implements render.Element<LayoutContext, Layout>
{
  static readonly TYPE = "measure";
  override schema = measureStateZ;
  readonly passes = PASSES;

  override afterUpdate(ctx: aether.Context): void {
    const t = theming.use(ctx);
    this.internal.theme = t;
    this.internal.renderCtx = render.Context.use(ctx);
    this.internal.labelFont = theme.fontString(t, { level: "small", weight: 500 });
    this.internal.valueFont = theme.fontString(t, {
      level: "small",
      variant: "numeric",
    });
    this.internal.modeFont = theme.fontString(t, { level: "small" });
    this.internal.valueColor = t.colors.gray.l10;
    render.request(ctx, "tool");
    this.internal.dotColor = this.internal.theme.colors.text;
    this.internal.dotColorContrast = this.internal.theme.colors.textInverted;
  }

  override afterDelete(ctx: aether.Context): void {
    render.request(ctx, "layout");
  }

  private lineColor(
    line: "verticalLine" | "horizontalLine" | "obliqueLine",
  ): color.Color {
    const c = this.state.color;
    const lineColor = c == null || color.isColor(c) ? c : c[line];
    return lineColor ?? this.internal.theme.colors.gray.l9;
  }

  private get verticalLineColor(): color.Color {
    return this.lineColor("verticalLine");
  }

  private get horizontalLineColor(): color.Color {
    return this.lineColor("horizontalLine");
  }

  private get obliqueLineColor(): color.Color {
    return this.lineColor("obliqueLine");
  }

  private findPoint(
    props: MeasureProps,
    clickPos: xy.XY,
    cachedData: xy.XY | null,
    cachedClick: xy.XY | null,
    s: scale.XY,
  ): line.FindResult | null {
    const clickChanged = cachedClick != null && !xy.equals(clickPos, cachedClick);

    if (cachedData != null && !clickChanged) {
      const results = found(props.findByXValue(cachedData.x));
      if (results.length > 0)
        return results.sort(
          (a, b) => xy.distance(cachedData, a.value) - xy.distance(cachedData, b.value),
        )[0];
      return null;
    }

    const scaled = s.pos(clickPos);
    const values = found(props.findByXDecimal(scaled.x));
    if (values.length === 0) return null;
    return values.sort(
      (a, b) => xy.distance(scaled, a.position) - xy.distance(scaled, b.position),
    )[0];
  }

  layout(props: LayoutContext): Layout {
    const { region } = props;
    const empty = { region, points: null, broken: false, one: null, two: null };
    const layout: Layout = { ...empty, hover: this.findHover(props) };
    const { one, two } = this.state;
    if (one == null || two == null) return layout;
    const { dataOne, dataTwo, clickOne, clickTwo } = this.internal;
    const s = scale.XY.scale(region).scale(box.DECIMAL);
    const oneResult = this.findPoint(props, one, dataOne, clickOne, s);
    if (oneResult == null) return layout;
    if (clickOne == null || !xy.equals(one, clickOne))
      layout.one = { data: { ...oneResult.value }, click: { ...one } };
    const twoResult = this.findPoint(props, two, dataTwo, clickTwo, s);
    if (twoResult == null) return layout;
    if (clickTwo == null || !xy.equals(two, clickTwo))
      layout.two = { data: { ...twoResult.value }, click: { ...two } };
    layout.points = [oneResult, twoResult];
    layout.broken = props.closedBetween(oneResult, twoResult);
    return layout;
  }

  afterDraw({ one, two }: Layout): void {
    const { internal: i } = this;
    if (one != null) {
      i.dataOne = one.data;
      i.clickOne = one.click;
    }
    if (two != null) {
      i.dataTwo = two.data;
      i.clickTwo = two.click;
    }
  }

  private get upper2d(): draw2d.Canvas {
    return this.internal.renderCtx.upper2d;
  }

  private get overlay2d(): draw2d.Canvas {
    return this.internal.renderCtx.overlay2d;
  }

  private labelWidth(...labels: string[]): number {
    const { renderCtx, labelFont } = this.internal;
    return Math.max(...labels.map((l) => renderCtx.text.width(l, labelFont)));
  }

  private valueWidth(...values: string[]): number {
    const { renderCtx, valueFont } = this.internal;
    return Math.max(...values.map((v) => renderCtx.text.width(v, valueFont)));
  }

  private drawLabelValue(
    label: string,
    value: string,
    position: xy.XY,
    labelColor: (t: theme.Theme) => color.Color,
  ): void {
    const { overlay2d } = this;
    const padding = xy.construct(LABEL_CONTAINER_PADDING);
    const width =
      this.labelWidth(label) + this.valueWidth(value) + padding.x * LABEL_VALUE_SPACING;
    const height = LABEL_CONTAINER_HEIGHT + padding.y * 2;
    const region = box.construct(position, width, height);
    card.draw(overlay2d, this.internal.theme, region);
    overlay2d.text({
      text: label,
      position: xy.translate(box.topLeft(region), padding),
      font: this.internal.labelFont,
      color: labelColor(this.internal.theme),
    });
    overlay2d.text({
      text: value,
      position: xy.translate(box.topRight(region), [-padding.x - 1, padding.y - 1]),
      font: this.internal.valueFont,
      color: this.internal.valueColor,
      justify: "right",
    });
  }

  private drawCombinedDeltaLabel(
    position: xy.XY,
    xValue: string,
    yValue: string,
    slopeValue: string | null,
    viewRegion: box.Box,
    centered: boolean,
  ): void {
    const { theme: t } = this.internal;
    const padding = xy.construct(LABEL_CONTAINER_PADDING);
    const width = this.deltaWidth(
      slopeValue == null ? [xValue, yValue] : [xValue, yValue, slopeValue],
    );
    const lineHeight = LABEL_CONTAINER_HEIGHT;
    const rows = slopeValue == null ? 2 : 3;
    const height = lineHeight * rows + padding.y * 2;

    let region: box.Box;
    if (centered) {
      const centeredPos = xy.translate(position, [-width / 2, -height / 2]);
      region = box.construct(centeredPos, width, height);
    } else {
      region = box.construct(position, width, height);

      // A label past the right of the view region flips to the left.
      if (box.right(region) > box.right(viewRegion)) {
        const flippedPos = xy.translateX(
          position,
          -width - LABEL_OFFSET_VERY_CLOSE_X * 2,
        );
        region = box.construct(flippedPos, width, height);
      }
    }

    card.draw(this.overlay2d, t, region);

    this.drawPointLabelRow({
      region,
      label: "ΔX",
      value: xValue,
      labelColor: t.colors.error.z,
      yOffset: 0,
      leftOffset: 0,
    });

    this.drawPointLabelRow({
      region,
      label: "ΔY",
      value: yValue,
      labelColor: t.colors.secondary.z,
      yOffset: lineHeight,
      leftOffset: 0,
    });

    if (slopeValue == null) return;
    this.drawPointLabelRow({
      region,
      label: "Slope",
      value: slopeValue,
      labelColor: t.colors.gray.l9,
      yOffset: lineHeight * 2,
      leftOffset: 0,
    });
  }

  private drawPointLabelRow(params: PointLabelRowParams): void {
    const { region, label, value, labelColor, yOffset, leftOffset } = params;
    const { overlay2d } = this;
    const padding = xy.construct(LABEL_CONTAINER_PADDING);
    overlay2d.text({
      text: label,
      position: xy.translate(box.topLeft(region), [
        padding.x + leftOffset,
        padding.y + yOffset,
      ]),
      font: this.internal.labelFont,
      color: labelColor,
    });
    overlay2d.text({
      text: value,
      position: xy.translate(box.topRight(region), [
        -padding.x - 1,
        padding.y + yOffset - 1,
      ]),
      font: this.internal.valueFont,
      color: this.internal.valueColor,
      justify: "right",
    });
  }

  // deltaWidth is the width of the card that lists the deltas between the points.
  private deltaWidth(values: string[]): number {
    return (
      this.labelWidth("ΔX", "ΔY", "Slope") +
      this.valueWidth(...values) +
      LABEL_CONTAINER_PADDING * LABEL_VALUE_SPACING
    );
  }

  // pointText is the text of a point's card: its number, and its x and y values.
  private pointText({
    pointNumber,
    value,
    units,
    bounds,
    xDist,
  }: PointLabelParams): PointText {
    const ts = new TimeStamp(value.x);
    const x = this.state.relative
      ? axis.formatRelativeTime(value.x, Number(TimeSpan.MILLISECOND.valueOf()))
      : ts.toString(ts.formatBySpan(xDist), "local");
    const y = `${math.smartRound(value.y, bounds)} ${units}`;
    return { point: `${pointNumber}`, x, y };
  }

  private pointWidth({ point, x, y }: PointText): number {
    return (
      this.labelWidth(point) +
      POINT_LABEL_SPACING +
      this.labelWidth("X", "Y") +
      this.valueWidth(x, y) +
      LABEL_CONTAINER_PADDING * LABEL_VALUE_SPACING
    );
  }

  private drawPointLabel(params: PointLabelParams): void {
    const { position, toTop, viewRegion } = params;
    const { theme: t } = this.internal;
    const text = this.pointText(params);
    const { point: pointText, x: xValue, y: yValue } = text;
    const pointTextWidth = this.labelWidth(pointText);
    const padding = xy.construct(LABEL_CONTAINER_PADDING);
    const width = this.pointWidth(text);
    const lineHeight = LABEL_CONTAINER_HEIGHT;
    const height = lineHeight * 2 + padding.y * 2;

    let yOffset = toTop ? -(height + POINT_LABEL_OFFSET) : POINT_LABEL_OFFSET;
    let region = box.construct(
      xy.translate(position, [-width / 2, yOffset]),
      width,
      height,
    );

    if (
      (toTop && box.top(region) < box.top(viewRegion)) ||
      (!toTop && box.bottom(region) > box.bottom(viewRegion))
    ) {
      yOffset = toTop ? POINT_LABEL_OFFSET : -(height + POINT_LABEL_OFFSET);
      region = box.construct(
        xy.translate(position, [-width / 2, yOffset]),
        width,
        height,
      );
    }

    card.draw(this.overlay2d, t, region);
    this.overlay2d.text({
      text: pointText,
      position: xy.translate(box.topLeft(region), [padding.x, padding.y]),
      font: this.internal.labelFont,
      color: t.colors.gray.l9,
    });

    const labelOffset = pointTextWidth + POINT_LABEL_SPACING;
    this.drawPointLabelRow({
      region,
      label: "X",
      value: xValue,
      labelColor: t.colors.error.z,
      yOffset: 0,
      leftOffset: labelOffset,
    });
    this.drawPointLabelRow({
      region,
      label: "Y",
      value: yValue,
      labelColor: t.colors.secondary.z,
      yOffset: lineHeight,
      leftOffset: labelOffset,
    });
  }

  private drawPointMarker(position: xy.XY, pointColor: color.Color): void {
    const { upper2d } = this;
    upper2d.circle({
      fill: color.setOpacity(pointColor, POINT_CIRCLE_ALPHA_OUTER),
      radius: POINT_CIRCLE_RADIUS_OUTER,
      position,
    });
    upper2d.circle({
      fill: color.setOpacity(pointColor, POINT_CIRCLE_ALPHA_MID),
      radius: POINT_CIRCLE_RADIUS_MID,
      position,
    });
    upper2d.circle({
      fill: color.pickByContrast(
        pointColor,
        this.internal.dotColor,
        this.internal.dotColorContrast,
      ),
      radius: POINT_CIRCLE_RADIUS_INNER,
      position,
    });
  }

  private calculateYLabelPosition(
    basePos: xy.XY,
    isVeryClose: boolean,
    isVertical: boolean,
  ): xy.XY {
    if (isVeryClose) return xy.translateX(basePos, LABEL_OFFSET_VERY_CLOSE_Y);
    if (isVertical) return xy.translateX(basePos, LABEL_OFFSET_VERTICAL_Y);
    return basePos;
  }

  private calculateXLabelPosition(
    basePos: xy.XY,
    isVeryClose: boolean,
    isHorizontal: boolean,
  ): xy.XY {
    if (isVeryClose) return xy.translateY(basePos, LABEL_OFFSET_VERY_CLOSE_X_DOWN);
    if (isHorizontal) return xy.translateY(basePos, LABEL_OFFSET_HORIZONTAL_X);
    return basePos;
  }

  private calculateSlopeLabelPosition(params: SlopeLabelPositionParams): xy.XY {
    const { basePos, yLabelPos, isVeryClose, isHorizontal, xPixelDist, yPixelDist } =
      params;
    if (isVeryClose) return xy.translateX(basePos, LABEL_OFFSET_VERY_CLOSE_X);
    if (isHorizontal) return xy.translateY(basePos, -LABEL_OFFSET_HORIZONTAL_SLOPE);

    const slopeYLabelOverlap =
      Math.abs(basePos.x - yLabelPos.x) < LABEL_OVERLAP_X_THRESHOLD &&
      Math.abs(basePos.y - yLabelPos.y) < LABEL_OVERLAP_Y_THRESHOLD;
    if (slopeYLabelOverlap) {
      if (xPixelDist < yPixelDist)
        return xy.translateY(basePos, -LABEL_OFFSET_HORIZONTAL_SLOPE);
      return xy.translateX(basePos, LABEL_OFFSET_VERY_CLOSE_X);
    }
    return basePos;
  }

  private findHover({
    pointer,
    region,
    findByXDecimal,
  }: LayoutContext): line.FindResult | null {
    if (pointer == null) return null;
    const s = scale.XY.scale(region).scale(box.DECIMAL);
    const scaledPos = s.pos(pointer);
    const res = found(findByXDecimal(scaledPos.x));
    if (res.length === 0) return null;
    return res.sort(
      (a, b) => xy.distance(scaledPos, a.position) - xy.distance(scaledPos, b.position),
    )[0];
  }

  private drawHover(region: box.Box, v: line.FindResult): void {
    const { upper2d } = this;
    const position = scale.XY.scale(box.DECIMAL).scale(region).pos(v.position);
    upper2d.circle({
      stroke: color.setOpacity(v.color, 1),
      strokeWidth: HOVER_CIRCLE_STROKE_WIDTH,
      lineDash: HOVER_CIRCLE_LINE_DASH,
      radius: HOVER_CIRCLE_OUTER_RADIUS,
      position,
    });
    upper2d.circle({
      fill: this.internal.theme.colors.gray.l3,
      radius: HOVER_CIRCLE_INNER_RADIUS,
      position,
    });
    upper2d.text({
      text: measureModeText(this.state.mode),
      position,
      font: this.internal.modeFont,
      color: this.internal.theme.colors.text,
      align: "center",
      justify: "center",
    });
  }

  draw(layout: Layout, { pass }: Pick<render.DrawContext<never>, "pass">): void {
    if (pass === CARDS) return this.drawCards(layout);
    if (layout.hover != null) this.drawHover(layout.region, layout.hover);
    this.drawMarks(layout);
  }

  private drawMarks({ region, points, broken }: Layout): void {
    if (points == null) return;
    const [oneValue, twoValue] = points;
    const { upper2d } = this;
    const { strokeDash, strokeWidth } = this.state;
    const s = scale.XY.scale(box.DECIMAL).scale(region);
    const onePos = s.pos(oneValue.position);
    const twoPos = s.pos(twoValue.position);
    if (!isMeasurable(points)) return;

    upper2d.line({
      start: xy.construct(onePos.x, onePos.y),
      end: xy.construct(onePos.x, twoPos.y),
      stroke: this.verticalLineColor,
      lineDash: strokeDash,
      lineWidth: strokeWidth,
    });

    upper2d.line({
      start: xy.construct(onePos.x, twoPos.y),
      end: xy.construct(twoPos.x, twoPos.y),
      stroke: this.horizontalLineColor,
      lineDash: strokeDash,
      lineWidth: strokeWidth,
    });

    // No line joins data across a closed break, so neither does the oblique line.
    if (!broken)
      upper2d.line({
        start: xy.construct(onePos.x, onePos.y),
        end: xy.construct(twoPos.x, twoPos.y),
        stroke: this.obliqueLineColor,
        lineDash: strokeDash,
        lineWidth: strokeWidth,
      });

    this.drawPointMarker(onePos, oneValue.color);
    this.drawPointMarker(twoPos, twoValue.color);
  }

  private drawCards({ region, points, broken }: Layout): void {
    if (points == null || !isMeasurable(points)) return;
    const [oneValue, twoValue] = points;
    const s = scale.XY.scale(box.DECIMAL).scale(region);
    const onePos = s.pos(oneValue.position);
    const twoPos = s.pos(twoValue.position);

    const xDistRaw = twoValue.value.x - oneValue.value.x;
    const yDistRaw = twoValue.value.y - oneValue.value.y;
    const yDist = Math.abs(yDistRaw);

    const xDist = new TimeSpan(Math.abs(xDistRaw));
    const slope = yDistRaw / new TimeSpan(xDistRaw).seconds;

    const xPixelDist = Math.abs(onePos.x - twoPos.x);
    const yPixelDist = Math.abs(onePos.y - twoPos.y);
    const isHorizontal = yPixelDist < PROXIMITY_THRESHOLD;
    const isVertical = xPixelDist < PROXIMITY_THRESHOLD;
    const isVeryClose =
      xPixelDist < PROXIMITY_THRESHOLD || yPixelDist < PROXIMITY_THRESHOLD;

    const units = unitsOf(oneValue);
    const shared = units === unitsOf(twoValue) ? units : "";
    const delta = math.smartRound(yDist, bounds.construct(yDist));
    const yValue = `${delta} ${shared}`.trimEnd();
    const trunc = xDist.lessThan(TIME_FORMAT_THRESHOLD)
      ? TimeSpan.MICROSECOND
      : TimeSpan.MILLISECOND;
    let xValue = xDist.truncate(trunc).toString();
    if (broken) xValue += " //";
    let slopeValue: string | null = broken
      ? null
      : math.smartRound(slope, bounds.construct(Math.abs(slope))).toString();
    if (slopeValue != null && shared !== "") slopeValue += ` ${shared} / s`;

    const oneIsTop = onePos.y < twoPos.y;
    const onePoint: PointLabelParams = {
      pointNumber: 1,
      position: onePos,
      value: oneValue.value,
      units,
      bounds: oneValue.bounds,
      toTop: oneIsTop,
      viewRegion: region,
      xDist,
    };
    const twoPoint: PointLabelParams = {
      pointNumber: 2,
      position: twoPos,
      value: twoValue.value,
      units: unitsOf(twoValue),
      bounds: twoValue.bounds,
      toTop: !oneIsTop,
      viewRegion: region,
      xDist,
    };

    if (isVeryClose) {
      const centerPos = xy.construct(
        (onePos.x + twoPos.x) / 2,
        (onePos.y + twoPos.y) / 2,
      );

      const padding = LABEL_CONTAINER_PADDING;
      const combinedWidth = this.deltaWidth(
        slopeValue == null ? [xValue, yValue] : [xValue, yValue, slopeValue],
      );
      const combinedHeight =
        LABEL_CONTAINER_HEIGHT * (slopeValue == null ? 2 : 3) + padding * 2;

      const centeredCombinedRegion = box.construct(
        xy.translate(centerPos, [-combinedWidth / 2, -combinedHeight / 2]),
        combinedWidth,
        combinedHeight,
      );

      // The point label regions use the logic of drawPointLabel.
      const oneWidth = this.pointWidth(this.pointText(onePoint));
      const twoWidth = this.pointWidth(this.pointText(twoPoint));
      const pointLabelHeight = LABEL_CONTAINER_HEIGHT * 2 + padding * 2;

      const oneYOffset = oneIsTop
        ? -(pointLabelHeight + POINT_LABEL_OFFSET)
        : POINT_LABEL_OFFSET;
      const oneLabelRegion = box.construct(
        xy.translate(onePos, [-oneWidth / 2, oneYOffset]),
        oneWidth,
        pointLabelHeight,
      );

      const twoYOffset = !oneIsTop
        ? -(pointLabelHeight + POINT_LABEL_OFFSET)
        : POINT_LABEL_OFFSET;
      const twoLabelRegion = box.construct(
        xy.translate(twoPos, [-twoWidth / 2, twoYOffset]),
        twoWidth,
        pointLabelHeight,
      );

      const overlapsOne =
        box.area(box.intersection(centeredCombinedRegion, oneLabelRegion)) > 0;
      const overlapsTwo =
        box.area(box.intersection(centeredCombinedRegion, twoLabelRegion)) > 0;
      const centerFits = !overlapsOne && !overlapsTwo;

      const combinedPos = centerFits
        ? centerPos
        : xy.construct(
            Math.max(onePos.x, twoPos.x) + LABEL_OFFSET_VERY_CLOSE_X,
            (onePos.y + twoPos.y) / 2,
          );

      this.drawCombinedDeltaLabel(
        combinedPos,
        xValue,
        yValue,
        slopeValue,
        region,
        centerFits,
      );
    } else {
      const yLabelPos = this.calculateYLabelPosition(
        xy.construct(onePos.x, (onePos.y + twoPos.y) / 2),
        isVeryClose,
        isVertical,
      );
      this.drawLabelValue("ΔY", yValue, yLabelPos, yLabelColor);

      const xLabelPos = this.calculateXLabelPosition(
        xy.construct((onePos.x + twoPos.x) / 2, twoPos.y),
        isVeryClose,
        isHorizontal,
      );
      this.drawLabelValue("ΔX", xValue, xy.translateX(xLabelPos, -15), xLabelColor);

      if (slopeValue != null) {
        const slopeLabelPos = this.calculateSlopeLabelPosition({
          basePos: xy.construct((onePos.x + twoPos.x) / 2, (onePos.y + twoPos.y) / 2),
          yLabelPos,
          isVeryClose,
          isHorizontal,
          xPixelDist,
          yPixelDist,
        });
        this.drawLabelValue("Slope", slopeValue, slopeLabelPos, slopeLabelColor);
      }
    }

    this.drawPointLabel(onePoint);
    this.drawPointLabel(twoPoint);
  }
}

export const REGISTRY: aether.ComponentRegistry = {
  [Measure.TYPE]: Measure,
};

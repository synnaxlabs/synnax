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
  location,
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
import { line } from "@/vis/line/aether";
import { render } from "@/vis/render";

const TOOLTIP_LIST_OFFSET: xy.XY = xy.construct(12);
const TOOLTIP_LIST_SPACING: number = 3;
const TOOLTIP_LIST_ITEM_HEIGHT: number = 14;
const TOOLTIP_PADDING: xy.XY = xy.construct(6);
// A label past this width fades at its end. The cap matches the legend's.
const LABEL_MAX_REM = 40;
const LABEL_FADE_REM = 2.25;
// The gap between a row's label and its value.
const ROW_GAP = 48;

export const tooltipStateZ = z.object({
  textColor: color.colorZ.optional(),
  backgroundColor: color.colorZ.optional(),
  borderColor: color.colorZ.optional(),
  ruleColor: color.colorZ.optional(),
  ruleStrokeWidth: z.number().default(1),
  ruleStrokeDash: z.number().default(0),
  /** True when x is a span from a zero, shown as T+ time. */
  relative: z.boolean().default(false),
  /** The line nearest the cursor and the x of its value, set by the tooltip. */
  hovered: z.object({ key: z.string(), x: z.number() }).nullable().default(null),
});

export type Hovered = NonNullable<z.infer<typeof tooltipStateZ>["hovered"]>;

// Row is one row of the tooltip list: a heading, or an entry with a value.
interface Row {
  label: string;
  value?: string;
  color?: color.Color;
  bold?: boolean;
}

// byValue sorts high to low, with NaN last.
const byValue = (
  { value: { y: a } }: line.FindResult,
  { value: { y: b } }: line.FindResult,
): number => (a === b ? 0 : Number.isNaN(a) ? 1 : Number.isNaN(b) ? -1 : b - a);

// rows lists the results of each tooltip group under a heading, sorted by value.
// Results with no tooltip group keep their order.
const rows = (results: line.FindResult[], hovered: Hovered | null): Row[] => {
  const entry = (r: line.FindResult, label: string | undefined): Row => ({
    label: label ?? "",
    value: formatValue(r),
    color: r.color,
    bold: r.key === hovered?.key,
  });
  if (!results.some((r) => r.tooltipGroup != null))
    return results.map((r) => entry(r, r.label));
  const groups = new Map<string, line.FindResult[]>();
  results.forEach((r) => {
    const key = r.tooltipGroup ?? r.key;
    groups.set(key, [...(groups.get(key) ?? []), r]);
  });
  return [...groups.values()].flatMap((members) => [
    { label: members[0].label ?? "", bold: true },
    ...[...members].sort(byValue).map((r) => entry(r, r.tooltipLabel)),
  ]);
};

// fit is how many list items fit in height.
const fit = (height: number): number =>
  Math.floor(
    (height - TOOLTIP_PADDING.y * 2 + TOOLTIP_LIST_SPACING) /
      (TOOLTIP_LIST_ITEM_HEIGHT + TOOLTIP_LIST_SPACING),
  );

// capped returns at most max rows, ending with "and N more" when it drops any.
const capped = (all: Row[], max: number): Row[] => {
  if (all.length <= max) return all;
  const kept = all.slice(0, max - 1);
  const dropped = all.slice(max - 1).filter((r) => r.value != null).length;
  return [...kept, { label: `and ${dropped} more` }];
};

interface InternalState {
  render: render.Context;
  theme: theme.Theme;
  labelFont: string;
  boldLabelFont: string;
  valueFont: string;
  boldValueFont: string;
  valueColor: color.Color;
  dotColor: color.Color;
  dotColorContrast: color.Color;
  textColor: color.Color;
  ruleColor: color.Color;
  hintColor: color.Color;
  labelMax: number;
  labelFade: number;
}

export interface TooltipProps {
  findByXDecimal: (position: number) => line.FindResult[];
  /**
   * @returns the values that a closed break at a decimal position across the region
   * hides, or null.
   */
  hiddenAt: (position: number) => bounds.Bounds | null;
  region: box.Box;
}

export interface LayoutContext extends render.LayoutContext, TooltipProps {}

/** What the tooltip shows at the pointer in a frame. */
export interface Layout {
  region: box.Box;
  /** The pointer, or null when the tooltip shows nothing. */
  cursor: xy.XY | null;
  /** The values that a closed break under the pointer hides, or null. */
  hidden: bounds.Bounds | null;
  /** The values of the lines at the pointer, with finite x. */
  values: line.FindResult[];
  hovered: Hovered | null;
}

/** The pass of the line at the pointer and the dots on the lines, under the legend. */
export const MARKS: render.Pass = { key: "tooltipMarks", canvas: "upper2d" };
/** The pass of the list of values, over the legend. */
export const CARDS: render.Pass = { key: "tooltipCards", canvas: "overlay2d" };
const PASSES = [MARKS, CARDS];

// nearest returns the line whose value is nearest the cursor, or null when no value is
// within line.HOVER_DISTANCE.
const nearest = (
  results: line.FindResult[],
  toPixels: scale.XY,
  cursor: xy.XY,
): Hovered | null => {
  let found: line.FindResult | null = null;
  let distance = line.HOVER_DISTANCE;
  for (const r of results) {
    if (!Number.isFinite(r.value.y)) continue;
    const d = Math.abs(toPixels.pos(r.position).y - cursor.y);
    if (d >= distance) continue;
    found = r;
    distance = d;
  }
  return found == null ? null : { key: found.key, x: found.value.x };
};

export class Tooltip
  extends aether.Leaf<typeof tooltipStateZ, InternalState>
  implements render.Element<LayoutContext, Layout>
{
  static readonly TYPE = "tooltip";
  override schema = tooltipStateZ;
  readonly passes = PASSES;

  override afterUpdate(ctx: aether.Context): void {
    const t = theming.use(ctx);
    const { textColor, ruleColor } = this.state;
    const i = this.internal;
    i.theme = t;
    i.labelFont = theme.fontString(t, { level: "small", weight: 500 });
    i.boldLabelFont = theme.fontString(t, { level: "small", weight: 700 });
    i.valueFont = theme.fontString(t, { level: "small", variant: "numeric" });
    i.boldValueFont = theme.fontString(t, {
      level: "small",
      variant: "numeric",
      weight: 700,
    });
    i.valueColor = t.colors.gray.l10;
    i.textColor = textColor ?? t.colors.text;
    i.ruleColor = ruleColor ?? t.colors.gray.l7;
    i.dotColor = t.colors.text;
    i.dotColorContrast = t.colors.textInverted;
    i.hintColor = t.colors.gray.l9;
    i.labelMax = LABEL_MAX_REM * t.sizes.base;
    i.labelFade = LABEL_FADE_REM * t.sizes.base;
    i.render = render.Context.use(ctx);
    render.request(ctx, "tool");
  }

  override afterDelete(ctx: aether.Context): void {
    render.request(ctx, "tool");
  }

  layout({ pointer: cursor, region, hiddenAt, findByXDecimal }: LayoutContext): Layout {
    const none = { region, cursor: null, hidden: null, values: [], hovered: null };
    if (cursor == null) return none;
    const x = scale.XY.scale(region).scale(box.DECIMAL).x.pos(cursor.x);
    const hidden = hiddenAt(x);
    if (hidden != null) return { ...none, cursor, hidden };
    const values = findByXDecimal(x).filter((c) => Number.isFinite(c.value.x));
    const toPixels = scale.XY.scale(box.DECIMAL).scale(region);
    return { ...none, cursor, values, hovered: nearest(values, toPixels, cursor) };
  }

  draw(layout: Layout, { pass }: Pick<render.DrawContext<never>, "pass">): void {
    const { region, cursor, hidden, values } = layout;
    const isCard = pass === CARDS;
    if (cursor == null) return;
    if (hidden != null) {
      if (isCard) this.drawHidden(hidden, region, cursor);
      return;
    }
    const scale_ = scale.XY.scale(box.DECIMAL).scale(region);
    const avgXPosition = values.reduce((p, c) => p + c.position.x, 0) / values.length;
    const rulePosition = scale_.x.pos(avgXPosition);
    if (!bounds.contains(box.xBounds(region), rulePosition)) return;
    if (isCard) return this.drawValues(layout, cursor);

    const { upper2d } = this.internal.render;
    upper2d.rule({
      stroke: this.internal.ruleColor,
      lineWidth: this.state.ruleStrokeWidth,
      lineDash: this.state.ruleStrokeDash,
      direction: "y",
      region,
      position: rulePosition,
    });

    values.forEach((r) => {
      if (!Number.isFinite(r.value.y)) return;
      const position = scale_.pos(r.position);
      upper2d.circle({ fill: color.setOpacity(r.color, 0.5), radius: 8, position });
      upper2d.circle({ fill: color.setOpacity(r.color, 0.8), radius: 5, position });
      upper2d.circle({
        fill: color.pickByContrast(
          r.color,
          this.internal.dotColor,
          this.internal.dotColorContrast,
        ),
        radius: 2,
        position,
      });
    });
  }

  // drawValues lists the time and the value of each line at the pointer.
  private drawValues({ region, values, hovered }: Layout, cursor: xy.XY): void {
    const avgX = values.reduce((p, c) => p + c.value.x, 0) / values.length;
    const timeValue = this.state.relative
      ? axis.formatRelativeTime(avgX, MILLISECOND)
      : new TimeStamp(avgX).toString("preciseDate", "local");
    // The time heading takes one item, and "and N more" always fits.
    const maxRows = Math.max(1, fit(box.height(region)) - 1);
    const listed = capped(rows(values, hovered), maxRows);
    this.drawList([{ label: "Time", value: timeValue }, ...listed], region, cursor);
  }

  afterDraw({ hovered }: Layout): void {
    const prev = this.state.hovered;
    if (prev?.key === hovered?.key && prev?.x === hovered?.x) return;
    this.setState((p) => ({ ...p, hovered }));
  }

  // drawHidden lists the values that a closed break hides.
  private drawHidden(hidden: bounds.Bounds, region: box.Box, cursor: xy.XY): void {
    const start = new TimeStamp(hidden.lower);
    const end = new TimeStamp(hidden.upper);
    const span = new TimeSpan(hidden.upper - hidden.lower);
    const now = TimeStamp.now();
    const listed: Row[] = [
      { label: "Hidden", value: span.toString("semantic"), bold: true },
      { label: "From", value: start.toString("dateTime", "local", now) },
      { label: "To", value: end.toString("dateTime", "local", now) },
      { label: "Click to show", color: this.internal.hintColor },
    ];
    this.drawList(listed, region, cursor);
  }

  private labelFont(r: Row): string {
    return r.bold === true ? this.internal.boldLabelFont : this.internal.labelFont;
  }

  private valueFont(r: Row): string {
    return r.bold === true ? this.internal.boldValueFont : this.internal.valueFont;
  }

  // rowWidth is the width of a row's text: its label, up to the fade width, then its
  // value.
  private rowWidth(r: Row): number {
    const { text } = this.internal.render;
    const label = Math.min(
      text.width(r.label, this.labelFont(r)),
      this.internal.labelMax,
    );
    return r.value == null ? label : label + text.width(r.value, this.valueFont(r));
  }

  // drawList draws rows in a list next to the cursor, as wide as its widest row.
  private drawList(listed: Row[], region: box.Box, cursor: xy.XY): void {
    const { render: r, labelMax, labelFade } = this.internal;
    const { overlay2d } = r;
    const width = Math.max(...listed.map((row) => this.rowWidth(row)));
    const relativePosition = scale.XY.scale(region).scale(box.DECIMAL).pos(cursor);
    const root = { ...location.TOP_LEFT };
    if (relativePosition.x > 0.6) root.x = "right";
    if (relativePosition.y > 0.6) root.y = "bottom";
    card.list(overlay2d, this.internal.theme, {
      root,
      offset: TOOLTIP_LIST_OFFSET,
      length: listed.length,
      padding: TOOLTIP_PADDING,
      itemHeight: TOOLTIP_LIST_ITEM_HEIGHT,
      spacing: TOOLTIP_LIST_SPACING,
      width: width + ROW_GAP,
      position: cursor,
      bound: region,
      draw: (i, b) => {
        const row = listed[i];
        overlay2d.text({
          position: box.topLeft(b),
          text: row.label,
          font: this.labelFont(row),
          color: row.color ?? this.internal.textColor,
          fade: { width: labelMax, length: labelFade },
        });
        if (row.value == null) return;
        overlay2d.text({
          position: xy.translateY(box.topRight(b), -1),
          text: row.value,
          font: this.valueFont(row),
          color: this.internal.valueColor,
          justify: "right",
        });
      },
    });
  }
}

const MILLISECOND = 1e6;

const formatNumber = ({ value: { y }, bounds }: line.FindResult): string => {
  if (y === Infinity) return "∞";
  if (y === -Infinity) return "-∞";
  return math.smartRound(y, bounds).toString();
};

const formatValue = (result: line.FindResult): string =>
  `${formatNumber(result)} ${result.units}`.trimEnd();

export const REGISTRY: aether.ComponentRegistry = {
  [Tooltip.TYPE]: Tooltip,
};

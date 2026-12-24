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
  border,
  bounds,
  box,
  color,
  location,
  notation,
  type scale,
  text,
  type TimeSpan,
  TimeStamp,
  xy,
} from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { telem } from "@/telem/aether";
import { theming } from "@/theming/aether";
import type { draw2d } from "@/vis/draw2d";
import { fade } from "@/vis/fade/aether";
import { render } from "@/vis/render";
import { sparkline } from "@/vis/sparkline/aether";
import { staleness } from "@/vis/staleness/aether";
import { RecentWidth } from "@/vis/value/aether/recentWidth";

const FILL_TEXT_OPTIONS: draw2d.FillTextOptions = { useAtlas: true };
// How far left of the digits the negative sign draws, as a multiple of the font height.
const NEGATIVE_SIGN_OFFSET = 0.6;

// Below this contrast against the background a color is illegible and gets swapped for
// a legible gray.
const MIN_LEGIBLE_CONTRAST = 1.5;

// The most space between the room of a text at the top or bottom and the edge there.
const MAX_TEXT_INSET = 5;

const NOOP_COLOR_SOURCE_TYPE = telem.noopColorSourceSpec.type;

const missingZ = z.enum(["samples", "numbers"]);

export type Missing = z.infer<typeof missingZ>;

const valueState = staleness.stateZ.extend({
  ...fade.stateZ.shape,
  // stalenessColor is the text color while the value is stale. Absent, the text keeps
  // its color.
  stalenessColor: color.colorZ.optional(),
  box: box.box,
  telem: telem.stringSourceSpecZ.default(telem.noopStringSourceSpec),
  backgroundTelem: telem.colorSourceSpecZ.default(telem.noopColorSourceSpec),
  level: text.levelZ.default("p"),
  color: color.colorZ.optional(),
  precision: z.number().default(2),
  minWidth: z.number().default(60),
  width: z.number().optional(),
  notation: notation.notationZ.default("standard"),
  location: location.xy.default({ x: "left", y: "center" }),
  // clip restricts canvas drawing to the configured box. Use when the
  // host can't grow to fit the natural text width (e.g. a table cell);
  // overflow gets truncated at the cell edge instead of bleeding past.
  clip: z.boolean().default(false),
  // borderRadius rounds the clip region and the background, in px. Set it when the
  // host has rounded corners, so the background fill does not square them off.
  borderRadius: border.crudeRadiusZ.optional(),
  // placeholder shows in the theme's rest gray while the value is empty. It draws from
  // the number atlas, so it holds only the characters that a number can.
  placeholder: z.string().default(""),
  // group draws the number and its units as one group in the middle of the box, with
  // the decimal point held still. It takes the place of minWidth and the x of location.
  group: z
    .object({
      // width is the width of the host for the number and its units. Absent holds the
      // ends of range, or four digits with no range.
      width: z.number().optional(),
      // range is where the number stays, when it is known.
      range: bounds.boundsZ<number>().optional(),
      units: z.string().default(""),
      // sample is the number that telem formats. With it, a number too wide for width
      // drops decimals before the host widens.
      sample: telem.numberSourceSpecZ.optional(),
    })
    .optional(),
  // sparkline draws the recent samples of the value beside it or behind it. It takes no
  // group.
  sparkline: sparkline.stateZ.optional(),
  // groupWidth is the width that a group asks its host for.
  groupWidth: z.number().optional(),
  // missing reports why the sparkline has no line after its read: the channel has no
  // samples, or it has only NaN.
  missing: missingZ.optional(),
});

type GroupState = NonNullable<z.infer<typeof valueState>["group"]>;

/** Where a group draws its number, from the left of its host. */
interface Group {
  text: string;
  x: number;
  /** The width of the host, which grows past the one it has to hold the group. */
  groupWidth: number;
  /** The part of the host left of the units. */
  width: number;
}

const PASSES = [render.UPPER_2D];

const UNITS_WEIGHT = 400;

// How many digits a group with no width and no range holds, decimals included.
const DIGITS = 4;

// widestOf returns a text as wide as a number needs in a group with no width. A number
// inside a range can have a longer exponent than its ends, so only the standard
// notation reads the range.
const widestOf = (
  precision: number,
  n: notation.Notation,
  range?: bounds.Bounds,
): string => {
  if (n === "scientific") return notation.stringifyNumber(8e-88, precision, n);
  if (n === "engineering") return notation.stringifyNumber(888e-87, precision, n);
  if (range != null) {
    const ends = [range.lower, range.upper].map((v) =>
      unsigned(notation.stringifyNumber(v, precision, n)).replace(/\d/g, "8"),
    );
    return ends[0].length > ends[1].length ? ends[0] : ends[1];
  }
  const whole = Number("8".repeat(Math.max(1, DIGITS - precision)));
  return notation.stringifyNumber(whole, precision, n);
};

// The whole part, the decimals with their point, and the exponent of a shown number.
const NUMBER_PARTS = /^([^.ᴇ]*)([^ᴇ]*)(.*)$/;

const unsigned = (text: string): string => (text[0] === "-" ? text.slice(1) : text);

/** What a view gives a value to lay out. */
interface LayoutContext extends render.LayoutContext {
  /** Maps the coordinates of the value's box to canvas pixels. */
  viewportScale: scale.XY;
}

interface Layout extends render.BoxedLayout {
  transform: scale.XY;
  /** The value without its negative sign. */
  text: string;
  negative: boolean;
  position: xy.XY;
  fontHeight: number;
  color: color.Color;
  background: {
    region: box.Box;
    color: color.Color;
    radius?: border.CrudeRadius;
  } | null;
  clip: { region: box.Box; radius?: border.CrudeRadius } | null;
  sparkline: sparkline.Layout | null;
  /** The width that the value asks main for after this frame. */
  width: number;
  groupWidth?: number;
  /** Why the sparkline has no line. Undefined while it has one, or is absent. */
  missing?: Missing;
}

// nextWidth returns the width that a value needs to hold required. It grows at once and
// shrinks only when it is a line too wide, so a changing value does not resize its
// symbol in each frame.
const nextWidth = (
  current: number | undefined,
  required: number,
  minWidth: number,
  fontHeight: number,
): number => {
  const fit = Math.max(required, minWidth);
  if (
    current == null ||
    current + fontHeight * 0.5 < required ||
    (minWidth > required && current !== minWidth) ||
    current - fontHeight > required
  )
    return fit;
  return current;
};

interface InternalState {
  fade: fade.Fade;
  theme: theme.Theme;
  renderCtx: render.Context;
  telem: telem.StringSource;
  stopListening?: () => void;
  backgroundTelem: telem.ColorSource;
  stopListeningBackground?: () => void;
  requestRender: render.Requestor;
  textColor: color.Color;
  fontString: string;
  staleness: staleness.Registration;
  sample: telem.NumberSource;
  unitsWidth: number;
  // A text as wide as a group with no width holds.
  widest: string;
  // The room that recent numbers took on each side of their decimals.
  recentWhole: RecentWidth;
  recentExponent: RecentWidth;
  sparkline?: sparkline.Sparkline;
  // Lays the group out again when a held width expires, as data may have stopped.
  release?: ReturnType<typeof setTimeout>;
}

export class Value
  extends aether.Leaf<typeof valueState, InternalState>
  implements render.Element<LayoutContext, Layout | null>
{
  static readonly TYPE = "value";
  static readonly z = valueState;
  override schema = Value.z;
  readonly passes = PASSES;

  override afterUpdate(ctx: aether.Context): void {
    const { internal: i } = this;
    i.fade ??= new fade.Fade();
    i.fade.update(this.state.faded);
    i.renderCtx = render.Context.use(ctx);
    i.theme = theming.use(ctx);
    i.requestRender = render.useRequestor(ctx, this.key);

    i.telem = telem.useSource(ctx, this.state.telem, i.telem);
    i.staleness = staleness.useStateRegistration(ctx, i.staleness, this, i.telem, () =>
      i.requestRender("data"),
    );
    i.stopListening?.();
    i.stopListening = i.telem.onChange(() => {
      i.staleness.received();
      i.requestRender("data");
    });
    i.fontString = theme.fontString(i.theme, {
      level: this.state.level,
      variant: "numeric",
    });
    const { group } = this.state;
    i.sample = telem.useSource(
      ctx,
      group?.sample ?? telem.noopNumericSourceSpec,
      i.sample,
    );
    i.unitsWidth = this.measureUnits(group?.units ?? "");
    i.widest = widestOf(this.state.precision, this.state.notation, group?.range);
    i.recentWhole ??= new RecentWidth();
    i.recentExponent ??= new RecentWidth();
    i.backgroundTelem = telem.useSource(
      ctx,
      this.state.backgroundTelem,
      i.backgroundTelem,
    );
    i.stopListeningBackground?.();
    i.stopListeningBackground = i.backgroundTelem.onChange(() =>
      i.requestRender("data"),
    );
    if (this.state.sparkline == null) {
      i.sparkline?.cleanup();
      i.sparkline = undefined;
    } else {
      i.sparkline ??= new sparkline.Sparkline();
      i.sparkline.update(ctx, this.state.sparkline, () => i.requestRender("data"));
    }
    i.requestRender("layout");
  }

  override afterDelete(): void {
    const { internal: i } = this;
    clearTimeout(i.release);
    i.stopListening?.();
    i.stopListeningBackground?.();
    i.staleness?.cleanup();
    i.telem.cleanup?.();
    i.sample.cleanup?.();
    i.backgroundTelem.cleanup?.();
    i.sparkline?.cleanup();
    i.requestRender("layout");
  }

  get box(): box.Box {
    return this.state.box;
  }

  private get missing(): Missing | undefined {
    if (!this.internal.sparkline?.empty) return undefined;
    return this.state.received ? "numbers" : "samples";
  }

  private get fontHeight(): number {
    const { theme } = this.internal;
    return theme.typography[this.state.level].size * theme.sizes.base;
  }

  private getTextColor(): color.Color {
    const { theme } = this.internal;
    const { stale, stalenessColor } = this.state;
    if (stale && stalenessColor != null) return stalenessColor;

    // gray.l0 is the background the text renders on; gray.l11 is the
    // high-contrast end of the scale, legible against it in both themes.
    const background = theme.colors.gray.l0;
    const legible = theme.colors.gray.l11;
    // Honor an explicit color unless it's illegible against the background.
    const c = this.state.color;
    if (c == null || color.contrast(background, c) < MIN_LEGIBLE_CONTRAST)
      return legible;
    return c;
  }

  private textWidth(text: string): number {
    const { renderCtx, fontString } = this.internal;
    return renderCtx.text.dimensions(text, fontString, FILL_TEXT_OPTIONS).width;
  }

  // measureUnits returns the width of the units and the space before them.
  private measureUnits(units: string): number {
    if (units.length === 0) return 0;
    const { renderCtx, theme: t } = this.internal;
    const level = text.downLevel(this.state.level);
    const font = theme.fontString(t, { level, weight: UNITS_WEIGHT });
    return renderCtx.text.width(units, font) + t.sizes.base;
  }

  // groupEdge is the least space on each side of a group. It holds a negative sign with
  // a gap beside it. A range with no negative number needs no gap, only the room for
  // the sign of a number outside it.
  private get groupEdge(): number {
    const { base } = this.internal.theme.sizes;
    const range = this.state.group?.range;
    const sign = Math.floor(this.fontHeight * NEGATIVE_SIGN_OFFSET);
    if (range != null && range.lower >= 0)
      return Math.max(Math.round(base * 1.5), sign);
    return Math.max(base * 2, Math.ceil(this.textWidth("-") + base / 2), sign);
  }

  private get defaultGroupWidth(): number {
    const { widest, unitsWidth } = this.internal;
    return Math.ceil(this.textWidth(widest) + 2 * this.groupEdge + unitsWidth);
  }

  // slot returns the room that text takes when it holds the room of the longest recent
  // whole part and exponent, and how far into it text starts.
  private slot(text: string, now: TimeStamp): { lead: number; width: number } {
    const { recentWhole, recentExponent } = this.internal;
    const [, whole, decimals, exponent] = NUMBER_PARTS.exec(text) ?? ["", text, "", ""];
    const wholeWidth = this.textWidth(whole);
    const most = recentWhole.push(wholeWidth, now);
    const tail = recentExponent.push(this.textWidth(exponent), now);
    this.scheduleRelease(most.expiresIn);
    this.scheduleRelease(tail.expiresIn);
    return {
      lead: most.width - wholeWidth,
      width: most.width + this.textWidth(decimals) + tail.width,
    };
  }

  // One timer is enough: the layout it asks for sets the next while a width is held.
  private scheduleRelease(expiresIn?: TimeSpan): void {
    const { internal: i } = this;
    if (expiresIn == null || i.release != null) return;
    i.release = setTimeout(() => {
      i.release = undefined;
      i.requestRender("data");
    }, Math.ceil(expiresIn.milliseconds));
  }

  private layoutGroup(
    { width, sample }: GroupState,
    full: string,
    empty: boolean,
  ): Group {
    const { unitsWidth, sample: source } = this.internal;
    const { precision, notation: n } = this.state;
    const edge = this.groupEdge;
    const total = width ?? this.defaultGroupWidth;
    const now = TimeStamp.now();
    let text = full;
    let slot = empty
      ? { lead: 0, width: this.textWidth(text) }
      : this.slot(unsigned(text), now);
    if (width != null && sample != null && !empty) {
      const room = total - 2 * edge - unitsWidth;
      for (let p = precision - 1; p >= 0 && slot.width > room; p--) {
        text = notation.stringifyNumber(source.value().data, p, n);
        slot = this.slot(unsigned(text), now);
      }
    }
    const side = Math.max(edge, (total - slot.width - unitsWidth) / 2);
    const left = side + slot.width;
    const groupWidth = Math.max(total, Math.ceil(left + unitsWidth + side));
    return {
      text,
      x: side + slot.lead,
      groupWidth,
      width: unitsWidth > 0 ? Math.ceil(left) : groupWidth,
    };
  }

  layout({ viewportScale }: LayoutContext): Layout | null {
    this.internal.fade.step();
    const { renderCtx, telem, backgroundTelem, fontString, theme } = this.internal;
    const { location, box: b, group: groupState } = this.state;
    if (box.areaIsZero(b)) return null;
    const topLeft = box.topLeft(b);
    let text = telem.value().data;
    const empty = text.length === 0;
    if (empty) text = this.state.placeholder;
    const group = groupState == null ? null : this.layoutGroup(groupState, text, empty);
    if (group != null) ({ text } = group);
    const negative = !empty && text[0] === "-";
    if (negative) text = unsigned(text);
    const fontHeight = this.fontHeight;
    const dims = renderCtx.text.dimensions(text, fontString, FILL_TEXT_OPTIONS);
    const width =
      group?.width ??
      nextWidth(
        this.state.width,
        dims.width + theme.sizes.base * 2 + fontHeight,
        this.state.minWidth,
        fontHeight,
      );
    const offset = { ...xy.ZERO };
    // The side of the text holds a negative sign.
    const side = 6 + fontHeight * 0.75;
    if (group != null) offset.x = group.x;
    else if (location.x === "left") offset.x = side;
    else if (location.x === "center") offset.x = box.width(b) / 2 - dims.width / 2;
    else offset.x = box.width(b) - dims.width - side;
    const height = box.height(b);
    // The room of the text above and below its digits. A box with less centers it.
    const room = fontHeight + theme.sizes.base * 2;
    const middle = Math.min(MAX_TEXT_INSET, (height - room) / 2) + room / 2;
    if (location.y === "top") offset.y = middle;
    else if (location.y === "bottom") offset.y = height - middle;
    else offset.y = height / 2;
    offset.y += dims.height / 2;
    const background: Layout["background"] =
      this.state.backgroundTelem.type === NOOP_COLOR_SOURCE_TYPE
        ? null
        : {
            region: b,
            color: backgroundTelem.value().data,
            radius: this.state.borderRadius,
          };
    const position = xy.translate(topLeft, offset);
    const clip = this.state.clip
      ? { region: b, radius: this.state.borderRadius }
      : null;
    const plot = this.internal.sparkline?.layout({
      box: b,
      number: { width, height: room },
      location,
      precision: this.state.precision,
      notation: this.state.notation,
      pixel: 1 / renderCtx.dpr,
    });
    return {
      box: viewportScale.box(
        plot != null
          ? b
          : this.drawnBox(text, negative, position, fontHeight, background, clip),
      ),
      transform: viewportScale,
      text,
      negative,
      position,
      fontHeight,
      color: empty ? theme.colors.gray.l9 : this.getTextColor(),
      background,
      clip,
      sparkline: plot ?? null,
      width,
      groupWidth: group?.groupWidth,
      missing: this.missing,
    };
  }

  // drawnBox returns a box that holds every pixel that draw paints, in the units of the
  // value's box.
  private drawnBox(
    text: string,
    negative: boolean,
    position: xy.XY,
    fontHeight: number,
    background: Layout["background"],
    clip: Layout["clip"],
  ): box.Box {
    const { renderCtx, fontString } = this.internal;
    const textBox = (value: string, at: xy.XY): box.Box =>
      renderCtx.text.box(value, fontString, at, FILL_TEXT_OPTIONS);
    const parts = [textBox(text, position)];
    if (negative)
      parts.push(
        textBox("-", xy.translateX(position, -fontHeight * NEGATIVE_SIGN_OFFSET)),
      );
    if (background != null) parts.push(background.region);
    const drawn = box.bound(parts);
    return clip == null ? drawn : box.intersection(drawn, clip.region);
  }

  /** The text style that a draw sets, so a parent can set it once for many values. */
  textStyle(): draw2d.TextStyle {
    return {
      font: this.internal.fontString,
      textAlign: "left",
      textBaseline: "alphabetic",
      fillStyle: color.hex(this.getTextColor()),
    };
  }

  draw(layout: Layout | null): void {
    if (layout == null) return;
    const { position, fontHeight, background, clip } = layout;
    const canvas = this.internal.renderCtx.upper2d;
    canvas.setTransform(layout.transform);
    canvas.globalAlpha = this.internal.fade.opacity;
    if (clip != null) canvas.scissor(clip.region, xy.ZERO, clip.radius);
    canvas.font = this.internal.fontString;
    canvas.textAlign = "left";
    canvas.textBaseline = "alphabetic";
    if (background != null) {
      const { region, radius } = background;
      const release = radius == null ? null : canvas.scissor(region, xy.ZERO, radius);
      canvas.fillStyle = color.hex(fade.ink(background.color, this.state.faded));
      canvas.fillRect(
        ...xy.couple(box.topLeft(region)),
        box.width(region),
        box.height(region),
      );
      release?.();
    }
    if (layout.sparkline != null)
      this.internal.sparkline?.draw(
        canvas,
        layout.sparkline,
        this.state.box,
        this.internal.fade.opacity,
        this.state.stale,
      );
    canvas.fillStyle = color.hex(fade.ink(layout.color, this.state.faded));
    // A negative sign draws apart from the digits, so the first digit stays in place
    // for any sign.
    if (layout.negative)
      canvas.fillText(
        "-",
        ...xy.couple(xy.translateX(position, -fontHeight * NEGATIVE_SIGN_OFFSET)),
        FILL_TEXT_OPTIONS,
      );
    canvas.fillText(layout.text, ...xy.couple(position), FILL_TEXT_OPTIONS);
  }

  afterDraw(layout: Layout | null): void {
    if (layout == null) return;
    if (this.internal.fade.easing) this.internal.requestRender("tool");
    const { width, groupWidth, missing } = layout;
    const { state } = this;
    if (
      width === state.width &&
      groupWidth === state.groupWidth &&
      missing === state.missing
    )
      return;
    this.setState((p) => ({ ...p, width, groupWidth, missing }));
  }
}

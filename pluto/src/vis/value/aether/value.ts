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
  type TimeSpan,
  TimeStamp,
  xy,
} from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { telem } from "@/telem/aether";
import { text } from "@/text/aether";
import { command } from "@/vis/command/aether";
import type { draw2d } from "@/vis/draw2d";
import { fade } from "@/vis/fade/aether";
import { live } from "@/vis/live/aether";
import { render } from "@/vis/render";
import { sparkline } from "@/vis/sparkline/aether";
import { RecentWidth } from "@/vis/value/aether/recentWidth";
import { unitsLook } from "@/vis/value/aether/sizes";

const FILL_TEXT_OPTIONS: draw2d.FillTextOptions = { useAtlas: true };
// How far left of the digits the negative sign draws, as a multiple of the font height.
const NEGATIVE_SIGN_OFFSET = 0.6;

// Below this contrast against what is behind it, a color is illegible and gets swapped
// for a legible gray.
const MIN_LEGIBLE_CONTRAST = 1.5;

// The most space between the room of a text at the top or bottom and the edge there.
const MAX_TEXT_INSET = 5;

// The least space between a number and the footer under it, in pixels.
const FOOTER_GAP = 2;

// askedZ is what a field asked a device for last.
const askedZ = z.object({
  value: z.number(),
  // sends is how many values the field has sent. A rise marks a new request.
  sends: z.number(),
});

// sentZ is the value that a person sent last from a control.
const sentZ = z.object({
  value: z.number().nullable(),
  sends: z.number(),
  waits: z.boolean(),
});

const missingZ = z.enum(["samples", "numbers"]);

export type Missing = z.infer<typeof missingZ>;

const valueState = live.stateZ.extend({
  // stalenessColor is the text color while the value is stale. Absent, the text keeps
  // its color.
  stalenessColor: color.colorZ.optional(),
  box: box.box,
  telem: telem.numberSourceSpecZ,
  // look is how the number draws. With no color, it takes one that reads on the fill.
  look: text.lookZ.default(text.UNLOADED),
  // fill is the color that the host draws behind the text. Absent, the text draws on
  // the theme's background.
  fill: color.colorZ.optional(),
  precision: z.number().default(2),
  minWidth: z.number().default(60),
  width: z.number().optional(),
  notation: notation.notationZ.default("standard"),
  location: location.xy.default({ x: "left", y: "center" }),
  // side is the space from a side of the box to the digits of a number there, in px. It
  // holds a negative sign. Absent, it follows the height of the text.
  side: z.number().optional(),
  // clip restricts canvas drawing to the configured box. Use when the
  // host can't grow to fit the natural text width (e.g. a table cell);
  // overflow gets truncated at the cell edge instead of bleeding past.
  clip: z.boolean().default(false),
  // footer is the height at the bottom of the box that the host draws in, in px. A
  // number in the middle or at the top is level with the number of a box with no footer
  // while it clears the footer.
  footer: z.number().default(0),
  // borderRadius rounds the clip region, in px. Set it when the host has rounded
  // corners, so a sparkline does not square them off.
  borderRadius: border.crudeRadiusZ.optional(),
  // placeholder shows in the quiet color of the fill while the value is empty. It draws
  // from the number atlas, so it holds only the characters that a number can.
  placeholder: z.string().default(""),
  // group draws the number and its units as one, with the decimal point held still. It
  // takes the place of minWidth.
  group: z
    .object({
      // width is the width of the host for the number and its units. A number too wide
      // for it drops decimals before the host widens. Absent holds the ends of range,
      // or four digits with no range.
      width: z.number().optional(),
      // range is where the number stays, when it is known.
      range: bounds.boundsZ<number>().optional(),
      // units is the text after the number until a sample says its unit.
      units: z.string().default(""),
      // optional draws the group only when unitsRequired is true.
      optional: z.boolean().default(false),
    })
    .optional(),
  // asked draws a check after the value while the device reports what it was asked for.
  // It is absent while a person types another value.
  asked: askedZ.optional(),
  // sent is the value that a person sent last from the control that this value belongs
  // to. Absent, the value waits for nothing.
  sent: sentZ.optional(),
  // wait is what the control shows of sent.
  wait: command.waitZ.default("idle"),
  // sparkline draws the recent samples of the value beside it or behind it.
  sparkline: sparkline.stateZ.optional(),
  // groupWidth is the width that a group asks its host for.
  groupWidth: z.number().optional(),
  // units is the text that belongs after the number, as the last sample says it. Absent
  // before a sample arrives.
  units: z.string().optional(),
  // unitsRequired is true when the number is not in the unit of its channel, so a host
  // with little room still shows the units.
  unitsRequired: z.boolean().default(false),
  // missing reports why the sparkline has no line after its read: the channel has no
  // samples, or it has only NaN.
  missing: missingZ.optional(),
  // gutter is the width at the right of the sparkline that its marks take, in px.
  gutter: z.number().default(0),
});

type GroupState = NonNullable<z.infer<typeof valueState>["group"]>;

/** Where a group draws its number, from the left of its host. */
interface Group {
  text: string;
  x: number;
  /** The width that the number, its units, and the space around them take. */
  room: number;
  /** The width of the host, which grows past the one it has to hold the group. */
  groupWidth: number;
  /** The part of the host left of the units. */
  width: number;
  /** Where the number and its units end. */
  end: number;
}

const PASSES = [render.UPPER_2D];

// How many digits a group with no width and no range holds, decimals included.
const DIGITS = 4;

/**
 * @returns a text as wide as a number needs, or as wide as four digits need when it has
 * no range. A number inside a range can have a longer exponent than its ends, so only
 * the standard notation reads the range.
 */
export const widestOf = (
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

/**
 * @returns a value with all its decimals, or an empty string for NaN. Other programs
 * read it as a number, so an exponent has a plain E.
 */
export const textOf = (
  value: number,
  precision?: number,
  n?: notation.Notation,
): string =>
  Number.isNaN(value)
    ? ""
    : notation
        .stringifyNumber(
          value,
          precision ?? valueState.shape.precision.parse(undefined),
          n ?? valueState.shape.notation.parse(undefined),
        )
        .replace("ᴇ", "E");

/** What sets the room that {@link groupEdge} returns, in px. */
export interface GroupEdgeOptions {
  /** The base size of the theme. */
  base: number;
  fontHeight: number;
  /** The width of a negative sign. */
  signWidth: number;
  /** Where the number stays, when it is known. */
  range?: bounds.Bounds;
}

/**
 * @returns the least space on each side of a number and its units. It holds a negative
 * sign with a gap beside it. A range with no negative number needs no gap, only the
 * room for the sign of a number outside it.
 */
export const groupEdge = ({
  base,
  fontHeight,
  signWidth,
  range,
}: GroupEdgeOptions): number => {
  const sign = Math.floor(fontHeight * NEGATIVE_SIGN_OFFSET);
  if (range != null && range.lower >= 0) return Math.max(Math.round(base * 1.5), sign);
  return Math.max(base * 2, Math.ceil(signWidth + base / 2), sign);
};

/** What sets the place that {@link middleOf} returns, in px. */
export interface MiddleOptions {
  y: location.XY["y"];
  /** The height of the box, with the footer. */
  height: number;
  /** The height at the bottom of the box that the host draws in. */
  footer: number;
  /** The size of the font. */
  fontHeight: number;
  /** The height of a digit. */
  digitHeight: number;
  /** The base size of the theme. */
  base: number;
}

/**
 * @returns how far the middle of a number is from the top of its box. A host that shows
 * a text beside numbers puts the middle of the text there, so all of them are level.
 */
export const middleOf = ({
  y,
  height,
  footer,
  fontHeight,
  digitHeight,
  base,
}: MiddleOptions): number => {
  // The room of the number above and below its digits. A box with less centers it.
  const room = fontHeight + base * 2;
  const inset = (within: number): number =>
    Math.min(MAX_TEXT_INSET, (within - room) / 2) + room / 2;
  const free = height - footer;
  if (y === "bottom") return free - inset(free);
  const level = y === "top" ? inset(height) : height / 2;
  const lowest = free - (footer > 0 ? FOOTER_GAP : 0) - digitHeight / 2;
  return Math.min(level, Math.max(lowest, digitHeight / 2));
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
  clip: { region: box.Box; radius?: border.CrudeRadius } | null;
  /** Where the check draws. Null while the value is not what was asked for. */
  check: box.Box | null;
  sparkline: sparkline.Layout | null;
  /** The width that the value asks main for after this frame. */
  width: number;
  groupWidth?: number;
  units?: string;
  unitsRequired: boolean;
  /** Why the sparkline has no line. Undefined while it has one, or is absent. */
  missing?: Missing;
  /** The width at the right of the sparkline that its marks take. */
  gutter: number;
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
  live: live.Live<number>;
  // The color of the text while the value is not stale.
  textColor: color.Color;
  fontString: string;
  // The units that unitsWidth measures. Undefined before the first group.
  units?: string;
  unitsWidth: number;
  // A text as wide as a group with no width holds.
  widest: string;
  // The room that recent numbers took on each side of their decimals.
  recentWhole: RecentWidth;
  recentExponent: RecentWidth;
  // The last request, and the value that the device reported when it went out.
  asked?: z.infer<typeof askedZ>;
  from?: number;
  wait?: command.Wait<number>;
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
    i.live = new live.Live(ctx, i.live, this, {
      source: this.state.telem,
      // A set width can cut the decimals of a number, which then rounds from its value.
      look: (v) => (this.state.group?.width == null ? this.format(v) : v),
      onChange: () => this.followSent(),
      onRepeat: (v) => {
        this.followSent();
        // No number shows, so the room that the last one took expires.
        if (Number.isNaN(v)) return;
        const now = TimeStamp.now();
        i.recentWhole.renew(now);
        i.recentExponent.renew(now);
      },
    });
    i.textColor = this.pickTextColor();
    const { size, weight } = this.state.look;
    i.fontString = theme.fontString(i.live.theme, { size, weight, variant: "numeric" });
    const { group } = this.state;
    i.unitsWidth = this.measureUnits(i.units ?? "");
    i.widest = widestOf(this.state.precision, this.state.notation, group?.range);
    i.recentWhole ??= new RecentWidth();
    i.recentExponent ??= new RecentWidth();
    this.followAsked();
    this.followSent();
    if (this.state.sparkline == null) {
      i.sparkline?.cleanup();
      i.sparkline = undefined;
    } else {
      i.sparkline ??= new sparkline.Sparkline();
      i.sparkline.update(ctx, this.state.sparkline, () => i.live.requestRender("data"));
    }
  }

  override afterDelete(): void {
    const { internal: i } = this;
    clearTimeout(i.release);
    i.wait?.stop();
    i.sparkline?.cleanup();
    i.live.cleanup();
  }

  // followAsked keeps the value that the device reported when a request went out.
  private followAsked(): void {
    const { internal: i } = this;
    const { asked } = this.state;
    if (asked == null) return;
    if (asked.value === i.asked?.value && asked.sends === i.asked.sends) return;
    // The first request that the field knows of can be old, unless the field sent it.
    const isNew = i.asked != null || asked.sends > 0;
    const { data } = i.live.source.value();
    i.from = isNew && !Number.isNaN(data) ? data : undefined;
    i.asked = asked;
  }

  // followSent tells the wait what was sent and what the device reports of it.
  private followSent(): void {
    const { internal: i } = this;
    const { sent, precision } = this.state;
    if (sent == null) {
      i.wait?.stop();
      return;
    }
    i.wait ??= new command.Wait(() => this.reportWait());
    const { data, mismatched } = i.live.source.value();
    // A number in another kind of unit says nothing of the one that was sent.
    const waits = sent.waits && mismatched !== true;
    i.wait.update({ ...sent, waits }, Number.isNaN(data) ? null : data, { precision });
    this.reportWait();
  }

  // An update from main can carry the phase from before the last change, so this also
  // runs after each update.
  private reportWait(): void {
    const wait = this.internal.wait?.phase ?? "idle";
    if (wait !== this.state.wait) this.setState((p) => ({ ...p, wait }));
  }

  private agrees({ data, mismatched }: telem.Result<number>): boolean {
    const { asked, stale, precision } = this.state;
    if (asked == null || stale || mismatched === true) return false;
    return command.agree(asked.value, data, { from: this.internal.from, precision });
  }

  get box(): box.Box {
    return this.state.box;
  }

  /** The last value as {@link textOf} gives it, or null while it loads. */
  get text(): string | null {
    const { data: value, status } = this.internal.live.source.value();
    if (Number.isNaN(value) && status.variant === "loading") return null;
    return textOf(value, this.state.precision, this.state.notation);
  }

  private get missing(): Missing | undefined {
    if (!this.internal.sparkline?.empty) return undefined;
    return this.state.received ? "numbers" : "samples";
  }

  private format(value: number, precision = this.state.precision): string {
    return notation.stringifyNumber(value, precision, this.state.notation);
  }

  private get fontHeight(): number {
    return this.state.look.size;
  }

  private get textColor(): color.Color {
    const { stale, stalenessColor } = this.state;
    return (stale ? stalenessColor : undefined) ?? this.internal.textColor;
  }

  // side is the space from a side of the box to a number there.
  private get side(): number {
    return this.state.side ?? 6 + this.fontHeight * 0.75;
  }

  private get placeholderColor(): color.Color {
    return theme.mutedTextOn(this.internal.live.theme, this.state.fill);
  }

  private pickTextColor(): color.Color {
    const { theme: t } = this.internal.live;
    const { l0, l11 } = t.colors.gray;
    const {
      fill = color.TRANSPARENT,
      look: { color: c },
    } = this.state;
    if (c == null) return theme.textOn(t, l11, fill);
    const opacity = color.opacity(fill);
    const background = color.over(fill, l0, opacity);
    const reads = (on: color.Color): boolean =>
      color.contrast(on, c) >= MIN_LEGIBLE_CONTRAST;
    // The theme shows through a fill that is not opaque, so a color picked in one theme
    // can fade in the other.
    if (reads(background) && (opacity === 1 || reads(l0))) return c;
    return color.pickByContrast(background, l11, l0);
  }

  private textWidth(text: string): number {
    const { live, fontString } = this.internal;
    return live.renderCtx.text.dimensions(text, fontString, FILL_TEXT_OPTIONS).width;
  }

  // measureUnits returns the width of the units and the space before them.
  private measureUnits(units: string): number {
    if (units.length === 0) return 0;
    const { renderCtx, theme: t } = this.internal.live;
    const font = theme.fontString(t, unitsLook(this.state.look.size));
    return renderCtx.text.width(units, font) + t.sizes.base;
  }

  // changeUnits also drops the room of recent numbers, which were in the last units.
  private changeUnits(units: string): void {
    const { internal: i } = this;
    if (units === i.units) return;
    i.units = units;
    i.unitsWidth = this.measureUnits(units);
    i.recentWhole = new RecentWidth();
    i.recentExponent = new RecentWidth();
  }

  private get groupEdge(): number {
    return groupEdge({
      base: this.internal.live.theme.sizes.base,
      fontHeight: this.fontHeight,
      signWidth: this.textWidth("-"),
      range: this.state.group?.range,
    });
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
    const { expiresIn: a } = most;
    const { expiresIn: b } = tail;
    this.scheduleRelease(a == null || (b != null && b.lessThan(a)) ? b : a);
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
      i.live.requestRender("data");
    }, Math.ceil(expiresIn.milliseconds));
  }

  private layoutGroup({ width }: GroupState, value: number, full: string): Group {
    const { unitsWidth } = this.internal;
    const { side } = this;
    const { x } = this.state.location;
    const edge = this.groupEdge;
    // The sign of a number at the left sits in that space, so its other end needs less.
    let edges = 2 * edge;
    if (x === "left") edges = side + this.internal.live.theme.sizes.base;
    else if (x === "right") edges = edge + side;
    const total = width ?? this.defaultGroupWidth;
    const now = TimeStamp.now();
    let text = full;
    const empty = Number.isNaN(value);
    let slot = empty
      ? { lead: 0, width: this.textWidth(text) }
      : this.slot(unsigned(text), now);
    if (width != null && !empty) {
      // The number keeps the room of a check, so one that shows moves nothing.
      const check =
        this.internal.asked == null ? 0 : command.CHECK_GAP + this.fontHeight;
      const most = total - edges - unitsWidth - check;
      for (let p = this.state.precision - 1; p >= 0 && slot.width > most; p--) {
        text = this.format(value, p);
        slot = this.slot(unsigned(text), now);
      }
    }
    const content = slot.width + unitsWidth;
    const room = Math.ceil(content + edges);
    const groupWidth = Math.max(total, room);
    let start = Math.max(edge, (total - content) / 2);
    if (x === "left") start = side;
    else if (x === "right") start = groupWidth - content - side;
    return {
      text,
      x: start + slot.lead,
      room,
      groupWidth,
      width: unitsWidth > 0 ? Math.ceil(start + slot.width) : groupWidth,
      end: start + content,
    };
  }

  start(): void {
    this.internal.live.start();
  }

  layout({ viewportScale }: LayoutContext): Layout | null {
    const { live, fontString } = this.internal;
    const { renderCtx, source, theme } = live;
    live.fade.step();
    const { location, box: b, group: groupState, footer } = this.state;
    if (box.areaIsZero(b)) return null;
    const topLeft = box.topLeft(b);
    const result = source.value();
    const { data: value, unit: units, converted, mismatched } = result;
    const unitsRequired = converted === true || mismatched === true;
    const grouped = groupState != null && (!groupState.optional || unitsRequired);
    if (grouped) this.changeUnits(units ?? groupState.units);
    const empty = Number.isNaN(value);
    let text = empty ? this.state.placeholder : this.format(value);
    const group = grouped ? this.layoutGroup(groupState, value, text) : null;
    if (group != null) ({ text } = group);
    const negative = !empty && text[0] === "-";
    if (negative) text = unsigned(text);
    const { fontHeight } = this;
    const { base } = theme.sizes;
    const dims = renderCtx.text.dimensions(text, fontString, FILL_TEXT_OPTIONS);
    const width =
      group?.width ??
      nextWidth(
        this.state.width,
        dims.width + base * 2 + fontHeight,
        this.state.minWidth,
        fontHeight,
      );
    const offset = { ...xy.ZERO };
    const { side } = this;
    if (group != null) offset.x = group.x;
    else if (location.x === "left") offset.x = side;
    else if (location.x === "center") offset.x = box.width(b) / 2 - dims.width / 2;
    else offset.x = box.width(b) - dims.width - side;
    const middle = middleOf({
      y: location.y,
      height: box.height(b),
      footer,
      fontHeight,
      digitHeight: dims.height,
      base,
    });
    offset.y = middle + dims.height / 2;
    const position = xy.translate(topLeft, offset);
    const end = { x: group?.end ?? offset.x + dims.width, y: middle };
    const check = this.agrees(result)
      ? command.checkBox(xy.translate(topLeft, end), fontHeight)
      : null;
    const clip = this.state.clip
      ? { region: b, radius: this.state.borderRadius }
      : null;
    const plot = this.internal.sparkline?.layout({
      box: box.construct(topLeft, box.width(b), box.height(b) - footer),
      number: { width: group?.room ?? width, height: fontHeight + base * 2 },
      location,
      precision: this.state.precision,
      notation: this.state.notation,
      pixel: 1 / renderCtx.dpr,
    });
    return {
      box: viewportScale.box(
        plot != null
          ? b
          : this.drawnBox({ text, negative, position, fontHeight, clip, check }),
      ),
      transform: viewportScale,
      text,
      negative,
      position,
      fontHeight,
      color: empty ? this.placeholderColor : this.textColor,
      clip,
      check,
      sparkline: plot ?? null,
      width,
      groupWidth: group?.groupWidth,
      units,
      unitsRequired,
      missing: this.missing,
      gutter: plot?.gutter ?? 0,
    };
  }

  // drawnBox returns a box that holds every pixel that draw paints, in the units of the
  // value's box.
  private drawnBox({
    text,
    negative,
    position,
    fontHeight,
    clip,
    check,
  }: Pick<
    Layout,
    "text" | "negative" | "position" | "fontHeight" | "clip" | "check"
  >): box.Box {
    const { live, fontString } = this.internal;
    const textBox = (value: string, at: xy.XY): box.Box =>
      live.renderCtx.text.box(value, fontString, at, FILL_TEXT_OPTIONS);
    const parts = [textBox(text, position)];
    if (negative)
      parts.push(
        textBox("-", xy.translateX(position, -fontHeight * NEGATIVE_SIGN_OFFSET)),
      );
    if (check != null) parts.push(check);
    const drawn = box.bound(parts);
    return clip == null ? drawn : box.intersection(drawn, clip.region);
  }

  /** The text style that a draw sets, so a parent can set it once for many values. */
  textStyle(): draw2d.TextStyle {
    return {
      font: this.internal.fontString,
      textAlign: "left",
      textBaseline: "alphabetic",
      fillStyle: color.hex(this.textColor),
    };
  }

  draw(layout: Layout | null): void {
    if (layout == null) return;
    const { position, fontHeight, clip } = layout;
    const { live, fontString } = this.internal;
    const canvas = live.renderCtx.upper2d;
    canvas.setTransform(layout.transform);
    canvas.globalAlpha = live.fade.opacity;
    if (clip != null) canvas.scissor(clip.region, xy.ZERO, clip.radius);
    if (layout.sparkline != null)
      this.internal.sparkline?.draw(
        canvas,
        layout.sparkline,
        live.fade.opacity,
        this.state.stale,
      );
    canvas.font = fontString;
    canvas.textAlign = "left";
    canvas.textBaseline = "alphabetic";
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
    if (layout.check != null)
      command.drawCheck(
        canvas,
        layout.check,
        fade.ink(command.checkColor(live.theme, this.state.fill), this.state.faded),
      );
  }

  afterDraw(layout: Layout | null): void {
    if (layout == null) return;
    this.internal.live.continueFade();
    const { width, groupWidth, units, unitsRequired, missing, gutter } = layout;
    const { state } = this;
    if (
      width === state.width &&
      groupWidth === state.groupWidth &&
      units === state.units &&
      unitsRequired === state.unitsRequired &&
      missing === state.missing &&
      gutter === state.gutter
    )
      return;
    this.setState((p) => ({
      ...p,
      width,
      groupWidth,
      units,
      unitsRequired,
      missing,
      gutter,
    }));
  }
}

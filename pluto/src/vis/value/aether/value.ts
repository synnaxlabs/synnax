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
  box,
  color,
  location,
  notation,
  type scale,
  text,
  xy,
} from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { telem } from "@/telem/aether";
import { theming } from "@/theming/aether";
import type { draw2d } from "@/vis/draw2d";
import { render } from "@/vis/render";
import { staleness } from "@/vis/staleness/aether";

const FILL_TEXT_OPTIONS: draw2d.FillTextOptions = { useAtlas: true };
// How far left of the digits the negative sign draws, as a multiple of the font height.
const NEGATIVE_SIGN_OFFSET = 0.6;

// Below this contrast against the background a color is illegible and gets swapped for
// a legible gray.
const MIN_LEGIBLE_CONTRAST = 1.5;

const NOOP_COLOR_SOURCE_TYPE = telem.noopColorSourceSpec.type;

const valueState = staleness.stateZ.extend({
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
  useWidthForBackground: z.boolean().default(false),
  valueBackgroundShift: xy.xyZ.default(xy.ZERO),
  valueBackgroundOverScan: xy.xyZ.default(xy.ZERO),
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
});

const PASSES = [render.UPPER_2D];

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
  /** The width that the value asks main for after this frame. */
  width: number;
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
    i.backgroundTelem = telem.useSource(
      ctx,
      this.state.backgroundTelem,
      i.backgroundTelem,
    );
    i.stopListeningBackground?.();
    i.stopListeningBackground = i.backgroundTelem.onChange(() =>
      i.requestRender("data"),
    );
    i.requestRender("layout");
  }

  override afterDelete(): void {
    const { internal: i } = this;
    i.stopListening?.();
    i.stopListeningBackground?.();
    i.staleness?.cleanup();
    i.telem.cleanup?.();
    i.backgroundTelem.cleanup?.();
    i.requestRender("layout");
  }

  get box(): box.Box {
    return this.state.box;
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

  layout({ viewportScale }: LayoutContext): Layout | null {
    const { renderCtx, telem, backgroundTelem, fontString, theme } = this.internal;
    const { location, box: b } = this.state;
    if (box.areaIsZero(b)) return null;
    const topLeft = box.topLeft(b);
    let text = telem.value().data;
    const empty = text.length === 0;
    if (empty) text = this.state.placeholder;
    const negative = !empty && text[0] == "-";
    if (negative) text = text.slice(1);
    const fontHeight = this.fontHeight;
    const dims = renderCtx.text.dimensions(text, fontString, FILL_TEXT_OPTIONS);
    const width = nextWidth(
      this.state.width,
      dims.width + theme.sizes.base * 2 + fontHeight,
      this.state.minWidth,
      fontHeight,
    );
    const offset = { ...xy.ZERO };
    if (location.x === "left") offset.x = 6 + fontHeight * 0.75;
    else if (location.x === "center") offset.x = box.width(b) / 2 - dims.width / 2;
    if (location.y === "center") offset.y = box.height(b) / 2 + dims.height / 2;
    let background: Layout["background"] = null;
    if (this.state.backgroundTelem.type != NOOP_COLOR_SOURCE_TYPE) {
      const { valueBackgroundShift: shift, valueBackgroundOverScan: overScan } =
        this.state;
      const bgWidth = this.state.useWidthForBackground ? width : box.width(b);
      background = {
        region: box.construct(
          xy.translate(topLeft, shift),
          bgWidth + overScan.x,
          box.height(b) + overScan.y,
        ),
        color: backgroundTelem.value().data,
        radius: this.state.borderRadius,
      };
    }
    const position = xy.translate(topLeft, offset);
    const clip = this.state.clip
      ? { region: b, radius: this.state.borderRadius }
      : null;
    return {
      box: viewportScale.box(
        this.drawnBox(text, negative, position, fontHeight, background, clip),
      ),
      transform: viewportScale,
      text,
      negative,
      position,
      fontHeight,
      color: empty ? theme.colors.gray.l9 : this.getTextColor(),
      background,
      clip,
      width,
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
    if (clip != null) canvas.scissor(clip.region, xy.ZERO, clip.radius);
    canvas.font = this.internal.fontString;
    canvas.textAlign = "left";
    canvas.textBaseline = "alphabetic";
    if (background != null) {
      const { region, radius } = background;
      const release = radius == null ? null : canvas.scissor(region, xy.ZERO, radius);
      canvas.fillStyle = color.hex(background.color);
      canvas.fillRect(
        ...xy.couple(box.topLeft(region)),
        box.width(region),
        box.height(region),
      );
      release?.();
    }
    canvas.fillStyle = color.hex(layout.color);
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
    if (layout == null || layout.width === this.state.width) return;
    this.setState((p) => ({ ...p, width: layout.width }));
  }
}

export const REGISTRY: aether.ComponentRegistry = {
  [Value.TYPE]: Value,
};

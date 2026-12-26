// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { theme } from "@synnaxlabs/lyra/theme";
import { box, color, type destructor, type scale, text, xy } from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { telem } from "@/telem/aether";
import { theming } from "@/theming/aether";
import { draw2d } from "@/vis/draw2d";
import { fade } from "@/vis/fade/aether";
import { render } from "@/vis/render";
import { staleness } from "@/vis/staleness/aether";

export const stateZ = staleness.stateZ.extend({
  ...fade.stateZ.shape,
  // box is the region the text fills. The text centers its capitals on it vertically,
  // and fades out where it would overflow.
  box: box.box,
  // justify places text that fits. Text that overflows starts at the left edge.
  justify: z.enum(["left", "center"]).default("left"),
  telem: telem.stringSourceSpecZ.default(telem.noopStringSourceSpec),
  level: text.levelZ.default("p"),
  // color is the text color. Absent, the text takes the theme's text color.
  color: color.colorZ.optional(),
  // stalenessColor is the text color while the value is stale. Absent, the text keeps
  // its color.
  stalenessColor: color.colorZ.optional(),
  // fill is the color that the host draws behind the text. Absent, the text draws on
  // the theme's background.
  fill: color.colorZ.optional(),
  // placeholder shows in the quiet color of the fill while the value is empty.
  placeholder: z.string().default(""),
});

// Lyra fades overflowing text over its last 2.25rem.
const FADE_REM = 2.25;

const PASSES = [render.UPPER_2D];

/** What a view gives a string value to lay out. */
interface LayoutContext extends render.LayoutContext {
  /** Maps the coordinates of the value's box to canvas pixels. */
  viewportScale: scale.XY;
}

interface Layout extends render.BoxedLayout {
  transform: scale.XY;
  text: draw2d.TextProps;
  /** Set when the text is wider than its box, which then clips it. */
  clip: box.Box | null;
}

interface InternalState {
  fade: fade.Fade;
  theme: theme.Theme;
  renderCtx: render.Context;
  source: telem.StringSource;
  stopListening?: destructor.Destructor;
  requestRender: render.Requestor;
  fontString: string;
  staleness: staleness.Registration;
}

/**
 * StringValue draws the latest value of a string source on the canvas, so arriving
 * samples never reach the main thread. It uses the canvas's own text rendering instead
 * of a glyph atlas, so the text can hold any character.
 */
export class StringValue
  extends aether.Leaf<typeof stateZ, InternalState>
  implements render.Element<LayoutContext, Layout | null>
{
  static readonly TYPE = "StringValue";
  static readonly z = stateZ;

  override schema = StringValue.z;
  readonly passes = PASSES;

  override afterUpdate(ctx: aether.Context): void {
    const { internal: i } = this;
    i.fade ??= new fade.Fade();
    i.fade.update(this.state.faded);
    i.renderCtx = render.Context.use(ctx);
    i.theme = theming.use(ctx);
    i.requestRender = render.useRequestor(ctx, this.key);
    i.fontString = theme.fontString(i.theme, {
      level: this.state.level,
      variant: "numeric",
    });
    i.source = telem.useSource(ctx, this.state.telem, i.source);
    i.staleness = staleness.useStateRegistration(ctx, i.staleness, this, i.source, () =>
      i.requestRender("data"),
    );
    i.stopListening?.();
    i.stopListening = i.source.onChange(() => {
      i.staleness.received();
      i.requestRender("data");
    });
    i.requestRender("layout");
  }

  override afterDelete(): void {
    const { internal: i } = this;
    i.stopListening?.();
    i.staleness?.cleanup();
    i.source.cleanup?.();
    i.requestRender("layout");
  }

  get box(): box.Box {
    return this.state.box;
  }

  private get textColor(): color.Color {
    const { stale, stalenessColor, color } = this.state;
    if (stale && stalenessColor != null) return stalenessColor;
    return color ?? this.internal.theme.colors.text;
  }

  private get placeholderColor(): color.Color {
    return theme.mutedTextOn(this.internal.theme, this.state.fill);
  }

  layout({ viewportScale }: LayoutContext): Layout | null {
    this.internal.fade.step();
    const { renderCtx, source, fontString, theme } = this.internal;
    const { box: b } = this.state;
    if (box.areaIsZero(b)) return null;
    const value = source.value().data;
    const empty = value.length === 0;
    const text = empty ? this.state.placeholder : value;
    if (text.length === 0) return null;
    const width = box.width(b);
    const textWidth = renderCtx.text.dimensions(text, fontString).width;
    const fits = textWidth <= width;
    let left = box.left(b);
    if (fits && this.state.justify === "center") left += (width - textWidth) / 2;
    const textColor = empty ? this.placeholderColor : this.textColor;
    const props: draw2d.TextProps = {
      text,
      position: xy.construct(left, box.center(b).y),
      font: fontString,
      color: fade.ink(textColor, this.state.faded),
      align: "center",
      fade: { width, length: FADE_REM * theme.sizes.base },
    };
    return {
      // WebKit fills faded text up to two device pixels past its measured ink, so a
      // value that overflows claims the whole box that clips it.
      box: viewportScale.box(fits ? draw2d.textBox(renderCtx.text, props) : b),
      transform: viewportScale,
      text: props,
      clip: fits ? null : b,
    };
  }

  draw(layout: Layout | null): void {
    if (layout == null) return;
    const canvas = this.internal.renderCtx.upper2d;
    canvas.setTransform(layout.transform);
    canvas.globalAlpha = this.internal.fade.opacity;
    // Color glyphs such as emoji ignore the fade, so the box clips them.
    if (layout.clip != null) canvas.scissor(layout.clip);
    canvas.text(layout.text);
  }

  afterDraw(): void {
    if (this.internal.fade.easing) this.internal.requestRender("tool");
  }
}

export const REGISTRY: aether.ComponentRegistry = {
  [StringValue.TYPE]: StringValue,
};

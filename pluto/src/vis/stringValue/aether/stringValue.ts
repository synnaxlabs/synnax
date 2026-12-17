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

import { aether } from "@/aether/aether";
import { telem } from "@/telem/aether";
import { theming } from "@/theming/aether";
import type { draw2d } from "@/vis/draw2d";
import { render } from "@/vis/render";
import { staleness } from "@/vis/staleness/aether";

export const stateZ = staleness.stateZ.extend({
  // box is the region the text fills. The text starts at its left edge, centers on it
  // vertically, and fades out where it would overflow.
  box: box.box,
  telem: telem.stringSourceSpecZ.default(telem.noopStringSourceSpec),
  level: text.levelZ.default("p"),
  // color is the text color. Absent, the text takes the theme's text color.
  color: color.colorZ.optional(),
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
  text: string;
  position: xy.XY;
  color: color.Color;
  /** Set when the text is wider than its box, which then clips and fades it. */
  overflow: { box: box.Box; fade: draw2d.TextFade } | null;
}

interface InternalState {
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
    i.renderCtx = render.Context.use(ctx);
    i.theme = theming.use(ctx);
    i.requestRender = render.useRequestor(ctx, this.key);
    i.fontString = theme.fontString(i.theme, {
      level: this.state.level,
      variant: "numeric",
    });
    i.source = telem.useSource(ctx, this.state.telem, i.source);
    i.staleness = staleness.useStateRegistration(ctx, i.staleness, this, i.source);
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

  layout({ viewportScale }: LayoutContext): Layout | null {
    const { renderCtx, source, fontString, theme } = this.internal;
    const { box: b } = this.state;
    if (box.areaIsZero(b)) return null;
    const text = source.value().data;
    if (text.length === 0) return null;
    const width = box.width(b);
    const fits = renderCtx.text.dimensions(text, fontString).width <= width;
    const position = xy.construct(box.left(b), box.center(b).y);
    const drawn = renderCtx.text.box(text, fontString, position, {
      baseline: "middle",
    });
    return {
      // WebKit fills faded text up to two device pixels past its measured ink, so a
      // value that overflows claims the whole box that clips it.
      box: viewportScale.box(fits ? drawn : b),
      transform: viewportScale,
      text,
      position,
      color: this.state.color ?? theme.colors.text,
      overflow: fits
        ? null
        : { box: b, fade: { end: width, width: FADE_REM * theme.sizes.base } },
    };
  }

  draw(layout: Layout | null): void {
    if (layout == null) return;
    const { text, position, overflow } = layout;
    const canvas = this.internal.renderCtx.upper2d;
    canvas.setTransform(layout.transform);
    canvas.font = this.internal.fontString;
    canvas.textAlign = "left";
    canvas.textBaseline = "middle";
    canvas.fillStyle = color.hex(layout.color);
    if (overflow == null) {
      canvas.fillText(text, position.x, position.y);
      return;
    }
    // Color glyphs such as emoji ignore the fade, so the box clips them.
    canvas.scissor(overflow.box);
    canvas.fillText(text, position.x, position.y, { fade: overflow.fade });
  }
}

export const REGISTRY: aether.ComponentRegistry = {
  [StringValue.TYPE]: StringValue,
};

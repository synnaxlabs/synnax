// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { theme } from "@synnaxlabs/lyra/theme";
import { box, color, type scale, xy } from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { telem } from "@/telem/aether";
import { text } from "@/text/aether";
import { command } from "@/vis/command/aether";
import { draw2d } from "@/vis/draw2d";
import { fade } from "@/vis/fade/aether";
import { live } from "@/vis/live/aether";
import { render } from "@/vis/render";

export const stateZ = live.stateZ.extend({
  // box is the region the text fills. The text centers its capitals on it vertically,
  // and fades out where it would overflow.
  box: box.box,
  // justify places text that fits. Text that overflows starts at the left edge.
  justify: z.enum(["left", "center", "right"]).default("left"),
  telem: telem.stringSourceSpecZ.default(telem.noopStringSourceSpec),
  // look is how the text draws. With no color, it takes the theme's text color.
  look: text.lookZ.default(text.UNLOADED),
  // fill is the color that the host draws behind the text. Absent, the text draws on
  // the theme's background.
  fill: color.colorZ.optional(),
  // placeholder shows in the quiet color of the fill while the value is empty.
  placeholder: z.string().default(""),
  // asked draws a check after the value while it equals this text. It is absent while a
  // person types another.
  asked: z.string().optional(),
  // sent is the text that a person sent last from the control that this value belongs
  // to. Absent, the value waits for nothing.
  sent: z
    .object({ value: z.string().nullable(), sends: z.number(), waits: z.boolean() })
    .optional(),
  // wait is what the control shows of sent.
  wait: command.waitZ.default("idle"),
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
  /** Where the check draws. Null while the value is not what was asked for. */
  check: box.Box | null;
}

interface InternalState {
  live: live.Live<string>;
  fontString: string;
  wait?: command.Wait<string>;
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
    i.live = new live.Live(ctx, i.live, this, {
      source: this.state.telem,
      onChange: () => this.followSent(),
    });
    const { size, weight } = this.state.look;
    i.fontString = theme.fontString(i.live.theme, { size, weight, variant: "numeric" });
    this.followSent();
  }

  override afterDelete(): void {
    this.internal.wait?.stop();
    this.internal.live.cleanup();
  }

  // followSent tells the wait what was sent and what the device reports of it.
  private followSent(): void {
    const { internal: i } = this;
    const { sent, received } = this.state;
    if (sent == null) {
      i.wait?.stop();
      return;
    }
    i.wait ??= new command.Wait(() => this.reportWait());
    i.wait.update(sent, received ? i.live.source.value().data : null);
    this.reportWait();
  }

  // An update from main can carry the phase from before the last change, so this also
  // runs after each update.
  private reportWait(): void {
    const wait = this.internal.wait?.phase ?? "idle";
    if (wait !== this.state.wait) this.setState((p) => ({ ...p, wait }));
  }

  get box(): box.Box {
    return this.state.box;
  }

  /** The last value, an empty string when there is none, or null while it loads. */
  get text(): string | null {
    const { data, status } = this.internal.live.source.value();
    return data === "" && status.variant === "loading" ? null : data;
  }

  private get textColor(): color.Color {
    return this.state.look.color ?? this.internal.live.theme.colors.text;
  }

  private get placeholderColor(): color.Color {
    return theme.mutedTextOn(this.internal.live.theme, this.state.fill);
  }

  start(): void {
    this.internal.live.start();
  }

  layout({ viewportScale }: LayoutContext): Layout | null {
    const { fontString, live } = this.internal;
    const { renderCtx, source, theme } = live;
    live.fade.step();
    const { box: full, asked, stale } = this.state;
    if (box.areaIsZero(full)) return null;
    const value = source.value().data;
    const empty = value.length === 0;
    const text = empty ? this.state.placeholder : value;
    if (text.length === 0) return null;
    const { size } = this.state.look;
    const agrees = asked != null && !stale && command.agree(asked, value);
    const room = agrees ? command.CHECK_GAP + size : 0;
    const width = Math.max(0, box.width(full) - room);
    const b = box.construct(box.topLeft(full), width, box.height(full));
    const textWidth = renderCtx.text.dimensions(text, fontString).width;
    const fits = textWidth <= width;
    let left = box.left(b);
    const { justify } = this.state;
    if (fits && justify === "center") left += (width - textWidth) / 2;
    else if (fits && justify === "right") left += width - textWidth;
    const textColor = empty ? this.placeholderColor : this.textColor;
    const props: draw2d.TextProps = {
      text,
      position: xy.construct(left, box.center(b).y),
      font: fontString,
      color: fade.ink(textColor, this.state.faded),
      align: "center",
      fade: { width, length: FADE_REM * theme.sizes.base },
    };
    const check = agrees
      ? command.checkBox(
          { x: left + Math.min(textWidth, width), y: box.center(b).y },
          size,
        )
      : null;
    const textBox = fits ? draw2d.textBox(renderCtx.text, props) : b;
    return {
      // WebKit fills faded text up to two device pixels past its measured ink, so a
      // value that overflows claims the whole box that clips it.
      box: viewportScale.box(check == null ? textBox : box.bound([textBox, check])),
      transform: viewportScale,
      text: props,
      clip: fits ? null : b,
      check,
    };
  }

  draw(layout: Layout | null): void {
    if (layout == null) return;
    const { renderCtx, theme, fade: ease } = this.internal.live;
    const canvas = renderCtx.upper2d;
    canvas.setTransform(layout.transform);
    canvas.globalAlpha = ease.opacity;
    if (layout.check != null)
      command.drawCheck(
        canvas,
        layout.check,
        fade.ink(command.checkColor(theme, this.state.fill), this.state.faded),
      );
    // Color glyphs such as emoji ignore the fade, so the box clips them.
    if (layout.clip != null) canvas.scissor(layout.clip);
    canvas.text(layout.text);
  }

  afterDraw(): void {
    this.internal.live.continueFade();
  }
}

export const REGISTRY: aether.ComponentRegistry = {
  [StringValue.TYPE]: StringValue,
};

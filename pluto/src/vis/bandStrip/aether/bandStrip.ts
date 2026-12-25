// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { theme } from "@synnaxlabs/lyra/theme";
import {
  border,
  type bounds,
  box,
  color,
  type destructor,
  type scale,
  xy,
} from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { telem } from "@/telem/aether";
import { theming } from "@/theming/aether";
import { extent, position } from "@/vis/bandStrip/aether/extent";
import { fade } from "@/vis/fade/aether";
import { render } from "@/vis/render";
import { staleness } from "@/vis/staleness/aether";

export const stateZ = fade.stateZ.extend({
  // box is the track that the fill grows along.
  box: box.box,
  source: telem.numberSourceSpecZ.default(telem.noopNumericSourceSpec),
  // clock ticks at each half of a flash. Without it, no band flashes.
  clock: telem.numberSourceSpecZ.default(telem.noopNumericSourceSpec),
  scale: color.scaleZ,
  // stale fades the fill, which then does not flash.
  stale: z.boolean().default(false),
  // borderRadius rounds the corners of the track, in px.
  borderRadius: border.crudeRadiusZ.optional(),
  // offNominal is whether the latest value is in a band that has a color and is not
  // normal. The strip sets it.
  offNominal: z.boolean().default(false),
});

// The least part of the track that the fill covers in a band, so its color shows.
const MIN_FILL = 0.04;
/** The strength of the fill in the second half of a flash. */
export const FLASH_OPACITY = 0.25;

// weaken draws the fill over the box fill, so a weak fill is never stronger than the
// fill itself, whose color can be translucent.
const weaken = (
  fill: color.Color,
  ground: color.Color,
  strength: number,
): color.Color => color.over(fill, ground, color.opacity(fill) * strength);

const PASSES = [render.UPPER_2D];

/** What a view gives a strip to lay out. */
interface LayoutContext extends render.LayoutContext {
  /** Maps the coordinates of the track to canvas pixels. */
  viewportScale: scale.XY;
}

interface Layout extends render.BoxedLayout {
  transform: scale.XY;
  track: box.Box;
  radius?: border.CrudeRadius;
  fill: box.Box;
  color: color.Color;
}

interface InternalState {
  fade: fade.Fade;
  theme: theme.Theme;
  renderCtx: render.Context;
  requestRender: render.Requestor;
  source: telem.NumberSource;
  clock: telem.NumberSource;
  stopListening?: destructor.Destructor;
  stopClock?: destructor.Destructor;
  scale: color.Scale;
  extent: bounds.Bounds;
}

/**
 * BandStrip draws the fill of a strip of threshold bands: how far along the bands the
 * latest value is, in the color of its band.
 */
export class BandStrip
  extends aether.Leaf<typeof stateZ, InternalState>
  implements render.Element<LayoutContext, Layout | null>
{
  static readonly TYPE = "BandStrip";
  static readonly z = stateZ;
  override schema = BandStrip.z;
  readonly passes = PASSES;

  get box(): box.Box {
    return this.state.box;
  }

  override afterUpdate(ctx: aether.Context): void {
    const { internal: i, state } = this;
    i.fade ??= new fade.Fade();
    i.fade.update(this.state.faded);
    i.renderCtx = render.Context.use(ctx);
    i.theme = theming.use(ctx);
    i.requestRender = render.useRequestor(ctx, this.key);
    i.scale = { ...state.scale, bands: color.sortBands(state.scale.bands) };
    i.extent = extent(i.scale.bands);
    i.source = telem.useSource(ctx, state.source, i.source);
    i.stopListening?.();
    i.stopListening = i.source.onChange(() => {
      this.syncOffNominal();
      i.requestRender("data");
    });
    this.syncOffNominal();
    i.clock = telem.useSource(ctx, state.clock, i.clock);
    i.stopClock?.();
    i.stopClock = i.clock.onChange(() => {
      if (this.flashes(this.match())) i.requestRender("data");
    });
    i.requestRender("layout");
  }

  override afterDelete(): void {
    const { internal: i } = this;
    i.stopListening?.();
    i.stopClock?.();
    i.source.cleanup?.();
    i.clock.cleanup?.();
    i.requestRender("layout");
  }

  private match(): color.ScaleMatch | null {
    const { source, scale } = this.internal;
    return color.matchScale(scale, source.value().data);
  }

  // Only a change crosses to the page, so a new sample costs it nothing.
  private syncOffNominal(): void {
    const band = this.match()?.band;
    const offNominal = band != null && !band.normal && color.opacity(band.color) > 0;
    if (offNominal !== this.state.offNominal)
      this.setState((s) => ({ ...s, offNominal }));
  }

  private flashes(match: color.ScaleMatch | null): boolean {
    return match?.band.flashing === true && !this.state.stale;
  }

  private fillColor(match: color.ScaleMatch | null): color.Color {
    const { theme, clock } = this.internal;
    const { gray } = theme.colors;
    const fill =
      match == null || color.opacity(match.color) === 0 ? gray.l9 : match.color;
    if (this.state.stale) return weaken(fill, gray.l1, staleness.OPACITY);
    if (this.flashes(match) && clock.value().data % 2 === 1)
      return weaken(fill, gray.l1, FLASH_OPACITY);
    return fill;
  }

  layout({ viewportScale }: LayoutContext): Layout | null {
    this.internal.fade.step();
    const { box: track, borderRadius: radius } = this.state;
    const value = this.internal.source.value().data;
    if (box.areaIsZero(track) || Number.isNaN(value)) return null;
    const match = this.match();
    let part = position(this.internal.extent, value);
    if (match != null) part = Math.max(part, MIN_FILL);
    if (part === 0) return null;
    const fill = box.construct(
      box.topLeft(track),
      box.width(track) * part,
      box.height(track),
    );
    return {
      box: viewportScale.box(fill),
      transform: viewportScale,
      track,
      radius,
      fill,
      color: this.fillColor(match),
    };
  }

  draw(layout: Layout | null): void {
    if (layout == null) return;
    const { fill } = layout;
    const canvas = this.internal.renderCtx.upper2d;
    canvas.setTransform(layout.transform);
    canvas.globalAlpha = this.internal.fade.opacity;
    const release = canvas.scissor(layout.track, xy.ZERO, layout.radius);
    canvas.fillStyle = color.hex(fade.ink(layout.color, this.state.faded));
    canvas.fillRect(...xy.couple(box.topLeft(fill)), box.width(fill), box.height(fill));
    release();
  }

  afterDraw(): void {
    if (this.internal.fade.easing) this.internal.requestRender("tool");
  }
}

export const REGISTRY: aether.ComponentRegistry = {
  [BandStrip.TYPE]: BandStrip,
};

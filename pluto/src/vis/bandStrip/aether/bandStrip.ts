// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  border,
  bounds,
  box,
  color,
  type destructor,
  type scale,
  xy,
} from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { telem } from "@/telem/aether";
import {
  type End,
  extent,
  isOffNominal,
  isOpenBelow,
  nominalZones,
  pastEnd,
  position,
} from "@/vis/bandStrip/aether/extent";
import { fade } from "@/vis/fade/aether";
import { live } from "@/vis/live/aether";
import { render } from "@/vis/render";
import { staleness } from "@/vis/staleness/aether";

export const stateZ = live.stateZ.extend({
  // box is the track that the value moves along.
  box: box.box,
  source: telem.numberSourceSpecZ.default(telem.noopNumericSourceSpec),
  // clock ticks at each half of a flash. Without it, no band flashes.
  clock: telem.numberSourceSpecZ.default(telem.noopNumericSourceSpec),
  scale: color.scaleZ,
  // borderRadius rounds the corners of the track, in px.
  borderRadius: border.crudeRadiusZ.optional(),
  // offNominal is whether the latest value is in a band that has a color and is not
  // normal. The strip sets it.
  offNominal: z.boolean().default(false),
});

// The least part of the track that a fill covers in a band, so its color shows.
const MIN_FILL = 0.04;
/** The strength of the color in the second half of a flash. */
export const FLASH_OPACITY = 0.25;
// The strength of the good values on a track in the color of a band.
const NOMINAL_OPACITY = 0.6;
// The pointer at the value, and its gap to the colors on each side, in px.
const POINTER_WIDTH = 2.5;
const POINTER_GAP = 1.25;
// How far the center of the pointer stays from the ends of the track, in px.
const POINTER_INSET = 3;
// The arrow that replaces the pointer past an end of the track, in px.
const ARROW_LENGTH = 6;
const ARROW_HEIGHT = 6.4;
// On a track under SLIM px tall, the pointer stands out past both edges by OVERHANG px.
const SLIM = 6;
const OVERHANG = 2;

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

// Fill is a part of the track in one color, from 0 to 1.
interface Fill extends bounds.Bounds {
  color: color.Color;
}

interface Pointer {
  // position is where the value sits along the track, from 0 to 1.
  position: number;
  pastEnd: End | null;
}

interface Layout extends render.BoxedLayout {
  transform: scale.XY;
  track: box.Box;
  radius?: border.CrudeRadius;
  // fills holds the colors on the track, in the order they draw.
  fills: Fill[];
  pointer?: Pointer;
  // overhang is how far the pointer stands out past the edges of the track, in px.
  overhang: number;
}

interface InternalState {
  live: live.Live<number>;
  clock: telem.NumberSource;
  stopClock?: destructor.Destructor;
  scale: color.Scale;
  extent: bounds.Bounds;
  // nominal holds the parts of the track with good values.
  nominal: bounds.Bounds[];
}

/**
 * BandStrip draws the latest value on a strip of threshold bands. A pointer shows where
 * the value sits. When its band is off nominal, the whole strip takes the color of the
 * band, and the good values stay visible in a weaker one. A strip that does not tell
 * its good values from the rest fills up to the value instead.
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
    i.scale = { ...state.scale, bands: color.sortBands(state.scale.bands) };
    i.extent = extent(i.scale.bands);
    i.nominal = nominalZones(i.scale.bands);
    i.live = new live.Live(ctx, i.live, this, {
      source: state.source,
      onChange: () => this.syncOffNominal(),
    });
    this.syncOffNominal();
    i.clock = telem.useSource(ctx, state.clock, i.clock);
    i.stopClock?.();
    i.stopClock = i.clock.onChange(() => {
      if (this.flashes(this.match())) i.live.requestRender("data");
    });
  }

  override afterDelete(): void {
    const { internal: i } = this;
    i.stopClock?.();
    i.clock.cleanup?.();
    i.live.cleanup();
  }

  private match(): color.ScaleMatch | null {
    const { live, scale } = this.internal;
    const { bands } = scale;
    const value = live.source.value().data;
    const match = color.matchScale(scale, value);
    if (match != null || Number.isNaN(value) || !isOpenBelow(bands)) return match;
    return { band: bands[0], color: bands[0].color };
  }

  // Only a change crosses to the page, so a new sample costs it nothing.
  private syncOffNominal(): void {
    const band = this.match()?.band;
    const offNominal = band != null && isOffNominal(band);
    if (offNominal !== this.state.offNominal)
      this.setState((s) => ({ ...s, offNominal }));
  }

  private flashes(match: color.ScaleMatch | null): boolean {
    return match?.band.flashing === true && !this.state.stale;
  }

  // paint returns c as the track shows it now: weaker while stale or in the second half
  // of a flash.
  private paint(c: color.Color, match: color.ScaleMatch | null): color.Color {
    const { live, clock } = this.internal;
    const { gray } = live.theme.colors;
    if (this.state.stale) return weaken(c, gray.l1, staleness.OPACITY);
    if (this.flashes(match) && clock.value().data % 2 === 1)
      return weaken(c, gray.l1, FLASH_OPACITY);
    return c;
  }

  private fills(match: color.ScaleMatch | null, value: number): Fill[] {
    const { live, extent, nominal } = this.internal;
    const { gray } = live.theme.colors;
    if (nominal.length === 0) {
      const at = position(extent, value);
      const upper = match == null ? at : Math.max(at, MIN_FILL);
      const hasColor = match != null && color.opacity(match.color) > 0;
      const c = hasColor ? match.color : gray.l9;
      return [{ lower: 0, upper, color: this.paint(c, match) }];
    }
    if (match == null || !isOffNominal(match.band)) return [];
    // A smooth scale blends toward the next band, so the band's own color is clearer.
    const c = this.paint(match.band.color, match);
    const weak = weaken(c, gray.l1, NOMINAL_OPACITY);
    return [
      { lower: 0, upper: 1, color: c },
      ...nominal.map((zone) => ({ ...zone, color: weak })),
    ];
  }

  layout({ viewportScale }: LayoutContext): Layout | null {
    const { live, extent, nominal } = this.internal;
    live.fade.step();
    const { box: track, borderRadius: radius } = this.state;
    const value = live.source.value().data;
    if (box.areaIsZero(track) || Number.isNaN(value)) return null;
    const height = box.height(track);
    const isSlim = height < SLIM;
    // The arrow is taller than the pointer, so it sets the room of a slim track.
    const bleed = isSlim ? (ARROW_HEIGHT - height) / 2 + POINTER_GAP : 0;
    return {
      box: viewportScale.box(
        box.construct(
          xy.translate(box.topLeft(track), { x: 0, y: -bleed }),
          box.width(track),
          height + 2 * bleed,
        ),
      ),
      transform: viewportScale,
      track,
      radius,
      fills: this.fills(this.match(), value),
      pointer:
        nominal.length === 0
          ? undefined
          : { position: position(extent, value), pastEnd: pastEnd(extent, value) },
      overhang: isSlim ? OVERHANG : 0,
    };
  }

  draw(layout: Layout | null): void {
    if (layout == null) return;
    const { track, fills, overhang } = layout;
    const { live } = this.internal;
    const canvas = live.renderCtx.upper2d;
    canvas.setTransform(layout.transform);
    canvas.globalAlpha = live.fade.opacity;
    const release = canvas.scissor(track, xy.ZERO, layout.radius);
    const { x, y } = box.topLeft(track);
    fills.forEach(({ lower, upper, color: c }) => {
      canvas.fillStyle = color.hex(fade.ink(c, this.state.faded));
      canvas.fillRect(
        x + lower * box.width(track),
        y,
        (upper - lower) * box.width(track),
        box.height(track),
      );
    });
    // A pointer that stands out draws outside the track, and any other inside its round
    // corners.
    if (overhang === 0) this.drawPointer(layout);
    release();
    if (overhang > 0) this.drawPointer(layout);
  }

  private drawPointer({ track, pointer, overhang }: Layout): void {
    if (pointer == null) return;
    const { live } = this.internal;
    const { stale, faded } = this.state;
    const { gray } = live.theme.colors;
    const canvas = live.renderCtx.upper2d;
    const left = box.left(track) + POINTER_INSET;
    const right = box.right(track) - POINTER_INSET;
    const drawBar = (grow: number): void => {
      const at = box.left(track) + pointer.position * box.width(track);
      canvas.fillRect(
        bounds.clamp({ lower: left, upper: right }, at) - POINTER_WIDTH / 2 - grow,
        box.top(track) - overhang,
        POINTER_WIDTH + 2 * grow,
        box.height(track) + 2 * overhang,
      );
    };
    const drawArrow = (grow: number): void => {
      const [tip, out] = pointer.pastEnd === "lower" ? [left, -1] : [right, 1];
      const back = tip - out * (ARROW_LENGTH + grow);
      const mid = box.top(track) + box.height(track) / 2;
      canvas.beginPath();
      canvas.moveTo(tip + out * grow, mid);
      canvas.lineTo(back, mid - ARROW_HEIGHT / 2 - grow);
      canvas.lineTo(back, mid + ARROW_HEIGHT / 2 + grow);
      canvas.closePath();
      canvas.fill();
    };
    const drawShape = pointer.pastEnd == null ? drawBar : drawArrow;
    const ink = stale ? weaken(gray.l11, gray.l1, staleness.OPACITY) : gray.l11;
    canvas.fillStyle = color.hex(gray.l1);
    drawShape(POINTER_GAP);
    canvas.fillStyle = color.hex(fade.ink(ink, faded));
    drawShape(0);
  }

  afterDraw(): void {
    this.internal.live.continueFade();
  }
}

export const REGISTRY: aether.ComponentRegistry = {
  [BandStrip.TYPE]: BandStrip,
};

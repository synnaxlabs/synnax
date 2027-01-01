// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { border, bounds, box, color, type scale, xy } from "@synnaxlabs/x";

import { aether } from "@/aether/aether";
import { telem } from "@/telem/aether";
import { bands } from "@/vis/bands/aether";
import { extent } from "@/vis/bandStrip/aether/extent";
import { fade } from "@/vis/fade/aether";
import { live } from "@/vis/live/aether";
import { render } from "@/vis/render";
import { staleness } from "@/vis/staleness/aether";

export const stateZ = live.stateZ.extend(bands.stateZ.shape).extend({
  // box is the track that the value moves along.
  box: box.box,
  source: telem.numberSourceSpecZ.default(telem.noopNumericSourceSpec),
  // borderRadius rounds the corners of the track, in px.
  borderRadius: border.crudeRadiusZ.optional(),
});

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
  pastEnd: bands.End | null;
}

interface Layout extends render.BoxedLayout {
  transform: scale.XY;
  track: box.Box;
  radius?: border.CrudeRadius;
  // fills holds the colors on the track, in the order they draw.
  fills: Fill[];
  pointer: Pointer;
  // overhang is how far the pointer stands out past the edges of the track, in px.
  overhang: number;
}

interface InternalState {
  live: live.Live<number>;
  bands: bands.Bands;
  extent: bounds.Bounds;
  // nominal holds the parts of the track with good values.
  nominal: bounds.Bounds[];
}

/**
 * BandStrip draws the latest value on a strip of threshold bands. A pointer shows where
 * the value sits. When its band is off nominal, the whole strip takes the color of the
 * band, and the good values stay visible in a weaker one.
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
    i.live = new live.Live(ctx, i.live, this, {
      source: state.source,
      onChange: () => i.bands.sync(),
    });
    i.bands = new bands.Bands(ctx, i.bands, this, i.live);
    i.extent = extent(i.bands.sorted);
    i.nominal = bands.nominalZones(i.bands.sorted, i.extent);
  }

  override afterDelete(): void {
    const { internal: i } = this;
    i.bands.cleanup();
    i.live.cleanup();
  }

  private fills(match: color.ScaleMatch | null): Fill[] {
    if (match == null || !color.isOffNominal(match.band)) return [];
    const { bands: b, live, nominal } = this.internal;
    const { gray } = live.theme.colors;
    // A smooth scale blends toward the next band, so the band's own color is clearer.
    const c = b.paint(match.band.color, match);
    const weak = bands.weaken(c, gray.l1, bands.NOMINAL_OPACITY);
    return [
      { lower: 0, upper: 1, color: c },
      ...nominal.map((zone) => ({ ...zone, color: weak })),
    ];
  }

  layout({ viewportScale }: LayoutContext): Layout | null {
    const { live, extent } = this.internal;
    live.fade.step();
    const { box: track, borderRadius: radius } = this.state;
    const { data: value, mismatched } = live.source.value();
    if (box.areaIsZero(track) || Number.isNaN(value) || mismatched === true)
      return null;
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
      fills: this.fills(this.internal.bands.match()),
      pointer: {
        position: bands.position(extent, value),
        pastEnd: bands.pastEnd(extent, value),
      },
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
    const ink = stale ? bands.weaken(gray.l11, gray.l1, staleness.OPACITY) : gray.l11;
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

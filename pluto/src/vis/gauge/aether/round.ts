// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { bounds, color, type dimensions, xy } from "@synnaxlabs/x";

import type { draw2d } from "@/vis/draw2d";
import { ROUND, type RoundLook } from "@/vis/gauge/aether/look";
import {
  type Lane,
  type Lanes,
  lanesOf,
  type LanesOptions,
  type Place,
  type ReadingPlace,
  type TextSizes,
  type Tick,
  type Track,
} from "@/vis/gauge/aether/track";

const FULL_TURN = 2 * Math.PI;
const SWEEPS: Record<schematic.GaugeShape, number> = {
  half: FULL_TURN / 2,
  two_thirds: (FULL_TURN * 2) / 3,
  three_quarters: (FULL_TURN * 3) / 4,
};
// The room outside the target, in px.
const MARGIN = 3;
// The most of the radius that the ring takes, so a wide ring still has a hole.
const MAX_WIDTH = 0.6;
// The gap between the ring, or the numbers in it, and the value, in px.
const VALUE_GAP = 4;
const MIN_VALUE_SIZE = 10;
// The height of a digit as a part of its text size.
const DIGIT = 0.72;
// How far the value is over the center of half a ring, as a part of its text size.
const HALF_LIFT = 0.42;
// How far the numbers of the two ends are under the ends, in px.
const ENDS_DROP = 13;
// The gap between a tick and its number, in px.
const NUMBER_GAP = 5;

export interface RoundProps extends Omit<LanesOptions, "look"> {
  /** The top left of the gauge. */
  position: xy.XY;
  size: schematic.ComponentSize;
  shape: schematic.GaugeShape;
  /** Whether numbers go around the ring, in place of the two under its ends. */
  numbered: boolean;
}

/** Round is a track bent into a ring that is open at the bottom. */
export class Round implements Track {
  readonly lanes: Lanes;
  readonly dimensions: dimensions.Dimensions;
  readonly tick = { gap: 2, length: 6 };
  readonly ends: [Place, Place] | null;
  private readonly look: RoundLook;
  private readonly center: xy.XY;
  private readonly radius: number;
  private readonly start: number;
  private readonly sweep: number;
  private readonly isHalf: boolean;
  private readonly isNumbered: boolean;

  constructor({ position, size, shape, numbered, ...lanes }: RoundProps) {
    this.look = ROUND[size];
    const { width, target, unit } = this.look;
    this.isHalf = shape === "half";
    this.isNumbered = numbered && this.look.numbered;
    this.sweep = SWEEPS[shape];
    this.start = Math.PI / 2 + (FULL_TURN - this.sweep) / 2;
    this.radius = width / 2 - target - MARGIN;
    this.center = xy.translate(position, { x: width / 2, y: width / 2 });
    this.lanes = fit(lanesOf({ look: this.look, ...lanes }), this.radius * MAX_WIDTH);
    const hasEnds = this.look.numbered && !this.isNumbered;
    const place = (at: number): Place => ({
      position: xy.translateY(this.point(at, -this.lanes.width / 2), ENDS_DROP),
      justify: "center",
    });
    this.ends = hasEnds ? [place(0), place(1)] : null;
    // How far the ends of the ring are under its center.
    const drop = this.radius * Math.max(0, -Math.cos(this.sweep / 2));
    // With no numbers there, the room under the ends holds a target at one of them.
    let foot = hasEnds ? 20 : Math.ceil(target * 1.3 + 1);
    if (this.isHalf) foot = unit + 10;
    this.dimensions = { width, height: width / 2 + drop + foot };
  }

  private angle(at: number): number {
    return this.start + at * this.sweep;
  }

  point(at: number, out: number): xy.XY {
    return polar(this.center, this.angle(at), this.radius + out);
  }

  partOf(px: number, out: number): number {
    return px / (this.radius + out) / this.sweep;
  }

  outline(
    canvas: draw2d.Canvas,
    part: bounds.Bounds,
    lane: Lane,
    radius: bounds.Bounds,
  ): void {
    const inner = this.radius + lane.from;
    const outer = this.radius + lane.to;
    const { x, y } = this.center;
    const [lower, upper] = [this.angle(part.lower), this.angle(part.upper)];
    const most = ((upper - lower) * inner) / 2;
    const first = Math.min(radius.lower, most);
    const last = Math.min(radius.upper, most);
    const corner = (
      to: number,
      toR: number,
      next: number,
      nextR: number,
      r: number,
    ) => {
      const a = polar(this.center, to, toR);
      const b = polar(this.center, next, nextR);
      canvas.arcTo(a.x, a.y, b.x, b.y, r);
    };
    canvas.arc(x, y, outer, lower + first / outer, upper - last / outer);
    corner(upper, outer, upper, inner, last);
    corner(upper, inner, upper - last / inner, inner, last);
    canvas.arc(x, y, inner, upper - last / inner, lower + first / inner, true);
    corner(lower, inner, lower, outer, first);
    corner(lower, outer, lower + first / outer, outer, first);
    canvas.closePath();
  }

  line(canvas: draw2d.Canvas, { lower, upper }: bounds.Bounds, out: number): void {
    const { x, y } = this.center;
    canvas.arc(x, y, this.radius + out, this.angle(lower), this.angle(upper));
  }

  gradient(
    canvas: draw2d.Canvas,
    { lower, upper }: bounds.Bounds,
    from: color.Color,
    to: color.Color,
  ): CanvasGradient {
    const span = (upper - lower) * this.sweep;
    // The two colors meet across from the part, so neither shows at its other end.
    const rest = (FULL_TURN - span) / 2;
    const { x, y } = this.center;
    const gradient = canvas.createConicGradient(this.angle(lower) - rest, x, y);
    gradient.addColorStop(rest / FULL_TURN, color.hex(from));
    gradient.addColorStop((rest + span) / FULL_TURN, color.hex(to));
    return gradient;
  }

  beside({ at, length }: Tick, { width, height }: dimensions.Dimensions): Place {
    const end = this.point(at, -this.lanes.width - this.tick.gap - length - NUMBER_GAP);
    const unit = { lower: -1, upper: 1 };
    const angle = this.angle(at);
    const [x, y] = [Math.cos(angle), Math.sin(angle)];
    // The number is level with its tick until the tick is steep, then under it.
    const steep = Math.sign(y) * Math.max(0, Math.abs(y) - 0.5) * 2;
    return {
      position: {
        x: end.x - (bounds.clamp(unit, x * 1.5) * width) / 2,
        y: end.y - bounds.clamp(unit, steep) * height * (DIGIT / 2),
      },
      justify: "center",
    };
  }

  valueSize({ widest, number }: TextSizes): number {
    const { value, valueInTwo, valueInNumbers } = this.look;
    let size = value;
    if (this.isNumbered) size = valueInNumbers;
    else if (this.lanes.limits != null && this.lanes.color != null) size = valueInTwo;
    const { gap, length } = this.tick;
    const numbers = this.isNumbered ? gap + length + NUMBER_GAP + number : 0;
    const room = this.radius - this.lanes.width - numbers - VALUE_GAP;
    // The corners of the value that are the farthest from the center touch the ring
    // first.
    const top = DIGIT / 2 + (this.isHalf ? HALF_LIFT : 0);
    const most = Math.floor(room / Math.hypot(widest / 2, top));
    return Math.max(MIN_VALUE_SIZE, Math.min(size, most));
  }

  reading(valueSize: number): ReadingPlace {
    const lift = this.isHalf ? valueSize * HALF_LIFT : this.look.lift;
    const value = xy.translateY(this.center, -lift);
    const drop = valueSize / 2 + this.look.unit * 0.75;
    return {
      value: { position: value, justify: "center" },
      unit: { position: xy.translateY(value, drop), justify: "center" },
    };
  }
}

const polar = ({ x, y }: xy.XY, angle: number, radius: number): xy.XY => ({
  x: x + radius * Math.cos(angle),
  y: y + radius * Math.sin(angle),
});

// fit returns the lanes no wider than width, each one narrower by the same ratio.
const fit = (lanes: Lanes, width: number): Lanes => {
  const ratio = Math.min(1, width / lanes.width);
  const scale = (lane: Lane | null): Lane | null =>
    lane == null ? null : { from: lane.from * ratio, to: lane.to * ratio };
  return {
    width: lanes.width * ratio,
    limits: scale(lanes.limits),
    color: scale(lanes.color),
  };
};

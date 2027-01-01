// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { type bounds, color, type dimensions, type direction, xy } from "@synnaxlabs/x";

import type { draw2d } from "@/vis/draw2d";
import { STRAIGHT, type StraightLook } from "@/vis/gauge/aether/look";
import {
  type Lane,
  type Lanes,
  lanesOf,
  type LanesOptions,
  type Place,
  type ReadingPlace,
  type Tick,
  type Track,
} from "@/vis/gauge/aether/track";

// The gap between the value and the bar or the target under it, in px.
const VALUE_GAP = 10;
// The room over and under a bar that stands, in px.
const END_ROOM = 8;
// The gap between the value and its unit, in px.
const UNIT_GAP = 4;
// The gap between the outer edge of the bar and the target, in px.
const TARGET_GAP = 2;

export interface StraightProps extends Omit<LanesOptions, "look"> {
  /** The top left of the scale. */
  position: xy.XY;
  size: schematic.ComponentSize;
  /** The direction that the value moves in: up, or from left to right. */
  direction: direction.Direction;
  /** The length of the bar, in px. */
  length: number;
  /** Whether numbers go along the bar. */
  numbered: boolean;
  /** Whether the bar has no number over it, so it needs no room there. */
  valueHidden: boolean;
}

/**
 * Straight is a track that stands or lies, with the value over it. The target is on the
 * left of a bar that stands and over one that lies, and the numbers are across from it.
 */
export class Straight implements Track {
  readonly lanes: Lanes;
  readonly dimensions: dimensions.Dimensions;
  readonly tick = { gap: 3, length: 5 };
  readonly ends = null;
  private readonly look: StraightLook;
  private readonly position: xy.XY;
  private readonly length: number;
  private readonly stands: boolean;
  // Where the low end of the outer edge is.
  private readonly origin: xy.XY;

  constructor({
    position,
    size,
    direction,
    length,
    numbered,
    valueHidden,
    ...lanes
  }: StraightProps) {
    this.look = STRAIGHT[size];
    this.lanes = lanesOf({ look: this.look, ...lanes });
    this.position = position;
    this.length = length;
    this.stands = direction === "y";
    const { value, side, pad, target } = this.look;
    const head = valueHidden ? 0 : value + VALUE_GAP;
    if (this.stands) {
      const top = valueHidden ? END_ROOM : head;
      this.origin = xy.translate(position, { x: side, y: top + length });
      this.dimensions = {
        width: this.lanes.width + 2 * side,
        height: top + length + END_ROOM,
      };
      return;
    }
    const top = head + Math.ceil(target + TARGET_GAP);
    this.origin = xy.translate(position, { x: pad, y: top });
    const foot = numbered && this.look.numbered ? 22 : 6;
    this.dimensions = {
      width: length + 2 * pad,
      height: top + this.lanes.width + foot,
    };
  }

  point(at: number, out: number): xy.XY {
    const { x, y } = this.origin;
    if (this.stands) return { x: x - out, y: y - at * this.length };
    return { x: x + at * this.length, y: y - out };
  }

  partOf(px: number): number {
    return px / this.length;
  }

  outline(
    canvas: draw2d.Canvas,
    { lower, upper }: bounds.Bounds,
    { from, to }: Lane,
    radius: bounds.Bounds,
  ): void {
    const most = ((upper - lower) * this.length) / 2;
    const corner = (at: number, out: number, next: xy.XY, r: number): void => {
      const { x, y } = this.point(at, out);
      canvas.arcTo(x, y, next.x, next.y, Math.min(r, most));
    };
    const start = this.point(lower, (from + to) / 2);
    canvas.moveTo(start.x, start.y);
    corner(lower, to, this.point(upper, to), radius.lower);
    corner(upper, to, this.point(upper, from), radius.upper);
    corner(upper, from, this.point(lower, from), radius.upper);
    corner(lower, from, this.point(lower, to), radius.lower);
    canvas.closePath();
  }

  line(canvas: draw2d.Canvas, { lower, upper }: bounds.Bounds, out: number): void {
    const [a, b] = [this.point(lower, out), this.point(upper, out)];
    canvas.moveTo(a.x, a.y);
    canvas.lineTo(b.x, b.y);
  }

  gradient(
    canvas: draw2d.Canvas,
    { lower, upper }: bounds.Bounds,
    from: color.Color,
    to: color.Color,
  ): CanvasGradient {
    const [a, b] = [this.point(lower, 0), this.point(upper, 0)];
    const gradient = canvas.createLinearGradient(a.x, a.y, b.x, b.y);
    gradient.addColorStop(0, color.hex(from));
    gradient.addColorStop(1, color.hex(to));
    return gradient;
  }

  beside({ at, length }: Tick): Place {
    const gap = this.stands ? 5 : 10;
    return {
      position: this.point(at, -this.lanes.width - this.tick.gap - length - gap),
      justify: this.stands ? "left" : "center",
    };
  }

  valueSize(): number {
    return this.look.value;
  }

  reading(valueSize: number, valueWidth: number, unitWidth: number): ReadingPlace {
    const gap = unitWidth > 0 ? UNIT_GAP : 0;
    const value = xy.translate(this.position, {
      x: (this.dimensions.width - valueWidth - gap - unitWidth) / 2,
      y: valueSize / 2,
    });
    return {
      value: { position: value, justify: "left" },
      unit: {
        position: xy.translate(value, {
          x: valueWidth + gap,
          // The smaller unit sits lower, so both are close to one baseline.
          y: (valueSize - this.look.unit) * 0.3,
        }),
        justify: "left",
      },
    };
  }
}

// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type bounds, color, type direction, type xy } from "@synnaxlabs/x";

import type { draw2d } from "@/vis/draw2d";
import type { Lane, Path } from "@/vis/gauge/aether/track";

export interface BarProps {
  /** Where the low end of the outer edge is. */
  origin: xy.XY;
  /** The direction that the value moves in: up, or from left to right. */
  direction: direction.Direction;
  /** The length of the bar, in px. */
  length: number;
  /** The outer edge is the left or the top one, unless the bar is flipped. */
  flipped?: boolean;
}

/** Bar is a path that is straight. */
export class Bar implements Path {
  private readonly origin: xy.XY;
  private readonly length: number;
  private readonly stands: boolean;
  private readonly outward: number;

  constructor({ origin, direction, length, flipped = false }: BarProps) {
    this.origin = origin;
    this.length = length;
    this.stands = direction === "y";
    this.outward = flipped ? 1 : -1;
  }

  point(at: number, out: number): xy.XY {
    const { x, y } = this.origin;
    const off = this.outward * out;
    if (this.stands) return { x: x + off, y: y - at * this.length };
    return { x: x + at * this.length, y: y + off };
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
}

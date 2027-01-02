// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type bounds, color, type xy } from "@synnaxlabs/x";

import type { draw2d } from "@/vis/draw2d";
import type { Lane, Path } from "@/vis/gauge/aether/track";

const FULL_TURN = 2 * Math.PI;

export interface ArcProps {
  center: xy.XY;
  /** The radius of the outer edge, in px. */
  radius: number;
  /** How far the arc turns, in radians. It is open at the bottom. */
  sweep: number;
}

/** Arc is a path that is bent around a center. */
export class Arc implements Path {
  readonly center: xy.XY;
  readonly radius: number;
  private readonly sweep: number;
  private readonly start: number;

  constructor({ center, radius, sweep }: ArcProps) {
    this.center = center;
    this.radius = radius;
    this.sweep = sweep;
    this.start = Math.PI / 2 + (FULL_TURN - sweep) / 2;
  }

  /** @returns the angle of a point, in radians. */
  angle(at: number): number {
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
}

const polar = ({ x, y }: xy.XY, angle: number, radius: number): xy.XY => ({
  x: x + radius * Math.cos(angle),
  y: y + radius * Math.sin(angle),
});

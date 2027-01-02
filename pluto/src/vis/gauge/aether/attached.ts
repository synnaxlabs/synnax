// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type bounds, box, type dimensions, type location, xy } from "@synnaxlabs/x";

import { Bar } from "@/vis/gauge/aether/bar";
import { NUMBER_SIZE } from "@/vis/gauge/aether/look";
import type {
  Lanes,
  Place,
  Target,
  Tick,
  Ticks,
  Track,
} from "@/vis/gauge/aether/track";

const WIDTH = 3;
const TICK = { gap: 3, length: 5 };
// The gap between a tick and its number, in px.
const NUMBER_GAP = 5;
// The height of the target, and the gap between it and the bar with and without ticks.
// With ticks it takes their ends, so it needs no room of its own.
const TARGET = 5;
const TARGET_GAP = { ticks: 4.5, bare: 2 };
// The least length with room for the numbers of a longer scale, in px.
const MIN_ROUND_LENGTH = 160;
// The least distance between two numbers, in px.
const NUMBER_ROOM = 18;

/**
 * @returns the room from the body's edge of the bar to the far side of its numbers, in
 * px. With no numbers, it holds the target.
 * @param numberWidth - The width of the widest number, or 0 with no numbers.
 */
export const attachedRoom = (numberWidth: number): number => {
  if (numberWidth === 0) return WIDTH + TARGET_GAP.bare + TARGET;
  return WIDTH + TICK.gap + TICK.length + NUMBER_GAP + numberWidth;
};

// A short track has no room for round numbers, so it shows its ends, and its middle
// where that fits.
const ticksOf = (length: number): Ticks => {
  if (length >= MIN_ROUND_LENGTH) return { by: "round" };
  const count = Math.min(2, Math.floor(length / NUMBER_ROOM));
  return count === 0 ? { by: "none" } : { by: "parts", count };
};

export interface AttachedProps {
  /** The top of the edge of the bar by the body. */
  position: xy.XY;
  /** The side of the body that the bar stands on. */
  side: location.X;
  /** The length of the bar, in px. A body with no room can give one below zero. */
  length: number;
  /** Whether numbers go along the bar. */
  numbered: boolean;
  /** Whether the value has threshold bands. */
  banded: boolean;
  /** The parts that something draws over, in px down from the position. */
  covered: bounds.Bounds[];
}

/**
 * Attached is a slim track that stands beside a body, such as a tank. Its numbers and
 * its target are on the side away from the body, and it shows no value.
 */
export class Attached implements Track {
  readonly path: Bar;
  readonly lanes: Lanes;
  readonly box: box.Box;
  readonly tick = TICK;
  readonly ticks: Ticks;
  readonly numberSize = NUMBER_SIZE;
  readonly pointer = 2;
  readonly target: Target;
  readonly ends = null;
  readonly reading = null;
  private readonly top: number;
  private readonly justify: CanvasTextAlign;
  private readonly covered: bounds.Bounds[];

  constructor({ position, side, numbered, banded, covered, ...rest }: AttachedProps) {
    const length = Math.max(0, rest.length);
    this.path = new Bar({
      origin: xy.translateY(position, length),
      direction: "y",
      length,
      flipped: side === "left",
    });
    const whole = { from: -WIDTH, to: 0 };
    this.lanes = {
      width: WIDTH,
      limits: banded ? whole : null,
      color: banded ? null : whole,
    };
    this.ticks = numbered ? ticksOf(length) : { by: "none" };
    const gap = this.ticks.by === "none" ? TARGET_GAP.bare : TARGET_GAP.ticks;
    const tip = -WIDTH - gap;
    this.target = { tip, end: tip - TARGET, line: 1.5 };
    this.box = box.bound([this.path.point(0, 0), this.path.point(1, this.target.end)]);
    this.top = position.y;
    this.justify = side === "left" ? "right" : "left";
    this.covered = covered;
  }

  beside({ at, length }: Tick, { height }: dimensions.Dimensions): Place | null {
    const out = -WIDTH - TICK.gap - length - NUMBER_GAP;
    const position = this.path.point(at, out);
    const y = position.y - this.top;
    const isCovered = this.covered.some(
      ({ lower, upper }) => y + height / 2 > lower && y - height / 2 < upper,
    );
    return isCovered ? null : { position, justify: this.justify };
  }
}

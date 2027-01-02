// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { bounds, box, type dimensions, xy } from "@synnaxlabs/x";

import { Arc } from "@/vis/gauge/aether/arc";
import { ROUND, type RoundLook, targetOf, ticksOf } from "@/vis/gauge/aether/look";
import {
  type Lane,
  type Lanes,
  lanesOf,
  type LanesOptions,
  type Place,
  type Reading,
  type ReadingPlace,
  type Target,
  type TextSizes,
  type Tick,
  type Ticks,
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
  readonly path: Arc;
  readonly lanes: Lanes;
  readonly box: box.Box;
  readonly tick = { gap: 2, length: 6 };
  readonly ticks: Ticks;
  readonly numberSize: number;
  readonly pointer: number;
  readonly target: Target;
  readonly ends: [Place, Place] | null;
  readonly reading: Reading;
  private readonly look: RoundLook;
  private readonly isHalf: boolean;
  private readonly isNumbered: boolean;

  constructor({ position, size, shape, numbered, ...lanes }: RoundProps) {
    this.look = ROUND[size];
    const { width, target, unit } = this.look;
    this.isHalf = shape === "half";
    this.ticks = ticksOf(this.look, numbered);
    this.isNumbered = this.ticks.by === "round";
    this.numberSize = this.look.ends;
    this.pointer = this.look.pointer;
    this.target = targetOf(this.look);
    const sweep = SWEEPS[shape];
    const radius = width / 2 - target - MARGIN;
    const center = xy.translate(position, { x: width / 2, y: width / 2 });
    this.path = new Arc({ center, radius, sweep });
    this.lanes = fit(lanesOf({ look: this.look, ...lanes }), radius * MAX_WIDTH);
    const hasEnds = this.look.numbered && !this.isNumbered;
    const place = (at: number): Place => ({
      position: xy.translateY(this.path.point(at, -this.lanes.width / 2), ENDS_DROP),
      justify: "center",
    });
    this.ends = hasEnds ? [place(0), place(1)] : null;
    // How far the ends of the ring are under its center.
    const drop = radius * Math.max(0, -Math.cos(sweep / 2));
    // With no numbers there, the room under the ends holds a target at one of them.
    let foot = hasEnds ? 20 : Math.ceil(target * 1.3 + 1);
    if (this.isHalf) foot = unit + 10;
    this.box = box.construct(position, { width, height: width / 2 + drop + foot });
    this.reading = {
      unit,
      size: (texts) => this.valueSize(texts),
      place: (valueSize) => this.placeValue(valueSize),
    };
  }

  beside({ at, length }: Tick, { width, height }: dimensions.Dimensions): Place {
    const out = -this.lanes.width - this.tick.gap - length - NUMBER_GAP;
    const end = this.path.point(at, out);
    const unit = { lower: -1, upper: 1 };
    const angle = this.path.angle(at);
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

  private valueSize({ widest, number }: TextSizes): number {
    const { value, valueInTwo, valueInNumbers } = this.look;
    let size = value;
    if (this.isNumbered) size = valueInNumbers;
    else if (this.lanes.limits != null && this.lanes.color != null) size = valueInTwo;
    const { gap, length } = this.tick;
    const numbers = this.isNumbered ? gap + length + NUMBER_GAP + number : 0;
    const room = this.path.radius - this.lanes.width - numbers - VALUE_GAP;
    // The corners of the value that are the farthest from the center touch the ring
    // first.
    const top = DIGIT / 2 + (this.isHalf ? HALF_LIFT : 0);
    const most = Math.floor(room / Math.hypot(widest / 2, top));
    return Math.max(MIN_VALUE_SIZE, Math.min(size, most));
  }

  private placeValue(valueSize: number): ReadingPlace {
    const lift = this.isHalf ? valueSize * HALF_LIFT : this.look.lift;
    const value = xy.translateY(this.path.center, -lift);
    const drop = valueSize / 2 + this.look.unit * 0.75;
    return {
      value: { position: value, justify: "center" },
      unit: { position: xy.translateY(value, drop), justify: "center" },
    };
  }
}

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

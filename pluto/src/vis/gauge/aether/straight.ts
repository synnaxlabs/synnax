// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { box, type direction, xy } from "@synnaxlabs/x";

import { Bar } from "@/vis/gauge/aether/bar";
import { NUMBER_SIZE, STRAIGHT, targetOf, ticksOf } from "@/vis/gauge/aether/look";
import {
  type Lanes,
  lanesOf,
  type LanesOptions,
  type Place,
  type Reading,
  type Target,
  type Tick,
  type Ticks,
  type Track,
} from "@/vis/gauge/aether/track";

// The gap between the value and the bar or the target under it, in px.
const VALUE_GAP = 10;
// The room over and under a bar that stands, in px.
const END_ROOM = 8;
// The gap between the value and its unit, in px.
const UNIT_GAP = 4;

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
  /** Whether the bar has no readout over it, so it needs no room there. */
  readoutHidden: boolean;
}

/**
 * Straight is a track that stands or lies, with the value over it. The target is on the
 * left of a bar that stands and over one that lies, and the numbers are across from it.
 */
export class Straight implements Track {
  readonly path: Bar;
  readonly lanes: Lanes;
  readonly box: box.Box;
  readonly tick = { gap: 3, length: 5 };
  readonly ticks: Ticks;
  readonly numberSize = NUMBER_SIZE;
  readonly pointer: number;
  readonly target: Target;
  readonly ends = null;
  readonly reading: Reading | null;
  private readonly stands: boolean;

  constructor({
    position,
    size,
    direction,
    length,
    numbered,
    readoutHidden,
    ...lanes
  }: StraightProps) {
    const look = STRAIGHT[size];
    const { value, unit, side, pad } = look;
    this.lanes = lanesOf({ look, ...lanes });
    this.ticks = ticksOf(look, numbered);
    this.pointer = look.pointer;
    this.target = targetOf(look);
    this.stands = direction === "y";
    const head = readoutHidden ? 0 : value + VALUE_GAP;
    let origin: xy.XY;
    let width: number;
    let height: number;
    if (this.stands) {
      const top = readoutHidden ? END_ROOM : head;
      origin = { x: side, y: top + length };
      width = this.lanes.width + 2 * side;
      height = top + length + END_ROOM;
    } else {
      const top = head + Math.ceil(this.target.end);
      origin = { x: pad, y: top };
      width = length + 2 * pad;
      height = top + this.lanes.width + (this.ticks.by === "round" ? 22 : 6);
    }
    this.path = new Bar({ origin: xy.translate(position, origin), direction, length });
    this.box = box.construct(position, { width, height });
    if (readoutHidden) {
      this.reading = null;
      return;
    }
    this.reading = {
      unit,
      size: () => value,
      place: (valueSize, valueWidth, unitWidth) => {
        const gap = unitWidth > 0 ? UNIT_GAP : 0;
        const at = xy.translate(position, {
          x: (width - valueWidth - gap - unitWidth) / 2,
          y: valueSize / 2,
        });
        return {
          value: { position: at, justify: "left" },
          unit: {
            position: xy.translate(at, {
              x: valueWidth + gap,
              // The smaller unit sits lower, so both are close to one baseline.
              y: (valueSize - unit) * 0.3,
            }),
            justify: "left",
          },
        };
      },
    };
  }

  beside({ at, length }: Tick): Place {
    const gap = this.stands ? 5 : 10;
    return {
      position: this.path.point(at, -this.lanes.width - this.tick.gap - length - gap),
      justify: this.stands ? "left" : "center",
    };
  }
}

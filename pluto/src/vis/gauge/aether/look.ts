// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";

import type { Target, Ticks } from "@/vis/gauge/aether/track";

type Size = schematic.ComponentSize;

/** The gap between the outer edge of the track and the target, in px. */
const TARGET_GAP = 2;
/** The text size of the numbers along a straight track, in px. */
export const NUMBER_SIZE = 11;

/** The lengths that the ring and the straight bar of one size share, in px. */
interface SharedLook {
  /** The text size of the unit. */
  unit: number;
  /** The width of the pointer at the value. */
  pointer: number;
  /** The height of the triangle at the target. */
  target: number;
  /** The widths of the limits and of the color when each has its own track. */
  limits: number;
  color: number;
  /** The gap between those two. */
  gap: number;
  /** Whether the size has room for numbers along the track. */
  numbered: boolean;
}

/** The lengths of a gauge of one size, in px. */
export interface RoundLook extends SharedLook {
  /** The width of the gauge. */
  width: number;
  /** The width of a ring alone. */
  track: number;
  /** The text size of the value: alone, in two rings, and in a ring with numbers. */
  value: number;
  valueInTwo: number;
  valueInNumbers: number;
  /** How far the value is over the center of the ring. */
  lift: number;
  /** The text size of the numbers under the ends of the ring. */
  ends: number;
}

/** The lengths of a scale of one size, in px. */
export interface StraightLook extends SharedLook {
  /** The width of a bar alone. */
  track: number;
  /** The text size of the value. */
  value: number;
  /** The room on each side of a bar that stands. */
  side: number;
  /** The room past each end of a bar that lies. */
  pad: number;
}

const TINY: SharedLook = {
  unit: 10,
  pointer: 2,
  target: 5,
  limits: 2.5,
  color: 2.5,
  gap: 1.5,
  numbered: false,
};
const SMALL: SharedLook = {
  unit: 11,
  pointer: 2.5,
  target: 6,
  limits: 3,
  color: 3,
  gap: 1.5,
  numbered: false,
};
const MEDIUM: SharedLook = {
  unit: 12,
  pointer: 3,
  target: 7.5,
  limits: 5,
  color: 5,
  gap: 2,
  numbered: true,
};
const LARGE: SharedLook = {
  unit: 15,
  pointer: 3.5,
  target: 8.5,
  limits: 6,
  color: 6,
  gap: 2,
  numbered: true,
};
const HUGE: SharedLook = {
  unit: 18,
  pointer: 4,
  target: 10,
  limits: 7,
  color: 7,
  gap: 2.5,
  numbered: true,
};

export const ROUND: Record<Size, RoundLook> = {
  tiny: {
    ...TINY,
    width: 80,
    track: 4,
    value: 13,
    valueInTwo: 13,
    valueInNumbers: 13,
    lift: 3,
    ends: 11,
  },
  small: {
    ...SMALL,
    width: 100,
    track: 5,
    value: 16,
    valueInTwo: 16,
    valueInNumbers: 16,
    lift: 3,
    ends: 11,
  },
  medium: {
    ...MEDIUM,
    width: 150,
    track: 7,
    value: 24,
    valueInTwo: 24,
    valueInNumbers: 24,
    lift: 3,
    ends: 11,
  },
  large: {
    ...LARGE,
    width: 190,
    track: 10,
    value: 42,
    valueInTwo: 38,
    valueInNumbers: 33,
    lift: 4,
    ends: 11,
  },
  huge: {
    ...HUGE,
    width: 240,
    track: 13,
    value: 64,
    valueInTwo: 56,
    valueInNumbers: 44,
    lift: 6,
    ends: 12,
  },
};

export const STRAIGHT: Record<Size, StraightLook> = {
  tiny: { ...TINY, track: 4, value: 13, side: 26, pad: 6 },
  small: { ...SMALL, track: 5, value: 16, side: 30, pad: 6 },
  medium: { ...MEDIUM, track: 9, value: 20, side: 48, pad: 16 },
  large: { ...LARGE, unit: 14, track: 11, value: 25, side: 52, pad: 16 },
  huge: { ...HUGE, unit: 16, track: 13, value: 32, side: 58, pad: 16 },
};

/** @returns whether a gauge and a scale of a size have room for numbers. */
export const takesNumbers = (size: Size): boolean => ROUND[size].numbered;

/** @returns where the target goes outside a ring or a straight bar. */
export const targetOf = ({ target }: SharedLook): Target => ({
  tip: TARGET_GAP,
  end: TARGET_GAP + target,
  line: 2.5,
});

/** @returns what the ticks go by. Zero is not at an end, so a tick says where it is. */
export const ticksOf = ({ numbered: fits }: SharedLook, numbered: boolean): Ticks =>
  numbered && fits ? { by: "round" } : { by: "zero", numbered: fits };

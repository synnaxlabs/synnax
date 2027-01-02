// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan } from "@synnaxlabs/x";

/** The delay at which a link has grown by one doubling. */
const FIRST_DOUBLING = TimeSpan.milliseconds(10);
const STEPS_IN_DOUBLING = 2;
/** How far a delay must go from its step to take another one. More than half a step. */
const HOLD = 0.8;

/** Where a delay is on the scale. It follows the logarithm, so 1 ms and 1 s fit. */
const placeOf = (delay: TimeSpan): number =>
  STEPS_IN_DOUBLING *
  Math.log2(1 + Math.max(0, delay.milliseconds) / FIRST_DOUBLING.milliseconds);

/** The step of a link whose delay nobody knows yet, as of one with 20 ms. */
export const UNKNOWN_STEP = Math.round(placeOf(TimeSpan.milliseconds(20)));

/** @returns a delay in words that a person can compare at a glance. */
export const delayText = (delay: TimeSpan): string => {
  const ms = Math.round(delay.milliseconds);
  if (ms < 1) return "<1 ms";
  return ms < 1000 ? `${ms} ms` : `${delay.seconds.toFixed(1)} s`;
};

/** The step of each link, by its key. */
export type Steps = Readonly<Record<string, number>>;

/**
 * @returns the step of each delay. A delay that stays near its last step keeps it, so a
 * link does not tremble with each reading. Gives back last when no step changed.
 */
export const settle = (
  delays: Readonly<Record<string, TimeSpan>>,
  last: Steps,
): Steps => {
  const next: Record<string, number> = { ...last };
  let isChanged = false;
  Object.entries(delays).forEach(([key, delay]) => {
    const place = placeOf(delay);
    const held = last[key];
    if (held != null && Math.abs(place - held) < HOLD) return;
    const step = Math.round(place);
    if (step === held) return;
    next[key] = step;
    isChanged = true;
  });
  return isChanged ? next : last;
};

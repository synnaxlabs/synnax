// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { DebouncedFn } from "@/scheduler/debounce";
import { createTimed } from "@/scheduler/timer";
import { type CrudeTimeSpan, TimeStamp } from "@/telem";

/** The function returned by throttle. It carries the same handles as a debounce. */
export type ThrottledFn<Args extends unknown[]> = DebouncedFn<Args>;

/**
 * @returns a function that calls `func` with its latest arguments at most once per
 * `waitFor`. The first call after a quiet period runs on the next task, so every call
 * made in the current task joins it. A zero `waitFor` calls `func` synchronously.
 */
export const throttle = <Args extends unknown[]>(
  func: (...args: Args) => void,
  waitFor: CrudeTimeSpan,
): ThrottledFn<Args> => {
  let lastInvokeTime: TimeStamp = TimeStamp.MIN;
  const invoke = (...args: Args): void => {
    lastInvokeTime = TimeStamp.now();
    func(...args);
  };
  return createTimed(invoke, waitFor, (period, pending) => {
    if (pending) return null;
    const remaining = period.sub(TimeStamp.since(lastInvokeTime));
    // A clock that moved backwards leaves more than a full period remaining.
    return remaining.valueOf() <= 0 || remaining.greaterThan(period)
      ? 0
      : remaining.milliseconds;
  });
};

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { DebouncedFn } from "@/scheduler/debounce";
import { type CrudeTimeSpan, TimeSpan } from "@/telem";

const noop = (): void => {};

/**
 * @returns a function that keeps the latest arguments of each call and calls `func`
 * with them when a timer fires. On each call, `delay` gets the period and whether a
 * timer is pending, and returns the milliseconds of a new timer, or null to keep the
 * pending one. A zero `waitFor` calls `func` synchronously.
 */
export const createTimed = <Args extends unknown[]>(
  func: (...args: Args) => void,
  waitFor: CrudeTimeSpan,
  delay: (period: TimeSpan, pending: boolean) => number | null,
): DebouncedFn<Args> => {
  const period = new TimeSpan(waitFor);
  if (period.valueOf() <= 0)
    return Object.assign((...args: Args) => func(...args), {
      cancel: noop,
      flush: noop,
    });
  let timeout: ReturnType<typeof setTimeout> | undefined;
  let latestArgs: Args | null = null;
  const invoke = (): void => {
    timeout = undefined;
    if (latestArgs === null) return;
    const args = latestArgs;
    latestArgs = null;
    func(...args);
  };
  const timed = (...args: Args): void => {
    latestArgs = args;
    const wait = delay(period, timeout !== undefined);
    if (wait === null) return;
    clearTimeout(timeout);
    timeout = setTimeout(invoke, wait);
  };
  const cancel = (): void => {
    clearTimeout(timeout);
    timeout = undefined;
    latestArgs = null;
  };
  const flush = (): void => {
    if (timeout === undefined) return;
    clearTimeout(timeout);
    invoke();
  };
  return Object.assign(timed, { cancel, flush });
};

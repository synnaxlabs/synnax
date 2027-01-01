// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ThrottledFn } from "@/scheduler/throttle";
import { type CrudeTimeSpan, TimeSpan } from "@/telem";

/** @returns A promise that resolves on the next microtask. */
export const nextMicrotask = (): Promise<void> => Promise.resolve();

/** @returns A promise that resolves on the next task, after pending microtasks run. */
export const nextTask = (): Promise<void> =>
  new Promise((resolve) => setTimeout(resolve, 0));

// A timer waits 4 ms or more after some repeats, and up to a minute in a hidden page. A
// message has no such wait.
const yieldTask = (): Promise<void> =>
  new Promise((resolve) => {
    const { port1, port2 } = new MessageChannel();
    port1.onmessage = () => {
      port1.close();
      resolve();
    };
    port2.postMessage(null);
  });

/**
 * Splits long work into tasks, so that the thread can draw and handle input between
 * them. Call pause between the steps of the work, and await what it returns.
 */
export class Slicer {
  private readonly budget: number;
  private started = performance.now();

  /** @param budget - How long a task works before it gives the thread back. */
  constructor(budget: CrudeTimeSpan = TimeSpan.milliseconds(8)) {
    this.budget = new TimeSpan(budget).milliseconds;
  }

  /** @returns undefined while the budget lasts, else a promise of the next task. */
  pause(): Promise<void> | undefined {
    if (performance.now() - this.started < this.budget) return undefined;
    return yieldTask().then(() => {
      this.started = performance.now();
    });
  }
}

/** @returns A promise that resolves on the next animation frame. */
export const nextFrame = (): Promise<void> =>
  new Promise((resolve) => requestAnimationFrame(() => resolve()));

export interface ThrottleToFrameOptions {
  /**
   * Whether a call after a frame with no call runs at once. The calls that follow it
   * join into one call in the next frame. A flush or a cancel also lets the next call
   * run at once.
   */
  leading?: boolean;
}

/**
 * @returns a function that calls `func` with its latest arguments at most once per
 * animation frame, in the frame unless `leading` runs it at once. `flush` makes a
 * pending call at once, and `cancel` drops it.
 */
export const throttleToFrame = <Args extends unknown[]>(
  func: (...args: Args) => void,
  { leading = false }: ThrottleToFrameOptions = {},
): ThrottledFn<Args> => {
  let frame: number | null = null;
  let latest: Args | null = null;
  const invoke = (): void => {
    if (latest === null) return;
    const args = latest;
    latest = null;
    func(...args);
  };
  const tick = (): void => {
    frame = null;
    if (latest === null) return;
    // A frame that calls keeps the next frame from calling at once.
    if (leading) frame = requestAnimationFrame(tick);
    invoke();
  };
  const throttled = (...args: Args): void => {
    latest = args;
    if (frame !== null) return;
    frame = requestAnimationFrame(tick);
    if (leading) invoke();
  };
  const cancel = (): void => {
    if (frame !== null) cancelAnimationFrame(frame);
    frame = null;
    latest = null;
  };
  const flush = (): void => {
    if (frame === null) return;
    cancelAnimationFrame(frame);
    frame = null;
    invoke();
  };
  return Object.assign(throttled, { cancel, flush });
};

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { timer, type TimeSpan } from "@synnaxlabs/x";

export const membership = Symbol("membership");
export type Predicate<P> = {
  [membership]?: (q: P, changed?: ReadonlySet<string>) => boolean;
};

// A projection adds fields from one reply to its members, outside the shared table.
// The accepted keys own it, so a superseded fetch cannot change a later answer.
export const project = Symbol("project");
export type Projected<T, V> = T & { [project]?: (record: V) => V };

// The Core can answer before a link changes and deliver the reply after the change.
export class Selection {
  invalid = false;
  readonly signal: AbortSignal;

  constructor(
    readonly growing: boolean,
    signal?: AbortSignal,
    readonly stop = new AbortController(),
  ) {
    this.signal =
      signal == null ? this.stop.signal : AbortSignal.any([signal, this.stop.signal]);
  }

  static async wait<T>(result: Promise<T>, signal: AbortSignal): Promise<T> {
    const { promise, reject } = Promise.withResolvers<never>();
    const abort = () => reject(signal.reason);
    if (signal.aborted) abort();
    else signal.addEventListener("abort", abort);
    try {
      return await Promise.race([result, promise]);
    } finally {
      signal.removeEventListener("abort", abort);
      signal.throwIfAborted();
    }
  }

  async delay(duration: TimeSpan): Promise<void> {
    const pause = timer.start(duration);
    try {
      await Selection.wait(pause.expired, this.signal);
    } finally {
      pause.cancel();
    }
  }
}

export type Attempt = Selection & { check?: () => void };

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { observe, scheduler } from "@synnaxlabs/x";

/** Problems holds the channels whose data a symbol lost. */
export interface Problems {
  /** The channels that stopped sending. */
  stale: channel.Key[];
  /**
   * The channels that have no data, or whose value names no entry. A local value that
   * names no entry has the channel 0.
   */
  unknown: channel.Key[];
}

/** Store counts the named symbols that show each problem of each channel. */
export interface Store {
  /** subscribe calls onChange at most once per frame, however many symbols change. */
  subscribe: (onChange: () => void) => () => void;
  /** has returns whether a named symbol shows the problem of the channel. */
  has: (problem: keyof Problems, ch: channel.Key) => boolean;
  /** add counts what a named symbol shows until a call of the returned function. */
  add: (problems: Problems) => () => void;
}

/** createStore creates an empty store. */
export const createStore = (): Store => {
  const counts = {
    stale: new Map<channel.Key, number>(),
    unknown: new Map<channel.Key, number>(),
  };
  const listeners = new observe.Observer<void>();
  const notify = scheduler.throttleToFrame(() => listeners.notify());
  const change = (problem: keyof Problems, channels: channel.Key[], by: number) => {
    const count = counts[problem];
    for (const ch of channels) {
      const next = (count.get(ch) ?? 0) + by;
      if (next === 0) count.delete(ch);
      else count.set(ch, next);
    }
  };
  const changeAll = ({ stale, unknown }: Problems, by: number): void => {
    change("stale", stale, by);
    change("unknown", unknown, by);
    notify();
  };
  return {
    subscribe: (onChange) => listeners.onChange(onChange),
    has: (problem, ch) => counts[problem].has(ch),
    add: (problems) => {
      changeAll(problems, 1);
      return () => changeAll(problems, -1);
    },
  };
};

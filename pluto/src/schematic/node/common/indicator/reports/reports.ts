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

/** Problems holds the channels whose data a symbol or a line lost, by what it lost. */
export interface Problems {
  /** The channels that stopped sending. */
  stale: channel.Key[];
  /** The channels that have sent nothing yet. */
  missing: channel.Key[];
  /**
   * The channels whose value names no entry. A local value that names no entry has the
   * channel 0.
   */
  unmatched: channel.Key[];
  /** The channels that the client could not load. */
  unreadable: channel.Key[];
}

/** Report is what is wrong with one symbol, or with one line. */
export interface Report extends Problems {
  /** The name that the schematic draws for the symbol, or empty when it draws none. */
  name: string;
  /** Whether a channel of the symbol no longer exists. */
  deleted: boolean;
  /** The pipe that a line is part of. The lines of one pipe share it. */
  pipe?: string;
}

/** Store holds what is wrong with the symbols and the lines of one schematic. The key
 * of a report is a node key or an edge key. */
export interface Store {
  /** subscribe calls onChange at most once per frame, however many reports change. */
  subscribe: (onChange: () => void) => () => void;
  /** has returns whether a symbol with a name reports the problem of the channel. */
  has: (problem: keyof Problems, ch: channel.Key) => boolean;
  /** all returns the live reports. Copy them to keep them. */
  all: () => ReadonlyMap<string, Report>;
  /** report holds what is wrong with the symbol or the line of the key until a call of
   * the returned function. */
  report: (key: string, report: Report) => () => void;
  /** wait marks the reports as not complete until a call of the returned function. */
  wait: () => () => void;
  /** isWaiting returns whether the reports are not complete yet. */
  isWaiting: () => boolean;
}

/** createStore creates an empty store. */
export const createStore = (): Store => {
  const reports = new Map<string, Report>();
  // How many symbols with a name report each problem of each channel.
  const counts: Record<keyof Problems, Map<channel.Key, number>> = {
    stale: new Map(),
    missing: new Map(),
    unmatched: new Map(),
    unreadable: new Map(),
  };
  const waits = new Set<symbol>();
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
  const changeAll = (report: Report, by: number): void => {
    if (report.name !== "") {
      change("stale", report.stale, by);
      change("missing", report.missing, by);
      change("unmatched", report.unmatched, by);
      change("unreadable", report.unreadable, by);
    }
    notify();
  };
  return {
    subscribe: (onChange) => listeners.onChange(onChange),
    has: (problem, ch) => counts[problem].has(ch),
    all: () => reports,
    report: (key, report) => {
      reports.set(key, report);
      changeAll(report, 1);
      return () => {
        if (reports.get(key) === report) reports.delete(key);
        changeAll(report, -1);
      };
    },
    wait: () => {
      const key = Symbol("wait");
      waits.add(key);
      return () => {
        if (waits.delete(key) && waits.size === 0) notify();
      };
    },
    isWaiting: () => waits.size > 0,
  };
};

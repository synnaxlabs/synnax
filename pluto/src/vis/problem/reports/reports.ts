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

/** Lost holds the channels whose data a part lost, by what it lost. */
export interface Lost {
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
  /** The channels that the Core deleted. */
  deleted: channel.Key[];
}

/** Report is what is wrong with one part, such as a symbol, a line, or a cell. */
export interface Report extends Lost {
  /** The name that shows for the part, or empty when none does. */
  name: string;
  /** Whether the part needs a channel and has none. */
  unset?: boolean;
  /** Parts that count as one share it, as the lines of a pipe do. */
  group?: string;
}

/** Store holds what is wrong with the parts of one view, by their keys. */
export interface Store {
  /** subscribe calls onChange at most once per frame, however many reports change. */
  subscribe: (onChange: () => void) => () => void;
  /** has returns whether a part with a name reports the problem of the channel. */
  has: (problem: keyof Lost, ch: channel.Key) => boolean;
  /** all returns the live reports. Copy them to keep them. */
  all: () => ReadonlyMap<string, Report>;
  /** report holds what is wrong with the part until a call of the returned function. */
  report: (key: string, report: Report) => () => void;
  /** wait marks the reports as not complete until a call of the returned function. */
  wait: () => () => void;
  /** isWaiting returns whether the reports are not complete yet. */
  isWaiting: () => boolean;
  /** subscribeFocus calls onChange when the focus changes, and on no new report. */
  subscribeFocus: (onChange: () => void) => () => void;
  /** getFocus returns the keys of the only parts to keep bright, or null for all. */
  getFocus: () => ReadonlySet<string> | null;
  setFocus: (parts: ReadonlySet<string> | null) => void;
}

/** createStore creates an empty store. */
export const createStore = (): Store => {
  const reports = new Map<string, Report>();
  // How many parts with a name report each problem of each channel.
  const counts: Record<keyof Lost, Map<channel.Key, number>> = {
    stale: new Map(),
    missing: new Map(),
    unmatched: new Map(),
    unreadable: new Map(),
    deleted: new Map(),
  };
  const waits = new Set<symbol>();
  const listeners = new observe.Observer<void>();
  let focus: ReadonlySet<string> | null = null;
  const focusListeners = new observe.Observer<void>();
  const notify = scheduler.throttleToFrame(() => listeners.notify());
  const change = (problem: keyof Lost, channels: channel.Key[], by: number) => {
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
      change("deleted", report.deleted, by);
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
    subscribeFocus: (onChange) => focusListeners.onChange(onChange),
    getFocus: () => focus,
    setFocus: (parts) => {
      if (focus === parts) return;
      focus = parts;
      focusListeners.notify();
    },
  };
};

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { useMemoArray, useMemoDeepEqual } from "@synnaxlabs/lyra/memo";
import { primitive, scheduler, TimeSpan } from "@synnaxlabs/x";
import {
  createContext,
  use,
  useEffect,
  useLayoutEffect,
  useState,
  useSyncExternalStore,
} from "react";

import type { Reports } from "@/vis/problem/reports";

export type Lost = Reports.Lost;
export type Report = Reports.Report;

const NONE: channel.Key[] = [];

/** @returns whether there is a problem to show. */
export const isShown = ({
  stale = NONE,
  missing = NONE,
  unmatched = NONE,
  unreadable = NONE,
  deleted = NONE,
}: Partial<Lost>): boolean =>
  stale.length > 0 ||
  missing.length > 0 ||
  unmatched.length > 0 ||
  unreadable.length > 0 ||
  deleted.length > 0;

export const StoreContext = createContext<Reports.Store | null>(null);
StoreContext.displayName = "Problem.StoreContext";

/** How long the first sample of a channel gets to arrive. */
export const GRACE = TimeSpan.seconds(1);

const subscribeNone = (): (() => void) => () => {};

/**
 * @returns the channels among silent, which have sent nothing, whose first sample is
 * late. Each has a second from when the part starts to read it, so a part shows no
 * problem while its first sample is on its way. Outside a Provider none has any time.
 */
export const useMissing = (silent: channel.Key[]): channel.Key[] => {
  const store = use(StoreContext);
  const set = useMemoArray(silent.filter((ch) => primitive.isNonZero(ch)));
  const [late, setLate] = useState<readonly channel.Key[]>(NONE);
  if (set.length === 0 && late.length > 0) setLate(NONE);
  const isWaiting = store != null && set.some((ch) => !late.includes(ch));
  // The wait ends in the commit that reports the late channels.
  useLayoutEffect(() => {
    if (!isWaiting) return;
    const release = store.wait();
    const timeout = setTimeout(() => setLate(set), GRACE.milliseconds);
    return () => {
      clearTimeout(timeout);
      release();
    };
  }, [store, set, isWaiting]);
  return set.filter((ch) => store == null || late.includes(ch));
};

// A deleted channel sends nothing and cannot load, so its delete explains the rest.
const explained = (report: Report): Report => {
  if (report.deleted.length === 0) return report;
  const exists = (ch: channel.Key): boolean => !report.deleted.includes(ch);
  return {
    ...report,
    stale: report.stale.filter(exists),
    missing: report.missing.filter(exists),
    unmatched: report.unmatched.filter(exists),
    unreadable: report.unreadable.filter(exists),
  };
};

/**
 * Reports what is wrong with parts that all have the same problems, by their keys. A
 * deleted channel counts as deleted alone, whatever else the parts lost from it.
 * @returns the report, which stays the same object until something in it changes.
 */
export const useSharedReport = (keys: readonly string[], report: Report): Report => {
  const store = use(StoreContext);
  const parts = useMemoArray(keys);
  // A part can draw again on each live value, which must wake no reader.
  const stable = useMemoDeepEqual(explained(report));
  const isWrong = isShown(stable) || stable.unset === true;
  // A layout effect, so a part with no name never repeats a badge for a frame.
  useLayoutEffect(() => {
    if (!isWrong || store == null) return;
    const releases = parts.map((key) => store.report(key, stable));
    return () => releases.forEach((release) => release());
  }, [store, parts, stable, isWrong]);
  return stable;
};

/**
 * Reports what is wrong with a part, by its key.
 * @returns the report, which stays the same object until something in it changes.
 */
export const useReport = (key: string, report: Report): Report =>
  useSharedReport([key], report);

// How often the reader of all reports draws again at most. The channels of one failed
// task go stale one after another.
const READ_PERIOD = TimeSpan.milliseconds(250);
const NO_REPORTS: ReadonlyMap<string, Report> = new Map();

export const useReportsOf = (
  store: Reports.Store | null,
): ReadonlyMap<string, Report> => {
  const [reports, setReports] = useState(NO_REPORTS);
  useEffect(() => {
    if (store == null) return;
    const read = scheduler.throttle(() => {
      if (!store.isWaiting()) setReports(new Map(store.all()));
    }, READ_PERIOD);
    read();
    const unsubscribe = store.subscribe(read);
    return () => {
      unsubscribe();
      read.cancel();
    };
  }, [store]);
  return reports;
};

/**
 * @returns what is wrong with each part of the view, by its key. It keeps its last
 * answer while a first sample can still arrive, and while the view does not show.
 */
export const useReports = (): ReadonlyMap<string, Report> =>
  useReportsOf(use(StoreContext));

/** @returns what is wrong with the part, by its key, or null for nothing. */
export const useReported = (key: string): Report | null => {
  const store = use(StoreContext);
  return useSyncExternalStore(
    store?.subscribe ?? subscribeNone,
    () => store?.all().get(key) ?? null,
  );
};

/**
 * @returns whether the parts with a name already show the problem of every channel in
 * channels.
 */
export const useIsRepeated = (
  problem: keyof Lost,
  channels: channel.Key[],
): boolean => {
  const store = use(StoreContext);
  return useSyncExternalStore(store?.subscribe ?? subscribeNone, () =>
    channels.every((ch) => primitive.isNonZero(ch) && store?.has(problem, ch) === true),
  );
};

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ranger } from "@synnaxlabs/client";
import { useNow } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Store } from "@synnaxlabs/lyra/store";
import {
  type CrudeTimeRange,
  type CrudeTimeStamp,
  TimeRange,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";

import { Flux } from "@/flux";

/** @returns the filter that matches the ranges `getStage` puts in `stage` at an instant. */
export const stageWhere = (
  stage: ranger.Stage,
  crudeNow: CrudeTimeStamp,
): ranger.Where => {
  const now = new TimeStamp(crudeNow);
  const next = now.add(TimeSpan.nanoseconds(1));
  const started: ranger.Where = { overlaps: new TimeRange(TimeStamp.MIN, next) };
  if (stage === "to_do") return { not: started };
  if (stage === "in_progress") return { overlaps: new TimeRange(now, next) };
  // An unscheduled range ends at TimeStamp.MAX, where no range overlaps it.
  return {
    and: [started, { not: { overlaps: new TimeRange(now, TimeStamp.MAX) } }],
  };
};

/** @returns the stage `timeRange` is in at `now`. */
export const getStage = (
  timeRange: CrudeTimeRange,
  now: CrudeTimeStamp = TimeStamp.now(),
): ranger.Stage => {
  const tr = new TimeRange(timeRange).makeValid();
  const instant = new TimeStamp(now);
  if (instant.before(tr.start)) return "to_do";
  if (instant.afterEq(tr.end)) return "completed";
  return "in_progress";
};

/**
 * @returns the next instant after `now` that changes how the range reads: one of its
 * ends, a day past the start of an open range, or local midnight.
 */
const nextBoundary = ({ start, end }: TimeRange, now: TimeStamp): TimeStamp => {
  const midnight = now.date();
  midnight.setHours(24, 0, 0, 0);
  let next = new TimeStamp(midnight);
  const open = end.equals(TimeStamp.MAX);
  const day = open && !start.equals(TimeStamp.MAX) ? start.add(TimeSpan.DAY) : end;
  for (const instant of [start, end, day])
    if (instant.after(now) && instant.before(next)) next = instant;
  return next;
};

/**
 * @returns the time to read the stage and labels of `timeRange` at. It holds across
 * renders and advances when it crosses an instant that changes how the range reads:
 * one of its ends, a day past the start of an open range, or local midnight.
 */
export const useClock = (timeRange: CrudeTimeRange): TimeStamp => {
  const valid = new TimeRange(timeRange).makeValid();
  return useNow((now) => nextBoundary(valid, now));
};

/** @returns the recent spans of the filter, or null when it reads no time. */
const timeSpans = (where: ranger.Where): TimeSpan[] | null => {
  const children = [...(where.and ?? []), ...(where.or ?? [])];
  if (where.not != null) children.push(where.not);
  let reads = where.stages != null;
  const spans = where.recent == null ? [] : [new TimeSpan(where.recent)];
  for (const child of children) {
    const nested = timeSpans(child);
    if (nested == null) continue;
    reads = true;
    spans.push(...nested);
  }
  return reads || spans.length > 0 ? spans : null;
};

/**
 * @returns the first instant after `at` when one of the ranges starts, ends, or moves
 * past a recent span of the filter, or null when the filter reads no time.
 */
export const nextCrossing = (
  where: ranger.Where | undefined,
  ranges: ranger.Range[],
  at: CrudeTimeStamp,
): TimeStamp | null => {
  const spans = where == null ? null : timeSpans(where);
  if (spans == null) return null;
  let next: TimeStamp | null = null;
  for (const { timeRange } of ranges)
    for (const bound of [timeRange.start, timeRange.end]) {
      if (bound.equals(TimeStamp.MAX)) continue;
      for (const instant of [bound, ...spans.map((span) => bound.add(span))])
        if (instant.after(at) && (next == null || instant.before(next))) next = instant;
    }
  return next;
};

const STARTS: ranger.Order = { field: "time_range_start", descending: false };
const ENDS: ranger.Order = { field: "time_range_end", descending: false };

const useFirst = (where: ranger.Where | null, order: ranger.Order): ranger.Range[] => {
  const list = Flux.useList((client) => client.ranges, {
    name: "ranges",
    query: where == null ? null : { where, order },
    pageSize: 1,
    eager: true,
  });
  return Store.useItems({
    keys: list.data,
    subscribe: list.subscribe,
    getItem: list.getItem,
  });
};

/**
 * @returns the next range to start and the next running range to end, read at `at`,
 * or none when the filter reads no time. A created or changed range updates them, so
 * their crossings catch a range that enters the filter after the list reads.
 */
export const useNextRanges = (
  where: ranger.Where | undefined,
  at: CrudeTimeStamp,
): ranger.Range[] => {
  const timed = where != null && timeSpans(where) != null;
  const starting = useFirst(timed ? stageWhere("to_do", at) : null, STARTS);
  const ending = useFirst(timed ? stageWhere("in_progress", at) : null, ENDS);
  return [...starting, ...ending];
};

export const STAGE_ICONS: Record<ranger.Stage, Icon.FC> = {
  to_do: Icon.ToDo,
  in_progress: Icon.InProgress,
  completed: Icon.Completed,
};

export const STAGE_NAMES: Record<ranger.Stage, string> = {
  to_do: "To do",
  in_progress: "In progress",
  completed: "Completed",
};

/**
 * Returns the range with the timestamps that put it in `stage` as of `at`: to do moves
 * a past start to the end, in progress stamps a future start and clears a past end,
 * and completed stamps a future end.
 */
export const moveToStage = (
  timeRange: CrudeTimeRange,
  stage: ranger.Stage,
  at: CrudeTimeStamp = TimeStamp.now(),
): TimeRange => {
  let { start, end } = new TimeRange(timeRange).makeValid();
  const instant = new TimeStamp(at);
  switch (stage) {
    case "to_do":
      if (end.beforeEq(instant)) end = TimeStamp.MAX;
      if (start.beforeEq(instant)) start = end;
      break;
    case "in_progress":
      if (start.after(instant)) start = instant;
      if (end.beforeEq(instant)) end = TimeStamp.MAX;
      break;
    case "completed":
      if (end.after(instant)) end = instant;
      if (start.after(end)) start = end;
      break;
  }
  return new TimeRange(start, end);
};

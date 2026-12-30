// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ranger } from "@synnaxlabs/client";
import { type CrudeTimeRange, TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";

export type Kind = "last" | "range" | "between" | "all";

/** The time of a download, as the fields hold it. Each kind keeps its values. */
export interface Time {
  kind: Kind;
  /** The length of the time that ends at the newest sample. */
  last: TimeSpan;
  ranges: ranger.Key[];
  /** The fields edit one time. Several, as from a plot, show in a list. */
  between: TimeRange[];
}

/** What a download starts with. Give one of the two. */
export interface StartingTimeParams {
  /** Starts with the times of these ranges. */
  ranges?: ranger.Key[];
  /** Starts with these times, such as those that a plot shows. */
  timeRanges?: CrudeTimeRange[];
}

// A range that has not started has no start yet.
const started = ({ start, end }: TimeRange, now: TimeStamp): TimeRange =>
  new TimeRange(start.afterEq(TimeStamp.MAX) ? now : start, end);

/** @returns the time a download starts with. That is the last hour with no params. */
export const startingTime = (
  { ranges = [], timeRanges = [] }: StartingTimeParams,
  now: TimeStamp,
): Time => {
  let kind: Kind = "last";
  if (ranges.length > 0) kind = "range";
  else if (timeRanges.length > 0) kind = "between";
  const between = timeRanges
    .map((tr) => started(new TimeRange(tr), now))
    .sort(TimeRange.sort);
  return { kind, last: TimeSpan.HOUR, ranges, between };
};

export interface TimeRangesOfParams {
  /** The times of the chosen ranges. */
  ranges: TimeRange[];
  /** The end of the newest sample. Absent until it loads. */
  newest?: TimeStamp;
  now: TimeStamp;
}

/**
 * @returns the times to read, or none while a value is missing. The end of a time that
 * still runs stays open, so that the file holds every sample up to the download.
 */
export const timeRangesOf = (
  { kind, last, between }: Time,
  { ranges, newest, now }: TimeRangesOfParams,
): TimeRange[] => {
  if (kind === "all") return [TimeRange.MAX];
  if (kind === "between") return between;
  if (kind === "range") return ranges.map((range) => started(range, now));
  return newest == null ? [] : [new TimeRange(newest.sub(last), newest)];
};

/** @returns the time with now as its end when it has none, as in a range that runs. */
export const closed = ({ start, end }: TimeRange, now: TimeStamp): TimeRange =>
  new TimeRange(start, end.afterEq(TimeStamp.MAX) ? TimeStamp.max(start, now) : end);

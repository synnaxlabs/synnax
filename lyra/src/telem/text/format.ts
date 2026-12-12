// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type TimeSpan, TimeStamp, type TimeZone } from "@synnaxlabs/x";

const DAY_MS = 86_400_000;

const midnight = (date: Date, timeZone: TimeZone): number =>
  timeZone === "UTC"
    ? Date.UTC(date.getUTCFullYear(), date.getUTCMonth(), date.getUTCDate())
    : new Date(date.getFullYear(), date.getMonth(), date.getDate()).getTime();

/**
 * Names the day of `ts` in `timeZone` the way a person would relative to `now`:
 * `Today`, `Yesterday`, `Tomorrow`, a weekday within six days, else `Aug 21`, with the
 * year appended only when it differs from the current one.
 */
export const describeDay = (
  ts: TimeStamp,
  now: TimeStamp,
  timeZone: TimeZone = "local",
): string => {
  const date = ts.date();
  const days = Math.round(
    (midnight(date, timeZone) - midnight(now.date(), timeZone)) / DAY_MS,
  );
  if (days === 0) return "Today";
  if (days === -1) return "Yesterday";
  if (days === 1) return "Tomorrow";
  const zone = timeZone === "UTC" ? "UTC" : undefined;
  if (Math.abs(days) <= 6)
    return date.toLocaleDateString(undefined, { weekday: "long", timeZone: zone });
  const sameYear =
    timeZone === "UTC" ? ts.year === now.year : ts.localYear === now.localYear;
  return date.toLocaleDateString(undefined, {
    month: "short",
    day: "numeric",
    year: sameYear ? undefined : "numeric",
    timeZone: zone,
  });
};

/** @returns the first midnight in `timeZone` after `now`. */
export const nextMidnight = (
  now: TimeStamp,
  timeZone: TimeZone = "local",
): TimeStamp => {
  const date = now.date();
  if (timeZone === "UTC") date.setUTCHours(24, 0, 0, 0);
  else date.setHours(24, 0, 0, 0);
  return new TimeStamp(date);
};

/**
 * The time of day in `timeZone`: `14:05`, then `:32` when seconds are set, then the
 * fractional groups of `TimeStamp.toPreciseString` when they are set. Digits below
 * `resolution` are dropped first.
 */
export const formatTime = (
  ts: TimeStamp,
  resolution?: TimeSpan,
  timeZone: TimeZone = "local",
): string => {
  const shown = resolution == null ? ts : ts.truncate(resolution);
  const full = shown.toPreciseString(timeZone).slice(11);
  return full.endsWith(":00") ? full.slice(0, 5) : full;
};

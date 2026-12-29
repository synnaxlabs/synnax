// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Telem } from "@synnaxlabs/lyra/telem";
import { type CrudeTimeStamp, TimeSpan, TimeStamp } from "@synnaxlabs/x";

const pad = (n: number): string => String(n).padStart(2, "0");

const seconds = (from: CrudeTimeStamp, to: CrudeTimeStamp): number =>
  Math.max(
    0,
    Math.floor((new TimeStamp(to).nanoseconds - new TimeStamp(from).nanoseconds) / 1e9),
  );

/** "32s", "4m 31s", "6h 12m", "23d 6h". */
export const formatSpan = (from: CrudeTimeStamp, to: CrudeTimeStamp): string => {
  const s = seconds(from, to);
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m ${pad(s % 60)}s`;
  const h = Math.floor(m / 60);
  if (h < 24) return `${h}h ${pad(m % 60)}m`;
  return `${Math.floor(h / 24)}d ${h % 24}h`;
};

/** The time of day for a start today, and the date for an earlier one. */
export const formatStart = (at: CrudeTimeStamp, now: CrudeTimeStamp): string => {
  const start = new TimeStamp(at);
  const current = new TimeStamp(now);
  if (Telem.Text.describeDay(start, current) === "Today")
    return Telem.Text.formatTime(start, TimeSpan.MINUTE);
  return Telem.Text.formatDate(start, current);
};

/** "Just now", "12m ago", "3h ago", "2d ago", then the date. */
export const formatAgo = (end: CrudeTimeStamp, now: CrudeTimeStamp): string => {
  const m = Math.floor(seconds(end, now) / 60);
  if (m < 1) return "Just now";
  if (m < 60) return `${m}m ago`;
  const h = Math.floor(m / 60);
  if (h < 24) return `${h}h ago`;
  const d = Math.floor(h / 24);
  if (d < 7) return `${d}d ago`;
  return formatStart(end, now);
};

export const nextSecond = (now: CrudeTimeStamp): TimeStamp =>
  new TimeStamp(now).add(TimeSpan.SECOND);

export const nextMinute = (now: CrudeTimeStamp): TimeStamp =>
  new TimeStamp(now).add(TimeSpan.MINUTE);

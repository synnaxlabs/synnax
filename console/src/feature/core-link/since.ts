// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Telem } from "@synnaxlabs/lyra/telem";
import { TimeSpan, type TimeStamp } from "@synnaxlabs/x";

/** Names a time in the past: "14:05", "yesterday 14:05", or "Dec 24 14:05". */
export const formatSince = (since: TimeStamp, now: TimeStamp): string => {
  const time = Telem.Text.formatTime(since, TimeSpan.MINUTE);
  const day = Telem.Text.describeDay(since, now);
  if (day === "Today") return time;
  return `${day === "Yesterday" ? "yesterday" : day} ${time}`;
};

const UNITS = [TimeSpan.DAY, TimeSpan.HOUR, TimeSpan.MINUTE];

/** Names how long ago a time was, in its largest unit: "5m ago". */
export const formatAgo = (time: TimeStamp, now: TimeStamp): string => {
  const span = now.span(time);
  const unit = UNITS.find((unit) => span.valueOf() >= unit.valueOf());
  return unit == null ? "Just now" : `${span.truncate(unit).toString("semantic")} ago`;
};

/** How often a time in the past needs its name again. */
export const nextMinute = (now: TimeStamp): TimeStamp => now.add(TimeSpan.MINUTE);

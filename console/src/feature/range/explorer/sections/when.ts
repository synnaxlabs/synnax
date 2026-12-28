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

/** @returns a time as people say it: "14:05", "yesterday 14:05", "Aug 21 14:05". */
export const formatWhen = (ts: TimeStamp, now: TimeStamp): string => {
  const time = Telem.Text.formatTime(ts, TimeSpan.MINUTE);
  const day = Telem.Text.describeDay(ts, now);
  if (day === "Today") return time;
  return `${day === "Yesterday" ? "yesterday" : day} ${time}`;
};

const LIVE = TimeSpan.seconds(15);

/** @returns the time of a newest value, or "now" while values still arrive. */
export const formatNewest = (ts: TimeStamp | undefined, now: TimeStamp): string => {
  if (ts == null) return "-";
  return now.sub(LIVE).before(ts) ? "now" : formatWhen(ts, now);
};

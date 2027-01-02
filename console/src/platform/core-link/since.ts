// Copyright 2027 Synnax Labs, Inc.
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

/** When {@link formatSince} can next give another text. */
export const nextMinute = (now: TimeStamp): TimeStamp => now.add(TimeSpan.MINUTE);

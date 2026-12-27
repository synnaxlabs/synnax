// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { scale } from "@synnaxlabs/client";
import { useNow } from "@synnaxlabs/lyra/hooks";
import { TimeSpan, type TimeStamp } from "@synnaxlabs/x";

const nextHour = (now: TimeStamp): TimeStamp => now.add(TimeSpan.HOUR);

export interface Due {
  overdue: boolean;
  /** When the calibration is due, as "Mar 3, 2027". */
  date: string;
}

/** @returns when the calibration of the sensor is due, or null with no due date. */
export const useDue = (s?: Pick<scale.Scale, "due">): Due | null => {
  const now = useNow(nextHour);
  if (s?.due == null) return null;
  return { overdue: s.due.before(now), date: day(s.due) };
};

/** @returns the local day of a time, as "Mar 3, 2027". */
export const day = (time: TimeStamp): string =>
  time.date().toLocaleDateString(undefined, {
    month: "short",
    day: "numeric",
    year: "numeric",
  });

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
import { Telem } from "@synnaxlabs/lyra/telem";

export interface Due {
  /** Whether the day it was due is over. */
  overdue: boolean;
  /** When the calibration is due, as "Mar 3, 2027". */
  date: string;
}

/** @returns when the calibration of the sensor is due, or null with no due date. */
export const useDue = (s?: Pick<scale.Scale, "due">): Due | null => {
  const now = useNow((now) => Telem.Text.nextMidnight(now));
  if (s?.due == null) return null;
  const day = Telem.Text.fromUTCDay(s.due);
  return {
    overdue: day.before(Telem.Text.startOfDay(now)),
    date: Telem.Text.formatDate(day),
  };
};

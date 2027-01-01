// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type CrudeTimeRange,
  type CrudeTimeStamp,
  type StringTimeStamp,
  TimeRange,
  TimeStamp,
} from "@synnaxlabs/x";

/** An open start or end, as a form holds it. */
export const UNSET: StringTimeStamp = String(TimeStamp.MAX.valueOf());

/** Commits a start edit. An unset start clears the end too. */
export const moveStart = (range: CrudeTimeRange, to: CrudeTimeStamp): TimeRange => {
  const start = new TimeStamp(to);
  if (start.equals(TimeStamp.MAX)) return new TimeRange(start, start);
  return new TimeRange(start, new TimeRange(range).end);
};

/** @returns why the start of `range` cannot move to `to`, or null when it can. */
export const checkStart = (
  range: CrudeTimeRange,
  to: CrudeTimeStamp,
): string | null => {
  const start = new TimeStamp(to);
  if (start.equals(TimeStamp.MAX) || start.beforeEq(new TimeRange(range).end))
    return null;
  return "Start must not be after the end";
};

/** @returns why the end of `range` cannot move to `to`, or null when it can. */
export const checkEnd = (range: CrudeTimeRange, to: CrudeTimeStamp): string | null =>
  new TimeStamp(to).before(new TimeRange(range).start)
    ? "End must not be before the start"
    : null;

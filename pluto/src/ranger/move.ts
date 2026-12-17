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

/**
 * Commits a start edit. A start moved past the end drags the end with it, keeping
 * the duration. Unscheduling clears the end too.
 */
export const moveStart = (range: CrudeTimeRange, to: CrudeTimeStamp): TimeRange => {
  const { start, end } = new TimeRange(range);
  const next = new TimeStamp(to);
  if (next.equals(TimeStamp.MAX)) return new TimeRange(TimeStamp.MAX, TimeStamp.MAX);
  if (end.before(TimeStamp.MAX) && next.after(end))
    return new TimeRange(next, next.add(end.span(start)));
  return new TimeRange(next, end);
};

/**
 * Commits an end edit. An end moved before the start drags the start with it,
 * keeping the duration; an open range has none to keep, so the start clamps.
 */
export const moveEnd = (range: CrudeTimeRange, to: CrudeTimeStamp): TimeRange => {
  const { start, end } = new TimeRange(range);
  const next = new TimeStamp(to);
  if (next.before(start))
    return new TimeRange(
      end.before(TimeStamp.MAX) ? next.sub(end.span(start)) : next,
      next,
    );
  return new TimeRange(start, next);
};

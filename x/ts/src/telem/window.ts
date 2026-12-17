// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import * as z from "zod";

import {
  type CrudeTimeSpan,
  numericTimeSpanZ,
  stringTimeStampZ,
  TimeRange,
  TimeSpan,
  type TimeStamp,
} from "@/telem/time";

/** A rolling window that ends at the newest sample. */
export const dynamicWindowZ = z.object({
  variant: z.literal("dynamic"),
  timeSpan: numericTimeSpanZ.default(0),
});
export interface DynamicWindow extends z.infer<typeof dynamicWindowZ> {}

/** A fixed window, start-inclusive and end-exclusive. */
export const staticWindowZ = z.object({
  variant: z.literal("static"),
  timeRange: z.object({ start: stringTimeStampZ, end: stringTimeStampZ }),
});
export interface StaticWindow extends z.infer<typeof staticWindowZ> {}

/** A window of time: a rolling span or a fixed range. */
export const windowZ = z.discriminatedUnion("variant", [dynamicWindowZ, staticWindowZ]);
export type Window = DynamicWindow | StaticWindow;

/** @returns a static window over the time range, with exact bounds. */
export const staticWindow = ({ start, end }: TimeRange): StaticWindow => ({
  variant: "static",
  timeRange: { start: String(start.valueOf()), end: String(end.valueOf()) },
});

/** @returns a dynamic window of the span. */
export const dynamicWindow = (span: CrudeTimeSpan): DynamicWindow => ({
  variant: "dynamic",
  timeSpan: Number(new TimeSpan(span).valueOf()),
});

/** @returns the time range the window covers when a dynamic window ends at end. */
export const resolveWindow = (window: Window, end: TimeStamp): TimeRange => {
  if (window.variant === "dynamic") return new TimeRange(end.sub(window.timeSpan), end);
  const { timeRange } = window;
  return new TimeRange(BigInt(timeRange.start), BigInt(timeRange.end));
};

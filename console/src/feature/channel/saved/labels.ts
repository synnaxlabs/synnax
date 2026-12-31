// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { TimeStamp } from "@synnaxlabs/x";

import { SavedData } from "@/platform/saved-data";

const MINUTE = 60e9;
const DAY = 24 * 60 * MINUTE;

/** Names an end of the saved data. Over days, a clock time says nothing new. */
export const nameEnd = (
  time: number,
  { start, end }: SavedData.View,
  now: TimeStamp,
): string => SavedData.nameTime(time, end - start > 3 * DAY ? DAY : MINUTE, now);

/** The room that a date takes, and that an end of the axis takes. */
const DATE_WIDTH = 40;
export const END_WIDTH = 60;
const GAP = 12;

/** A date under the bars. */
export interface DateLabel {
  x: number;
  text: string;
}

/** Names the days with data that have room between the two ends of the axis. */
export const datesOf = (
  layout: SavedData.Layout,
  bars: SavedData.View[],
  now: TimeStamp,
): DateLabel[] => {
  const labels: DateLabel[] = [];
  let free = layout.left + END_WIDTH + DATE_WIDTH / 2;
  const last = layout.right - END_WIDTH - DATE_WIDTH / 2;
  for (const stretch of SavedData.union(bars)) {
    const { left, right } = SavedData.extentOf(layout, stretch);
    // A long stretch shows its date where it starts.
    const x = Math.min((left + right) / 2, left + DATE_WIDTH / 2);
    if (x < free || x > last) continue;
    labels.push({ x, text: SavedData.nameTime(stretch.start, DAY, now) });
    free = x + DATE_WIDTH + GAP;
  }
  return labels;
};

/** Names picked bars: "Dec 23", "Dec 23 to Dec 25", or "Dec 23 06:00 to 18:00". */
export const namePicked = (
  { start, end }: SavedData.View,
  step: SavedData.Step,
  now: TimeStamp,
  live: boolean,
): string => {
  const isDays = step.size >= DAY;
  const name = (time: number): string =>
    SavedData.nameTime(time, isDays ? DAY : MINUTE, now);
  const from = name(start);
  if (live) return `${from} to now`;
  // A day ends where the next one starts.
  const to = name(isDays ? end - MINUTE : end);
  if (from === to) return from;
  const day = `${SavedData.nameTime(start, DAY, now)} `;
  return `${from} to ${to.startsWith(day) ? to.slice(day.length) : to}`;
};

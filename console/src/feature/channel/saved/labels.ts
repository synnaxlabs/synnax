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

const SECOND = 1e9;
const MINUTE = 60 * SECOND;
const DAY = 24 * 60 * MINUTE;

const GAP = 12;

/** Estimates the width of a time in small text, digits included. */
const widthOf = (time: string): number => time.length * 6.5;

/** Names picked bars: "Dec 23", "Dec 23 to Dec 25", or "Dec 23 06:00 to 18:00". */
const namePicked = (
  { start, end }: SavedData.View,
  { size }: SavedData.Step,
  now: TimeStamp,
  live: boolean,
): string => {
  let precision = MINUTE;
  if (size >= DAY) precision = DAY;
  else if (size < MINUTE) precision = SECOND;
  const name = (time: number): string => SavedData.nameTime(time, precision, now);
  const from = name(start);
  if (live) return `${from} to now`;
  // A day ends where the next one starts.
  const to = name(precision === DAY ? end - MINUTE : end);
  if (from === to) return from;
  const day = `${SavedData.nameTime(start, DAY, now)} `;
  return `${from} to ${to.startsWith(day) ? to.slice(day.length) : to}`;
};

/** A date or a time under the bars, with its middle at x. */
export interface DateLabel {
  x: number;
  text: string;
}

/** The times under the bars. An end is absent when the picked time takes its room. */
export interface Labels {
  from?: string;
  to?: string;
  dates: DateLabel[];
}

export interface LabelsParams {
  layout: SavedData.Layout;
  /** The time of the saved data. */
  view: SavedData.View;
  /** Whether the channel still records, so that the axis ends now. */
  live: boolean;
  now: TimeStamp;
}

/** Names the ends of the saved data. Over days, a clock time says nothing new. */
const nameEnds = ({
  view: { start, end },
  live,
  now,
}: LabelsParams): [from: string, to: string] => {
  const span = end - start;
  let precision = MINUTE;
  if (span > 3 * DAY) precision = DAY;
  else if (span < 5 * MINUTE) precision = SECOND;
  const name = (time: number): string => SavedData.nameTime(time, precision, now);
  return [name(start), live ? "Now" : name(end)];
};

/** Names the ends of the axis, and the days with data that have room between them. */
export const labelDays = (params: LabelsParams, bars: SavedData.View[]): Labels => {
  const { layout, view, now } = params;
  const [from, to] = nameEnds(params);
  const dates: DateLabel[] = [];
  let free = layout.left + widthOf(from) + GAP;
  const last = layout.right - widthOf(to) - GAP;
  let named = SavedData.nameTime(view.start, DAY, now);
  for (const stretch of SavedData.union(bars)) {
    const text = SavedData.nameTime(stretch.start, DAY, now);
    // The data can stop and go on in one day.
    if (text === named || text === to) continue;
    const { left, right } = SavedData.extentOf(layout, stretch);
    const half = widthOf(text) / 2;
    // A long stretch shows its date where it starts.
    const x = Math.min((left + right) / 2, left + half);
    if (x - half < free || x + half > last) continue;
    dates.push({ x, text });
    named = text;
    free = x + half + GAP;
  }
  return { from, to, dates };
};

/** Names the picked bars under their middle, and the ends of the axis beside it. */
export const labelPicked = (
  params: LabelsParams,
  picked: SavedData.View,
  step: SavedData.Step,
): Labels => {
  const { layout, view, live, now } = params;
  const [from, to] = nameEnds(params);
  const text = namePicked(picked, step, now, live && picked.end >= view.end);
  const { left, right } = SavedData.extentOf(layout, picked);
  const half = widthOf(text) / 2;
  const x = Math.min(
    Math.max((left + right) / 2, layout.left + half),
    layout.right - half,
  );
  return {
    from: x - half < layout.left + widthOf(from) + GAP ? undefined : from,
    to: x + half > layout.right - widthOf(to) - GAP ? undefined : to,
    dates: [{ x, text }],
  };
};

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Telem } from "@synnaxlabs/lyra/telem";
import { compare, TimeRange, TimeStamp } from "@synnaxlabs/x";

/** A stretch of time in nanoseconds, as numbers, for drawing only. */
export interface View {
  start: number;
  end: number;
}

const MILLISECOND = 1e6;
const SECOND = 1e9;
const MINUTE = 60 * SECOND;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;
const WEEK = 7 * DAY;
const MONTH = 30 * DAY;
const YEAR = 365 * DAY;

/** The shortest time that the timeline zooms to. */
const MIN_VIEW = 2 * SECOND;

const BY_START = compare.by<View, number>(({ start }) => start, compare.numbers);

export const viewOf = ({ start, end }: TimeRange): View => ({
  start: Number(start.valueOf()),
  end: Number(end.valueOf()),
});

const toTimeStamp = (time: number): TimeStamp =>
  new TimeStamp(BigInt(Math.round(time)));

export const toTimeRange = ({ start, end }: View): TimeRange =>
  new TimeRange(toTimeStamp(start), toTimeStamp(end));

/** Adds a share of the view to each of its ends, and at least the minimum. */
const pad = ({ start, end }: View, share: number, min: number): View => {
  const by = Math.max((end - start) * share, min);
  return { start: start - by, end: end + by };
};

export const clamp = ({ start, end }: View, to: View): View => ({
  start: Math.min(Math.max(start, to.start), to.end),
  end: Math.max(Math.min(end, to.end), to.start),
});

/** The view of all the saved data, or of the data in the range the user looks at. */
export const viewFor = (stored: TimeRange, focus?: TimeRange): View => {
  const all = viewOf(stored);
  const near = focus == null ? all : clamp(viewOf(focus), all);
  if (focus == null || near.end <= near.start) return pad(all, 0.015, SECOND);
  return pad(near, 1, 5 * SECOND);
};

/** Joins views that touch or overlap. */
export const union = (views: View[]): View[] => {
  const joined: View[] = [];
  for (const { start, end } of views.toSorted(BY_START)) {
    const last = joined.at(-1);
    if (last != null && start <= last.end) last.end = Math.max(last.end, end);
    else joined.push({ start, end });
  }
  return joined;
};

/** @returns the parts of the views outside of the holes, in order of time. */
export const without = (views: View[], holes: View[]): View[] => {
  const gaps = union(holes);
  const parts: View[] = [];
  let next = 0;
  for (const { start, end } of union(views)) {
    let at = start;
    while (next < gaps.length && gaps[next].end <= start) next++;
    // A gap can go on into the next view, so next stays at it.
    for (let i = next; i < gaps.length && gaps[i].start < end; i++) {
      if (gaps[i].start > at) parts.push({ start: at, end: gaps[i].start });
      at = Math.max(at, gaps[i].end);
    }
    if (at < end) parts.push({ start: at, end });
  }
  return parts;
};

/** Goes from one view to another around the time that both share, for a smooth zoom. */
export const between = (from: View, to: View, share: number): View => {
  if (share >= 1) return to;
  const [a, b] = [from.end - from.start, to.end - to.start];
  const span = a * (b / a) ** share;
  const moved = Math.abs(a - b) < 1 ? share : (a - span) / (a - b);
  const start = from.start + (to.start - from.start) * moved;
  return { start, end: start + span };
};

/** Zooms the view around a time, inside of all the time there is. */
export const zoom = (view: View, all: View, factor: number, at: number): View => {
  const start = Math.max(all.start, at - (at - view.start) * factor);
  const end = Math.min(all.end, at + (view.end - at) * factor);
  return end - start < MIN_VIEW ? view : { start, end };
};

export const pan = ({ start, end }: View, all: View, by: number): View => {
  const moved = Math.max(all.start - start, Math.min(all.end - end, by));
  return { start: start + moved, end: end + moved };
};

/** The time of the edge that is closest within reach, or else a whole millisecond. */
export const snap = (time: number, edges: TimeStamp[], reach: number): TimeStamp => {
  let closest = reach;
  let snapped: TimeStamp | undefined;
  for (const edge of edges) {
    const distance = Math.abs(Number(edge.valueOf()) - time);
    if (distance >= closest) continue;
    closest = distance;
    snapped = edge;
  }
  return snapped ?? toTimeStamp(Math.round(time / MILLISECOND) * MILLISECOND);
};

/** The time that one bar stands for: a whole second, hour, day, and so on. */
export interface Step {
  size: number;
  name: string;
}

const STEPS: Step[] = [
  { size: SECOND, name: "second" },
  { size: 5 * SECOND, name: "5 seconds" },
  { size: 10 * SECOND, name: "10 seconds" },
  { size: 30 * SECOND, name: "30 seconds" },
  { size: MINUTE, name: "minute" },
  { size: 5 * MINUTE, name: "5 minutes" },
  { size: 10 * MINUTE, name: "10 minutes" },
  { size: 30 * MINUTE, name: "30 minutes" },
  { size: HOUR, name: "hour" },
  { size: 3 * HOUR, name: "3 hours" },
  { size: 6 * HOUR, name: "6 hours" },
  { size: 12 * HOUR, name: "12 hours" },
  { size: DAY, name: "day" },
  { size: WEEK, name: "week" },
  { size: MONTH, name: "month" },
  { size: YEAR, name: "year" },
];

const MIN_BAR = 5;

/** @returns the shortest step whose bar, in a view of width pixels, is wide enough. */
export const stepOf = ({ start, end }: View, width: number): Step =>
  STEPS.find(({ size }) => (width * size) / (end - start) >= MIN_BAR) ?? STEPS.at(-1)!;

const toDate = (time: number): Date => new Date(time / MILLISECOND);
const ofDate = (date: Date): number => date.getTime() * MILLISECOND;

/** @returns the start of the local step that holds the date, some steps later. */
const stepDate = (date: Date, { size }: Step, later: number): Date => {
  const [year, month, day] = [date.getFullYear(), date.getMonth(), date.getDate()];
  if (size >= YEAR) return new Date(year + later, 0, 1);
  if (size >= MONTH) return new Date(year, month + later, 1);
  if (size >= WEEK)
    return new Date(year, month, day - ((date.getDay() + 6) % 7) + 7 * later);
  return new Date(year, month, day + later);
};

/** Splits the view into whole local steps. The first and last can pass its ends. */
export const binsOf = ({ start, end }: View, step: Step): View[] => {
  const bins: View[] = [];
  if (step.size >= DAY) {
    let date = stepDate(toDate(start), step, 0);
    while (ofDate(date) < end) {
      const next = stepDate(date, step, 1);
      bins.push({ start: ofDate(date), end: ofDate(next) });
      date = next;
    }
    return bins;
  }
  const zone = toDate(start).getTimezoneOffset() * MINUTE;
  let at = Math.floor((start - zone) / step.size) * step.size + zone;
  for (; at < end; at += step.size) bins.push({ start: at, end: at + step.size });
  return bins;
};

const MONTH_FORMAT = new Intl.DateTimeFormat("en-US", {
  month: "long",
  year: "numeric",
});

const CLOCK = { hourCycle: "h23", hour: "2-digit", minute: "2-digit" } as const;
const MINUTE_FORMAT = new Intl.DateTimeFormat("en-US", CLOCK);
const SECOND_FORMAT = new Intl.DateTimeFormat("en-US", { ...CLOCK, second: "2-digit" });

const nameDay = (time: number, now: TimeStamp): string =>
  Telem.Text.formatDate(toTimeStamp(time), now);

const nameClock = (time: number, seconds: boolean): string =>
  (seconds ? SECOND_FORMAT : MINUTE_FORMAT).format(toDate(time));

/** Names the time of one bar: "Oct 14", or "Oct 14 10:00 to 10:05". */
export const nameBin = (
  { start, end }: View,
  { size }: Step,
  now: TimeStamp,
): string => {
  if (size >= YEAR) return String(toDate(start).getFullYear());
  if (size >= MONTH) return MONTH_FORMAT.format(toDate(start));
  if (size >= WEEK) return `${nameDay(start, now)} to ${nameDay(end - HOUR, now)}`;
  if (size >= DAY) return nameDay(start, now);
  const seconds = size < MINUTE;
  const times = `${nameClock(start, seconds)} to ${nameClock(end, seconds)}`;
  return `${nameDay(start, now)} ${times}`;
};

/** Names a time as precisely as a pixel of the timeline can show it. */
export const nameTime = (time: number, perPixel: number, now: TimeStamp): string => {
  if (perPixel >= DAY) return nameDay(time, now);
  if (perPixel < SECOND / 4) return toTimeStamp(time).toString("preciseDate", "local");
  return `${nameDay(time, now)} ${nameClock(time, perPixel < 30 * SECOND)}`;
};

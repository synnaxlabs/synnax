// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan, TimeStamp } from "@synnaxlabs/x";

import type { Language } from "@/input/time/suggest";

const MINUTE_MS = 60_000;

// compromise-dates keeps the clock changes of one year only and applies them to every
// year, so its offsets are an hour off for up to a week around each change. In a zone
// with no clock change its wall clock is right, and this module finds the offsets. The
// parser gives a typed `utc` or `gmt` another name, so this name means no typed zone.
const PARSER_ZONE = "Etc/GMT";

/** The wall clock of an ISO string, as the milliseconds it would be in UTC. */
const wallOf = (iso: string): number => Date.parse(`${iso.slice(0, 23)}Z`);

// Date reads a repeated time as the first one and moves a skipped time forward.
const localInstant = (wall: number): TimeStamp => {
  const w = new Date(wall);
  return new TimeStamp(
    new Date(
      w.getUTCFullYear(),
      w.getUTCMonth(),
      w.getUTCDate(),
      w.getUTCHours(),
      w.getUTCMinutes(),
      w.getUTCSeconds(),
      w.getUTCMilliseconds(),
    ),
  );
};

/** The offset of `zone` from UTC at `ms`, in milliseconds. */
const offsetIn = (zone: string, ms: number): number => {
  const parts = new Intl.DateTimeFormat("en-US", {
    timeZone: zone,
    hourCycle: "h23",
    year: "numeric",
    month: "numeric",
    day: "numeric",
    hour: "numeric",
    minute: "numeric",
    second: "numeric",
  }).formatToParts(ms);
  const get = (type: Intl.DateTimeFormatPartTypes): number =>
    Number(parts.find((p) => p.type === type)?.value);
  const wall = Date.UTC(
    get("year"),
    get("month") - 1,
    get("day"),
    get("hour"),
    get("minute"),
    get("second"),
  );
  return wall - Math.floor(ms / 1000) * 1000;
};

const DAY_MS = 24 * 60 * MINUTE_MS;

// Treats a repeated time and a skipped time as localInstant does.
const instantIn = (zone: string, wall: number): TimeStamp => {
  const before = offsetIn(zone, wall - DAY_MS);
  const after = offsetIn(zone, wall + DAY_MS);
  const isAfterChange =
    offsetIn(zone, wall - before) !== before && offsetIn(zone, wall - after) === after;
  return new TimeStamp(new Date(wall - (isAfterChange ? after : before)));
};

const instantOf = (iso: string, wall: number, zone: string | null): TimeStamp => {
  if (zone == null || zone === PARSER_ZONE) return localInstant(wall);
  try {
    return instantIn(zone, wall);
  } catch {
    // Intl refuses some names that the parser knows, such as `America/Indiana`.
    return new TimeStamp(new Date(Date.parse(iso) + wall - wallOf(iso)));
  }
};

/** A date the parser found in a phrase. */
export interface PhraseDate {
  /** Null for a date that repeats, such as `every tuesday`. */
  start: TimeStamp | null;
  /** The first instant after the date, or null when the phrase names one instant. */
  end: TimeStamp | null;
  /** The phrase names a calendar unit, such as a day or a week, not a time of day. */
  calendar: boolean;
}

const ELAPSED_RE = /\b(?:hour|minute|second)s?\b/;

/** Reads the dates in a parsed phrase, in local time unless the phrase names a zone. */
export const readDates = (doc: ReturnType<Language>, now: TimeStamp): PhraseDate[] => {
  const nowDate = now.date();
  const nowWall = nowDate.getTime() - nowDate.getTimezoneOffset() * MINUTE_MS;
  const parse = (wall: number) =>
    doc.dates({ today: new Date(wall), timezone: PARSER_ZONE }).get();
  // `2 hours ago` counts elapsed time, which differs from the wall clock across a clock
  // change. Such a time moves with now, and a time of day such as `1pm` does not.
  const moved = ELAPSED_RE.test(doc.text()) ? parse(nowWall + MINUTE_MS) : null;
  return parse(nowWall).map(({ start, end, unit, timezone }, i) => {
    const resolve = (iso: string, movedIso?: string | null): TimeStamp => {
      const wall = wallOf(iso);
      if (movedIso != null && wallOf(movedIso) - wall === MINUTE_MS)
        return new TimeStamp(new Date(nowDate.getTime() + wall - nowWall));
      return instantOf(iso, wall, timezone);
    };
    const calendar = unit != null && unit !== "time";
    const out: PhraseDate = { start: null, end: null, calendar };
    if (start != null) out.start = resolve(start, moved?.[i]?.start);
    if (end == null) return out;
    const endWall = wallOf(end);
    if (new Date(endWall).getUTCMilliseconds() !== 999)
      out.end = resolve(end, moved?.[i]?.end);
    // A day, week, or month ends on its last millisecond. A time of day gets the last
    // millisecond of its day too, which is not a real end.
    else if (calendar) out.end = instantOf(end, endWall + 1, timezone);
    return out;
  });
};

const SHORT_UNITS: Record<string, TimeSpan> = {
  hour: TimeSpan.HOUR,
  hr: TimeSpan.HOUR,
  minute: TimeSpan.MINUTE,
  min: TimeSpan.MINUTE,
  second: TimeSpan.SECOND,
  sec: TimeSpan.SECOND,
};

const SHORT_UNIT_RE =
  /^(?:(?:since|in|within)\s+)?(?:the\s+)?(?:(start|beginning|end)\s+of\s+)?(?:the\s+)?(last|past|this past|previous|next|this|current)\s+(hour|hr|minute|min|second|sec)$/i;

// The start of the local clock unit that holds `now`. The fields of a Date cannot tell
// the two passes of a repeated hour apart, so this rounds the instant itself.
const startOfUnit = (now: TimeStamp, unit: TimeSpan): TimeStamp => {
  const date = now.date();
  const ms = date.getTime();
  const wall = ms - date.getTimezoneOffset() * MINUTE_MS;
  const size = Number(unit.milliseconds);
  return new TimeStamp(new Date(ms - (((wall % size) + size) % size)));
};

/** A phrase date with both ends. */
export interface ShortUnitDate extends PhraseDate {
  start: TimeStamp;
  end: TimeStamp;
}

/**
 * Reads one hour, minute, or second named from now, or its start or end. The parser
 * takes these from the clock of the machine in {@link PARSER_ZONE}, not from now.
 * `last hour` is the hour before now and `next hour` the hour after it, as
 * `last 2 hours` and `next 2 hours` count from now. `this hour` is the hour of the
 * clock.
 * @returns the date, or null for any other text.
 */
export const readShortUnit = (text: string, now: TimeStamp): ShortUnitDate | null => {
  const match = SHORT_UNIT_RE.exec(text.trim());
  if (match == null) return null;
  const edge = match[1]?.toLowerCase();
  const which = match[2].toLowerCase();
  const unit = SHORT_UNITS[match[3].toLowerCase()];
  const calendar = which === "this" || which === "current";
  let start = now;
  if (calendar) start = startOfUnit(now, unit);
  else if (which !== "next") start = now.sub(unit);
  const end = start.add(unit);
  if (edge == null) return { start, end, calendar };
  const instant = edge === "end" ? end : start;
  return { start: instant, end: instant, calendar: false };
};

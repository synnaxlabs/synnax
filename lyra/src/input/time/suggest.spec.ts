// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { renderHook } from "@testing-library/react";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

import { Input } from "@/input";
import { preloadTimeLanguage } from "@/testutil";

const NOW = new TimeStamp(new Date(2026, 7, 23, 14, 5, 0, 0));

const local = (day: number, hour: number, minute: number = 0): TimeStamp =>
  new TimeStamp(new Date(2026, 7, day, hour, minute));

describe("Input.suggestTimeRange", () => {
  preloadTimeLanguage();
  let language: Input.Language;
  beforeAll(() => {
    const { result } = renderHook(() => Input.useLanguage());
    if (result.current == null) throw new Error("time language not loaded");
    language = result.current;
  });

  it("should accept now as a Date", () => {
    expect(Input.suggestTimeRange("since 1pm", language, NOW.date())).toEqual(
      new TimeRange(local(23, 13), NOW),
    );
  });

  it("should read now given as a string with no zone as local time", () => {
    expect(Input.suggestTimeRange("since 1pm", language, "2026-08-23 14:05")).toEqual(
      new TimeRange(local(23, 13), NOW),
    );
  });

  it("should read a day and a span of times", () => {
    expect(Input.suggestTimeRange("Yesterday from 1pm to 2pm", language, NOW)).toEqual(
      new TimeRange(local(22, 13), local(22, 14)),
    );
    expect(Input.suggestTimeRange("today 9:30-10:15am", language, NOW)).toEqual(
      new TimeRange(local(23, 9, 30), local(23, 10, 15)),
    );
  });

  it("should cover all of a day it names, up to the next midnight", () => {
    expect(Input.suggestTimeRange("yesterday", language, NOW)).toEqual(
      new TimeRange(local(22, 0), local(23, 0)),
    );
  });

  it("should read a start and a length", () => {
    expect(Input.suggestTimeRange("2h ago for 1h", language, NOW)).toEqual(
      new TimeRange(NOW.sub(TimeSpan.hours(2)), NOW.sub(TimeSpan.hours(1))),
    );
    expect(
      Input.suggestTimeRange("yesterday 1pm for half an hour", language, NOW),
    ).toEqual(new TimeRange(local(22, 13), local(22, 13, 30)));
  });

  it("should read a start until now", () => {
    expect(Input.suggestTimeRange("since 1pm", language, NOW)).toEqual(
      new TimeRange(local(23, 13), NOW),
    );
  });

  it("should read two ends", () => {
    expect(Input.suggestTimeRange("3h ago to 1h ago", language, NOW)).toEqual(
      new TimeRange(NOW.sub(TimeSpan.hours(3)), NOW.sub(TimeSpan.hours(1))),
    );
    expect(Input.suggestTimeRange("30m ago to now", language, NOW)).toEqual(
      new TimeRange(NOW.sub(TimeSpan.minutes(30)), NOW),
    );
  });

  it("should read two ends that hold a spaced minus", () => {
    expect(Input.suggestTimeRange("now - 1h to now", language, NOW)).toEqual(
      new TimeRange(NOW.sub(TimeSpan.hours(1)), NOW),
    );
    expect(Input.suggestTimeRange("now - 2h to now - 1h", language, NOW)).toEqual(
      new TimeRange(NOW.sub(TimeSpan.hours(2)), NOW.sub(TimeSpan.hours(1))),
    );
  });

  it("should read a range pasted from a window's tooltip", () => {
    const text = "2026-08-22 13:00:00.000 → 2026-08-22 14:00:00.000";
    expect(Input.suggestTimeRange(text, language, NOW)).toEqual(
      new TimeRange(local(22, 13), local(22, 14)),
    );
  });

  it("should place a time of day alone on the day of the other end", () => {
    expect(Input.suggestTimeRange("13:00 to 14:00 yesterday", language, NOW)).toEqual(
      new TimeRange(local(22, 13), local(22, 14)),
    );
    expect(Input.suggestTimeRange("yesterday 10pm to 2am", language, NOW)).toEqual(
      new TimeRange(local(22, 22), local(23, 2)),
    );
    expect(Input.suggestTimeRange("10pm to 2am yesterday", language, NOW)).toEqual(
      new TimeRange(local(21, 22), local(22, 2)),
    );
  });

  it("should place a time of day alone before now", () => {
    expect(Input.suggestTimeRange("since 3pm", language, NOW)).toEqual(
      new TimeRange(local(22, 15), NOW),
    );
    expect(Input.suggestTimeRange("10pm to 2am", language, NOW)).toEqual(
      new TimeRange(local(22, 22), local(23, 2)),
    );
    expect(Input.suggestTimeRange("1pm to 3pm", language, NOW)).toEqual(
      new TimeRange(local(23, 13), local(23, 15)),
    );
    expect(Input.suggestTimeRange("22:00", language, NOW)).toEqual(
      new TimeRange(local(22, 22), local(22, 23)),
    );
  });

  it("should end on the last day of a span of days", () => {
    expect(Input.suggestTimeRange("aug 17 through aug 19", language, NOW)).toEqual(
      new TimeRange(local(17, 0), local(20, 0)),
    );
  });

  it("should read nothing when other words name a range", () => {
    expect(Input.suggestTimeRange("monday test", language, NOW)).toBeNull();
  });

  describe.each([
    ["hour", "hr", TimeSpan.HOUR, local(23, 14)],
    ["minute", "min", TimeSpan.MINUTE, local(23, 14, 5)],
    ["second", "sec", TimeSpan.SECOND, local(23, 14, 5)],
  ])("one %s", (unit, short, span, start) => {
    // Inside each unit, so a clock unit differs from the time before and after now.
    const now = NOW.add(TimeSpan.milliseconds(500));
    const read = (text: string) => Input.suggestTimeRange(text, language, now);

    it("should read the last one as the time before now", () => {
      const last = new TimeRange(now.sub(span), now);
      expect(read(`last 2 ${unit}s`)?.end).toEqual(last.end);
      for (const text of [
        `last ${unit}`,
        `Past ${unit}`,
        `the last ${unit}`,
        `in the last ${unit}`,
        `within the past ${unit}`,
        `this past ${unit}`,
        `previous ${unit}`,
        `last ${short}`,
        `since last ${unit}`,
        `last ${unit} to now`,
      ])
        expect(read(text), text).toEqual(last);
    });

    it("should read the next one as the time after now", () => {
      const next = new TimeRange(now, now.add(span));
      expect(read(`next 2 ${unit}s`)?.start).toEqual(next.start);
      expect(read(`next ${unit}`)).toEqual(next);
    });

    it("should read this one as the unit of the clock", () => {
      const clock = new TimeRange(start, start.add(span));
      expect(read(`this ${unit}`)).toEqual(clock);
      expect(read(`the current ${unit}`)).toEqual(clock);
      expect(read(`since this ${unit}`)).toEqual(new TimeRange(start, now));
      expect(read(`start of this ${unit} to end of this ${unit}`)).toEqual(clock);
    });
  });

  it("should keep a longer unit on the calendar", () => {
    expect(Input.suggestTimeRange("last day", language, NOW)).toEqual(
      new TimeRange(local(22, 0), local(23, 0)),
    );
    expect(Input.suggestTimeRange("last week", language, NOW)).toEqual(
      new TimeRange(local(10, 0), local(17, 0)),
    );
    expect(Input.suggestTimeRange("this week", language, NOW)).toEqual(
      new TimeRange(local(17, 0), local(24, 0)),
    );
  });

  it("should read an instant alone as the hour after it", () => {
    expect(Input.suggestTimeRange("3h ago", language, NOW)).toEqual(
      new TimeRange(NOW.sub(TimeSpan.hours(3)), NOW.sub(TimeSpan.hours(2))),
    );
    expect(Input.suggestTimeRange("yesterday 1pm", language, NOW)).toEqual(
      new TimeRange(local(22, 13), local(22, 14)),
    );
  });

  it("should end the hour after an instant at now", () => {
    expect(Input.suggestTimeRange("10m ago", language, NOW)).toEqual(
      new TimeRange(NOW.sub(TimeSpan.minutes(10)), NOW),
    );
  });

  it("should read nothing for an instant after now", () => {
    expect(Input.suggestTimeRange("in 2 hours", language, NOW)).toBeNull();
  });

  it("should read nothing for text that names no time", () => {
    expect(Input.suggestTimeRange("purple", language, NOW)).toBeNull();
    expect(Input.suggestTimeRange("", language, NOW)).toBeNull();
  });
});

describe("clock changes", () => {
  preloadTimeLanguage();
  let language: Input.Language;
  beforeAll(() => {
    const { result } = renderHook(() => Input.useLanguage());
    if (result.current == null) throw new Error("time language not loaded");
    language = result.current;
  });
  afterEach(() => {
    vi.unstubAllEnvs();
  });

  const utc = (iso: string): TimeStamp => new TimeStamp(new Date(iso));
  const range = (start: string, end: string): TimeRange =>
    new TimeRange(utc(start), utc(end));

  // The parser keeps the clock changes of one year. The dates of a change move by up to
  // a week between years, so the days after a change in each of these years cover both
  // sides of its error.
  interface Change {
    zone: string;
    name: string;
    days: [year: number, month: number, date: number][];
  }
  const CHANGES: Change[] = [
    {
      zone: "America/New_York",
      name: "spring",
      days: [
        [2024, 3, 10],
        [2025, 3, 9],
        [2026, 3, 8],
        [2027, 3, 14],
      ],
    },
    {
      zone: "America/New_York",
      name: "fall",
      days: [
        [2024, 11, 3],
        [2025, 11, 2],
        [2026, 11, 1],
        [2027, 11, 7],
      ],
    },
    {
      zone: "Europe/Berlin",
      name: "spring",
      days: [
        [2024, 3, 31],
        [2025, 3, 30],
        [2026, 3, 29],
        [2027, 3, 28],
      ],
    },
    {
      zone: "Europe/Berlin",
      name: "fall",
      days: [
        [2024, 10, 27],
        [2025, 10, 26],
        [2026, 10, 25],
        [2027, 10, 31],
      ],
    },
    { zone: "Asia/Kolkata", name: "no", days: [[2026, 11, 1]] },
    { zone: "UTC", name: "no", days: [[2026, 11, 1]] },
  ];

  describe.each(CHANGES)("around the $name change in $zone", ({ zone, days }) => {
    beforeEach(() => {
      vi.stubEnv("TZ", zone);
    });

    it.each(days)("should keep the typed times near %i-%i-%i", (year, month, date) => {
      for (let day = date - 8; day <= date + 8; day++) {
        const at = (d: number, hour: number): TimeStamp =>
          new TimeStamp(new Date(year, month - 1, d, hour));
        const now = at(day, 15);
        const read = (text: string) => Input.suggestTimeRange(text, language, now);
        expect(read("yesterday from 1pm to 2pm")).toEqual(
          new TimeRange(at(day - 1, 13), at(day - 1, 14)),
        );
        expect(read("yesterday")).toEqual(new TimeRange(at(day - 1, 0), at(day, 0)));
      }
    });
  });

  it("should name the right day late in the evening after a change", () => {
    vi.stubEnv("TZ", "America/New_York");
    const now = utc("2026-11-04T04:30:00Z"); // 23:30 on November 3
    expect(Input.suggestTimeRange("yesterday", language, now)).toEqual(
      range("2026-11-02T05:00:00Z", "2026-11-03T05:00:00Z"),
    );
  });

  it("should count elapsed hours across a change", () => {
    vi.stubEnv("TZ", "America/New_York");
    const now = utc("2026-11-01T07:30:00Z"); // 02:30, after the repeated hour
    const read = (text: string) => Input.suggestTimeRange(text, language, now);
    expect(read("3 hours ago to 1 hour ago")).toEqual(
      range("2026-11-01T04:30:00Z", "2026-11-01T06:30:00Z"),
    );
    expect(read("last 3 hours")).toEqual(
      range("2026-11-01T04:30:00Z", "2026-11-01T07:30:00Z"),
    );
  });

  it("should read this hour in each pass of a repeated hour", () => {
    vi.stubEnv("TZ", "America/New_York");
    const read = (now: string) =>
      Input.suggestTimeRange("this hour", language, utc(now));
    expect(read("2026-11-01T05:30:00Z")).toEqual(
      range("2026-11-01T05:00:00Z", "2026-11-01T06:00:00Z"),
    );
    expect(read("2026-11-01T06:30:00Z")).toEqual(
      range("2026-11-01T06:00:00Z", "2026-11-01T07:00:00Z"),
    );
  });

  it("should start this hour on the clock in a zone with a half-hour offset", () => {
    vi.stubEnv("TZ", "Asia/Kolkata");
    // 14:05 in Kolkata.
    expect(
      Input.suggestTimeRange("this hour", language, utc("2026-08-23T08:35:00Z")),
    ).toEqual(range("2026-08-23T08:30:00Z", "2026-08-23T09:30:00Z"));
  });

  it("should read a repeated time as the first and move a skipped time forward", () => {
    vi.stubEnv("TZ", "America/New_York");
    const read = (text: string, now: string) =>
      Input.suggestTimeRange(text, language, utc(now))?.start;
    expect(read("yesterday 1:30am", "2026-11-02T20:00:00Z")).toEqual(
      utc("2026-11-01T05:30:00Z"),
    );
    expect(read("yesterday 2:30am", "2026-03-09T20:00:00Z")).toEqual(
      utc("2026-03-08T07:30:00Z"),
    );
  });

  it("should end a day at midnight when its last hour repeats", () => {
    vi.stubEnv("TZ", "America/Santiago");
    const now = utc("2026-04-05T19:00:00Z");
    expect(Input.suggestTimeRange("yesterday", language, now)).toEqual(
      range("2026-04-04T03:00:00Z", "2026-04-05T04:00:00Z"),
    );
  });

  describe("in a zone the text names", () => {
    const read = (text: string, now: string) =>
      Input.suggestTimeRange(text, language, utc(now))?.start;

    it("should use the clock changes of that zone", () => {
      vi.stubEnv("TZ", "UTC");
      expect(read("yesterday 1pm eastern time", "2026-11-03T20:00:00Z")).toEqual(
        utc("2026-11-02T18:00:00Z"),
      );
      expect(read("yesterday 1pm eastern time", "2026-03-10T20:00:00Z")).toEqual(
        utc("2026-03-09T17:00:00Z"),
      );
      expect(read("yesterday 1:30am eastern time", "2026-11-02T20:00:00Z")).toEqual(
        utc("2026-11-01T05:30:00Z"),
      );
      expect(read("yesterday 2:30am eastern time", "2026-03-09T20:00:00Z")).toEqual(
        utc("2026-03-08T07:30:00Z"),
      );
    });

    it("should count days from the local date of the user", () => {
      vi.stubEnv("TZ", "America/New_York");
      // 01:00 on November 3 in New York, 22:00 on November 2 in Los Angeles.
      const early = "2026-11-03T06:00:00Z";
      expect(read("yesterday 1pm eastern time", early)).toEqual(
        utc("2026-11-02T18:00:00Z"),
      );
      expect(read("yesterday 1pm pacific time", early)).toEqual(
        utc("2026-11-02T21:00:00Z"),
      );
      // 23:00 on November 3 in New York, 13:00 on November 4 in Tokyo.
      expect(read("yesterday 1pm jst", "2026-11-04T04:00:00Z")).toEqual(
        utc("2026-11-02T04:00:00Z"),
      );
    });

    it("should read UTC and GMT apart from local time", () => {
      vi.stubEnv("TZ", "America/New_York");
      for (const zone of ["utc", "gmt"])
        expect(read(`yesterday 1pm ${zone}`, "2026-11-03T20:00:00Z")).toEqual(
          utc("2026-11-02T13:00:00Z"),
        );
    });

    it("should use the offset of the parser for a zone Intl does not know", () => {
      vi.stubEnv("TZ", "UTC");
      expect(read("yesterday 1pm etc/gmt+13", "2026-11-03T20:00:00Z")).toEqual(
        utc("2026-11-03T02:00:00Z"),
      );
      const now = utc("2026-11-03T20:00:00Z");
      expect(Input.suggestTimeRange("yesterday etc/gmt+13", language, now)).toEqual(
        range("2026-11-02T13:00:00Z", "2026-11-03T13:00:00Z"),
      );
    });
  });
});

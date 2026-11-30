// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { parseDuration, parsePhrase } from "@/input/time/phrase";

// A Sunday.
const NOW = new TimeStamp(new Date(2026, 7, 23, 14, 5, 0, 0));
// A Wednesday.
const WEDNESDAY = new TimeStamp(new Date(2026, 7, 19, 14, 5, 0, 0));

const at = (
  month: number,
  day: number,
  hour: number = 0,
  minute: number = 0,
  year: number = 2026,
): TimeStamp => new TimeStamp(new Date(year, month, day, hour, minute));

const instant = (ts: TimeStamp) => ({ range: new TimeRange(ts, ts), whole: false });

const span = (start: TimeStamp, end: TimeStamp) => ({
  range: new TimeRange(start, end),
  whole: false,
});

const whole = (start: TimeStamp, end: TimeStamp) => ({
  range: new TimeRange(start, end),
  whole: true,
});

const days = (month: number, first: number, last: number = first) =>
  whole(at(month, first), at(month, last + 1));

describe("parsePhrase", () => {
  describe("days", () => {
    it.each([
      ["yesterday", days(7, 22)],
      ["today", days(7, 23)],
      ["Tomorrow", days(7, 24)],
    ])("should read %s as all of its day", (text, expected) => {
      expect(parsePhrase(text, NOW)).toEqual(expected);
    });

    it.each([
      ["2 days ago", days(7, 21)],
      ["two weeks ago", days(7, 9)],
      ["a week ago", days(7, 16)],
      ["1 week ago", days(7, 16)],
      ["in 3 days", days(7, 26)],
      ["3 days from now", days(7, 26)],
      ["2 months ago", days(5, 23)],
      ["1 year ago", whole(at(7, 23, 0, 0, 2025), at(7, 24, 0, 0, 2025))],
    ])("should read %s as all of the day it lands on", (text, expected) => {
      expect(parsePhrase(text, NOW)).toEqual(expected);
    });

    it("should hold a month offset to the last day of a shorter month", () => {
      const now = new TimeStamp(new Date(2026, 2, 31, 12));
      expect(parsePhrase("1 month ago", now)).toEqual(days(1, 28));
    });
  });

  describe("weekdays", () => {
    it.each([
      ["sunday", days(7, 23)],
      ["monday", days(7, 24)],
      ["this monday", days(7, 24)],
      ["next monday", days(7, 24)],
      ["mon", days(7, 24)],
      ["friday", days(7, 28)],
      ["next sunday", days(7, 30)],
      ["last monday", days(7, 10)],
      ["last saturday", days(7, 15)],
      ["last sunday", days(7, 16)],
    ])("should read %s on a Sunday", (text, expected) => {
      expect(parsePhrase(text, NOW)).toEqual(expected);
    });

    it.each([
      ["wednesday", days(7, 19)],
      ["this friday", days(7, 21)],
      ["friday", days(7, 21)],
      ["next friday", days(7, 28)],
      ["last friday", days(7, 14)],
      ["monday", days(7, 24)],
      ["next monday", days(7, 24)],
      ["last wednesday", days(7, 12)],
      ["tues", days(7, 25)],
    ])("should read %s on a Wednesday", (text, expected) => {
      expect(parsePhrase(text, WEDNESDAY)).toEqual(expected);
    });
  });

  describe("calendar units", () => {
    it.each([
      ["this week", days(7, 17, 23)],
      ["last week", days(7, 10, 16)],
      ["next week", whole(at(7, 24), at(7, 31))],
      ["this month", whole(at(7, 1), at(8, 1))],
      ["last month", whole(at(6, 1), at(7, 1))],
      ["next month", whole(at(8, 1), at(9, 1))],
      ["this year", whole(at(0, 1), at(0, 1, 0, 0, 2027))],
      ["last year", whole(at(0, 1, 0, 0, 2025), at(0, 1))],
      ["next year", whole(at(0, 1, 0, 0, 2027), at(0, 1, 0, 0, 2028))],
    ])("should read %s as all of it", (text, expected) => {
      expect(parsePhrase(text, NOW)).toEqual(expected);
    });

    it("should start a week on Monday", () => {
      const monday = new TimeStamp(new Date(2026, 7, 17, 9));
      expect(parsePhrase("this week", monday)).toEqual(days(7, 17, 23));
    });
  });

  describe("dates", () => {
    it.each([
      ["aug 17", days(7, 17)],
      ["August 17th", days(7, 17)],
      ["aug. 17", days(7, 17)],
      ["17 aug", days(7, 17)],
      ["17th aug", days(7, 17)],
      ["sept 3", days(8, 3)],
      ["march 31", days(2, 31)],
      ["aug 17 2025", whole(at(7, 17, 0, 0, 2025), at(7, 18, 0, 0, 2025))],
      ["aug 17, 2025", whole(at(7, 17, 0, 0, 2025), at(7, 18, 0, 0, 2025))],
      ["2026-08-17", days(7, 17)],
      ["august", whole(at(7, 1), at(8, 1))],
      ["december", whole(at(11, 1), at(0, 1, 0, 0, 2027))],
      ["march 2025", whole(at(2, 1, 0, 0, 2025), at(3, 1, 0, 0, 2025))],
    ])("should read %s", (text, expected) => {
      expect(parsePhrase(text, NOW)).toEqual(expected);
    });

    it("should read nothing for a day that does not exist", () => {
      expect(parsePhrase("feb 30", NOW)).toBeNull();
      expect(parsePhrase("2026-02-30", NOW)).toBeNull();
    });
  });

  describe("offsets from now", () => {
    it.each([
      ["3h ago", NOW.sub(TimeSpan.hours(3))],
      ["3 hours ago", NOW.sub(TimeSpan.hours(3))],
      ["an hour ago", NOW.sub(TimeSpan.hours(1))],
      ["half an hour ago", NOW.sub(TimeSpan.minutes(30))],
      ["1.5 hours ago", NOW.sub(TimeSpan.minutes(90))],
      ["5 seconds ago", NOW.sub(TimeSpan.seconds(5))],
      ["1 sec ago", NOW.sub(TimeSpan.seconds(1))],
      ["2 hours and 30 minutes ago", NOW.sub(TimeSpan.minutes(150))],
      ["in 2 hours", NOW.add(TimeSpan.hours(2))],
      ["in an hour", NOW.add(TimeSpan.hours(1))],
      ["2 hours from now", NOW.add(TimeSpan.hours(2))],
      ["in 5m", NOW.add(TimeSpan.minutes(5))],
    ])("should read %s as an instant", (text, expected) => {
      expect(parsePhrase(text, NOW)).toEqual(instant(expected));
    });
  });

  describe("times of day", () => {
    it.each([
      ["1pm", at(7, 23, 13)],
      ["3 pm", at(7, 23, 15)],
      ["3:30pm", at(7, 23, 15, 30)],
      ["9:30am", at(7, 23, 9, 30)],
      ["15:30", at(7, 23, 15, 30)],
      ["12am", at(7, 23, 0)],
      ["12pm", at(7, 23, 12)],
      ["12:30am", at(7, 23, 0, 30)],
      ["noon", at(7, 23, 12)],
      ["midnight", at(7, 23, 0)],
      ["at 3pm", at(7, 23, 15)],
    ])("should read %s as an instant today", (text, expected) => {
      expect(parsePhrase(text, NOW)).toEqual(instant(expected));
    });

    it("should keep seconds and milliseconds", () => {
      const expected = new TimeStamp(new Date(2026, 7, 23, 14, 5, 30, 250));
      expect(parsePhrase("14:05:30.25", NOW)).toEqual(instant(expected));
    });

    it.each(["3", "13pm", "0am", "12:60", "24:00"])(
      "should read nothing for %s",
      (text) => {
        expect(parsePhrase(text, NOW)).toBeNull();
      },
    );

    it.each([
      ["9:30-10:15am", at(7, 23, 9, 30), at(7, 23, 10, 15)],
      ["9-10am", at(7, 23, 9), at(7, 23, 10)],
      ["1pm to 2pm", at(7, 23, 13), at(7, 23, 14)],
      ["from 1pm until 2pm", at(7, 23, 13), at(7, 23, 14)],
      ["13:00-14:00", at(7, 23, 13), at(7, 23, 14)],
      ["11-1pm", at(7, 23, 11), at(7, 23, 13)],
      ["10pm-2am", at(7, 23, 22), at(7, 24, 2)],
    ])("should read %s as a span of times", (text, start, end) => {
      expect(parsePhrase(text, NOW)).toEqual(span(start, end));
    });
  });

  describe("a day and a time", () => {
    it.each([
      ["tomorrow at 3pm", at(7, 24, 15)],
      ["yesterday 1pm", at(7, 22, 13)],
      ["yesterday from 1pm", at(7, 22, 13)],
      ["1pm yesterday", at(7, 22, 13)],
      ["noon yesterday", at(7, 22, 12)],
      ["yesterday 15:30", at(7, 22, 15, 30)],
      ["monday 3pm", at(7, 24, 15)],
      ["last monday 8:30", at(7, 10, 8, 30)],
      ["last tuesday at 5pm", at(7, 11, 17)],
      ["aug 17 at 3pm", at(7, 17, 15)],
      ["3pm on aug 17", at(7, 17, 15)],
      ["aug 17th 2025 at 3pm", at(7, 17, 15, 0, 2025)],
      ["2 days ago at 9am", at(7, 21, 9)],
      ["2026-08-22 1pm", at(7, 22, 13)],
    ])("should read %s as an instant", (text, expected) => {
      expect(parsePhrase(text, NOW)).toEqual(instant(expected));
    });

    it.each([
      ["today 9:30-10:15am", at(7, 23, 9, 30), at(7, 23, 10, 15)],
      ["nov 17 9am-10am", at(10, 17, 9), at(10, 17, 10)],
      ["yesterday from 1pm to 2pm", at(7, 22, 13), at(7, 22, 14)],
      ["yesterday 10pm to 2am", at(7, 22, 22), at(7, 23, 2)],
    ])("should read %s as a span of times", (text, start, end) => {
      expect(parsePhrase(text, NOW)).toEqual(span(start, end));
    });

    it("should read nothing for a time on more than one day", () => {
      expect(parsePhrase("last week at 3pm", NOW)).toBeNull();
      expect(parsePhrase("august 3pm", NOW)).toBeNull();
    });
  });

  it.each(["", "purple", "monday test", "yesterday-ish", "now", "3 parsecs ago"])(
    "should read nothing for %j",
    (text) => {
      expect(parsePhrase(text, NOW)).toBeNull();
    },
  );
});

describe("parseDuration", () => {
  it.each([
    ["an hour and a half", TimeSpan.minutes(90)],
    ["one and a half hours", TimeSpan.minutes(90)],
    ["half an hour", TimeSpan.minutes(30)],
    ["quarter of an hour", TimeSpan.minutes(15)],
    ["2 hours and 30 minutes", TimeSpan.minutes(150)],
    ["2 hours, 30 minutes", TimeSpan.minutes(150)],
    ["five minutes", TimeSpan.minutes(5)],
    ["90 mins", TimeSpan.minutes(90)],
  ])("should read %s", (text, expected) => {
    expect(parseDuration(text)).toEqual(expected);
  });

  it("should read nothing for text that is not a duration", () => {
    expect(parseDuration("soon")).toBeNull();
    expect(parseDuration("5 parsecs")).toBeNull();
  });
});

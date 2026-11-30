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

import { Input } from "@/input";

const NOW = new TimeStamp(new Date(2026, 7, 23, 14, 5, 0, 0));

const local = (day: number, hour: number, minute: number = 0): TimeStamp =>
  new TimeStamp(new Date(2026, 7, day, hour, minute));

describe("Input.suggestTimeRange", () => {
  it("should read a day and a span of times", () => {
    expect(Input.suggestTimeRange("Yesterday from 1pm to 2pm", NOW)).toEqual(
      new TimeRange(local(22, 13), local(22, 14)),
    );
    expect(Input.suggestTimeRange("today 9:30-10:15am", NOW)).toEqual(
      new TimeRange(local(23, 9, 30), local(23, 10, 15)),
    );
  });

  it("should cover all of a day it names, up to the next midnight", () => {
    expect(Input.suggestTimeRange("yesterday", NOW)).toEqual(
      new TimeRange(local(22, 0), local(23, 0)),
    );
  });

  it("should read a start and a length", () => {
    expect(Input.suggestTimeRange("2h ago for 1h", NOW)).toEqual(
      new TimeRange(NOW.sub(TimeSpan.hours(2)), NOW.sub(TimeSpan.hours(1))),
    );
    expect(Input.suggestTimeRange("yesterday 1pm for half an hour", NOW)).toEqual(
      new TimeRange(local(22, 13), local(22, 13, 30)),
    );
  });

  it("should read a start until now", () => {
    expect(Input.suggestTimeRange("since 1pm", NOW)).toEqual(
      new TimeRange(local(23, 13), NOW),
    );
  });

  it("should read two ends", () => {
    expect(Input.suggestTimeRange("3h ago to 1h ago", NOW)).toEqual(
      new TimeRange(NOW.sub(TimeSpan.hours(3)), NOW.sub(TimeSpan.hours(1))),
    );
    expect(Input.suggestTimeRange("30m ago to now", NOW)).toEqual(
      new TimeRange(NOW.sub(TimeSpan.minutes(30)), NOW),
    );
  });

  it("should read a range pasted from a window's tooltip", () => {
    const text = "2026-08-22 13:00:00.000 → 2026-08-22 14:00:00.000";
    expect(Input.suggestTimeRange(text, NOW)).toEqual(
      new TimeRange(local(22, 13), local(22, 14)),
    );
  });

  it("should place a time of day alone on the day of the other end", () => {
    expect(Input.suggestTimeRange("13:00 to 14:00 yesterday", NOW)).toEqual(
      new TimeRange(local(22, 13), local(22, 14)),
    );
    expect(Input.suggestTimeRange("yesterday 10pm to 2am", NOW)).toEqual(
      new TimeRange(local(22, 22), local(23, 2)),
    );
    expect(Input.suggestTimeRange("10pm to 2am yesterday", NOW)).toEqual(
      new TimeRange(local(21, 22), local(22, 2)),
    );
  });

  it("should place a time of day alone before now", () => {
    expect(Input.suggestTimeRange("since 3pm", NOW)).toEqual(
      new TimeRange(local(22, 15), NOW),
    );
    expect(Input.suggestTimeRange("10pm to 2am", NOW)).toEqual(
      new TimeRange(local(22, 22), local(23, 2)),
    );
    expect(Input.suggestTimeRange("1pm to 3pm", NOW)).toEqual(
      new TimeRange(local(23, 13), local(23, 15)),
    );
    expect(Input.suggestTimeRange("22:00", NOW)).toEqual(
      new TimeRange(local(22, 22), local(22, 23)),
    );
  });

  it("should end on the last day of a span of days", () => {
    expect(Input.suggestTimeRange("aug 17 through aug 19", NOW)).toEqual(
      new TimeRange(local(17, 0), local(20, 0)),
    );
  });

  it("should read nothing when other words name a range", () => {
    expect(Input.suggestTimeRange("monday test", NOW)).toBeNull();
  });

  it("should read an instant alone as the hour after it", () => {
    expect(Input.suggestTimeRange("3h ago", NOW)).toEqual(
      new TimeRange(NOW.sub(TimeSpan.hours(3)), NOW.sub(TimeSpan.hours(2))),
    );
    expect(Input.suggestTimeRange("yesterday 1pm", NOW)).toEqual(
      new TimeRange(local(22, 13), local(22, 14)),
    );
  });

  it("should end the hour after an instant at now", () => {
    expect(Input.suggestTimeRange("10m ago", NOW)).toEqual(
      new TimeRange(NOW.sub(TimeSpan.minutes(10)), NOW),
    );
  });

  it("should read nothing for an instant after now", () => {
    expect(Input.suggestTimeRange("in 2 hours", NOW)).toBeNull();
  });

  it("should read nothing for text that names no time", () => {
    expect(Input.suggestTimeRange("purple", NOW)).toBeNull();
    expect(Input.suggestTimeRange("", NOW)).toBeNull();
  });
});

describe("Input.suggestTimeRange phrases", () => {
  // A Wednesday.
  const WEDNESDAY = new TimeStamp(new Date(2026, 7, 19, 14, 5, 0, 0));

  const at = (
    month: number,
    day: number,
    hour: number = 0,
    minute: number = 0,
    year: number = 2026,
  ): TimeStamp => new TimeStamp(new Date(year, month, day, hour, minute));

  const days = (month: number, first: number, last: number = first): TimeRange =>
    new TimeRange(at(month, first), at(month, last + 1));

  // `for 1h` reads the instant a phrase names, in the past or the future.
  const hourFrom = (start: TimeStamp): TimeRange =>
    new TimeRange(start, start.add(TimeSpan.HOUR));

  describe("days", () => {
    it.each([
      ["yesterday", days(7, 22)],
      ["today", days(7, 23)],
      ["Tomorrow", days(7, 24)],
      ["2 days ago", days(7, 21)],
      ["two weeks ago", days(7, 9)],
      ["a week ago", days(7, 16)],
      ["in 3 days", days(7, 26)],
      ["3 days from now", days(7, 26)],
      ["2 months ago", days(5, 23)],
      ["1 year ago", new TimeRange(at(7, 23, 0, 0, 2025), at(7, 24, 0, 0, 2025))],
    ])("should read %s as all of its day", (text, expected) => {
      expect(Input.suggestTimeRange(text, NOW)).toEqual(expected);
    });

    it("should hold a month offset to the last day of a shorter month", () => {
      const now = new TimeStamp(new Date(2026, 2, 31, 12));
      expect(Input.suggestTimeRange("1 month ago", now)).toEqual(days(1, 28));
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
      expect(Input.suggestTimeRange(text, NOW)).toEqual(expected);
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
      expect(Input.suggestTimeRange(text, WEDNESDAY)).toEqual(expected);
    });
  });

  describe("calendar units", () => {
    it.each([
      ["this week", days(7, 17, 23)],
      ["last week", days(7, 10, 16)],
      ["next week", new TimeRange(at(7, 24), at(7, 31))],
      ["this month", new TimeRange(at(7, 1), at(8, 1))],
      ["last month", new TimeRange(at(6, 1), at(7, 1))],
      ["next month", new TimeRange(at(8, 1), at(9, 1))],
      ["this year", new TimeRange(at(0, 1), at(0, 1, 0, 0, 2027))],
      ["last year", new TimeRange(at(0, 1, 0, 0, 2025), at(0, 1))],
      ["next year", new TimeRange(at(0, 1, 0, 0, 2027), at(0, 1, 0, 0, 2028))],
    ])("should read %s as all of it", (text, expected) => {
      expect(Input.suggestTimeRange(text, NOW)).toEqual(expected);
    });

    it("should start a week on Monday", () => {
      const monday = new TimeStamp(new Date(2026, 7, 17, 9));
      expect(Input.suggestTimeRange("this week", monday)).toEqual(days(7, 17, 23));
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
      ["aug 17 2025", new TimeRange(at(7, 17, 0, 0, 2025), at(7, 18, 0, 0, 2025))],
      ["aug 17, 2025", new TimeRange(at(7, 17, 0, 0, 2025), at(7, 18, 0, 0, 2025))],
      ["august", new TimeRange(at(7, 1), at(8, 1))],
      ["december", new TimeRange(at(11, 1), at(0, 1, 0, 0, 2027))],
      ["march 2025", new TimeRange(at(2, 1, 0, 0, 2025), at(3, 1, 0, 0, 2025))],
    ])("should read %s", (text, expected) => {
      expect(Input.suggestTimeRange(text, NOW)).toEqual(expected);
    });

    it("should read nothing for a day that does not exist", () => {
      expect(Input.suggestTimeRange("feb 30", NOW)).toBeNull();
    });
  });

  describe("instants", () => {
    it.each([
      ["3 hours ago", NOW.sub(TimeSpan.hours(3))],
      ["an hour ago", NOW.sub(TimeSpan.hours(1))],
      ["half an hour ago", NOW.sub(TimeSpan.minutes(30))],
      ["1.5 hours ago", NOW.sub(TimeSpan.minutes(90))],
      ["1 sec ago", NOW.sub(TimeSpan.seconds(1))],
      ["2 hours and 30 minutes ago", NOW.sub(TimeSpan.minutes(150))],
      ["in 2 hours", NOW.add(TimeSpan.hours(2))],
      ["in an hour", NOW.add(TimeSpan.hours(1))],
      ["2 hours from now", NOW.add(TimeSpan.hours(2))],
      ["in 5m", NOW.add(TimeSpan.minutes(5))],
      ["1pm", at(7, 23, 13)],
      ["1 pm", at(7, 23, 13)],
      ["12am", at(7, 23, 0)],
      ["12pm", at(7, 23, 12)],
      ["noon", at(7, 23, 12)],
      ["midnight", at(7, 23, 0)],
      ["at 1pm", at(7, 23, 13)],
      ["tomorrow at 3pm", at(7, 24, 15)],
      ["yesterday from 1pm", at(7, 22, 13)],
      ["1pm yesterday", at(7, 22, 13)],
      ["noon yesterday", at(7, 22, 12)],
      ["monday 3pm", at(7, 24, 15)],
      ["last monday 8:30", at(7, 10, 8, 30)],
      ["last tuesday at 5pm", at(7, 11, 17)],
      ["aug 17 at 3pm", at(7, 17, 15)],
      ["3pm on aug 17", at(7, 17, 15)],
      ["aug 17th 2025 at 3pm", at(7, 17, 15, 0, 2025)],
      ["2 days ago at 9am", at(7, 21, 9)],
      ["2026-08-22 1pm", at(7, 22, 13)],
    ])("should read %s", (text, start) => {
      expect(Input.suggestTimeRange(`${text} for 1h`, NOW)).toEqual(hourFrom(start));
    });

    it("should keep seconds and milliseconds", () => {
      const start = new TimeStamp(new Date(2026, 7, 22, 13, 30, 15, 250));
      expect(Input.suggestTimeRange("yesterday 13:30:15.25 for 1h", NOW)).toEqual(
        hourFrom(start),
      );
    });

    it.each(["3", "13pm", "0am", "12:60", "24:00", "3 parsecs ago"])(
      "should read nothing for %s",
      (text) => {
        expect(Input.suggestTimeRange(text, NOW)).toBeNull();
      },
    );
  });

  describe("spans of times", () => {
    it.each([
      ["9:30-10:15am", at(7, 23, 9, 30), at(7, 23, 10, 15)],
      ["9-10am", at(7, 23, 9), at(7, 23, 10)],
      ["11-1pm", at(7, 23, 11), at(7, 23, 13)],
      ["10pm-2am", at(7, 23, 22), at(7, 24, 2)],
      ["from 1pm until 2pm", at(7, 23, 13), at(7, 23, 14)],
      ["nov 17 9am-10am", at(10, 17, 9), at(10, 17, 10)],
    ])("should read %s", (text, start, end) => {
      expect(Input.suggestTimeRange(text, NOW)).toEqual(new TimeRange(start, end));
    });

    it("should read nothing for a time on more than one day", () => {
      expect(Input.suggestTimeRange("last week at 3pm", NOW)).toBeNull();
      expect(Input.suggestTimeRange("august 3pm", NOW)).toBeNull();
    });
  });

  describe("durations", () => {
    it.each([
      ["an hour and a half", TimeSpan.minutes(90)],
      ["one and a half hours", TimeSpan.minutes(90)],
      ["half an hour", TimeSpan.minutes(30)],
      ["quarter of an hour", TimeSpan.minutes(15)],
      ["2 hours and 30 minutes", TimeSpan.minutes(150)],
      ["2 hours, 30 minutes", TimeSpan.minutes(150)],
      ["five minutes", TimeSpan.minutes(5)],
      ["90 mins", TimeSpan.minutes(90)],
    ])("should read a length of %s", (text, length) => {
      const start = at(7, 22, 13);
      expect(Input.suggestTimeRange(`yesterday 1pm for ${text}`, NOW)).toEqual(
        new TimeRange(start, start.add(length)),
      );
    });
  });
});

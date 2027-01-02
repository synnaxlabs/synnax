// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Input } from "@/input";

const at = (text: string): TimeStamp => new TimeStamp(text, "local");

// `2026-08-10 .. 2026-08-17`, as local time.
const range = (text: string): TimeRange => {
  const ends = text.split(" .. ");
  return new TimeRange(at(mustAt(ends, 0)), at(mustAt(ends, 1)));
};

const utc = (iso: string): TimeStamp => new TimeStamp(new Date(iso));

const ZONES = [
  "America/New_York",
  "Europe/Berlin",
  "America/Santiago",
  "Asia/Kolkata",
  "UTC",
];

describe("phrases", () => {
  afterEach(() => {
    vi.unstubAllEnvs();
  });

  describe.each(ZONES)("in %s", (zone) => {
    beforeEach(() => {
      vi.stubEnv("TZ", zone);
    });

    // A Wednesday.
    const NOW = "2026-08-19 14:05";

    it.each([
      // Days
      ["today", "2026-08-19 .. 2026-08-20"],
      ["the day before yesterday", "2026-08-17 .. 2026-08-18"],
      ["the day after tomorrow", "2026-08-21 .. 2026-08-22"],
      ["wednesday", "2026-08-19 .. 2026-08-20"],
      ["monday", "2026-08-17 .. 2026-08-18"],
      ["this friday", "2026-08-21 .. 2026-08-22"],
      ["last friday", "2026-08-14 .. 2026-08-15"],
      ["last monday", "2026-08-10 .. 2026-08-11"],
      ["this past monday", "2026-08-17 .. 2026-08-18"],
      ["next friday", "2026-08-28 .. 2026-08-29"],
      ["friday of last week", "2026-08-14 .. 2026-08-15"],
      ["next week on tuesday", "2026-08-25 .. 2026-08-26"],
      // Weeks, months, and years
      ["last week", "2026-08-10 .. 2026-08-17"],
      ["the next week", "2026-08-24 .. 2026-08-31"],
      ["this month", "2026-08-01 .. 2026-09-01"],
      ["last month", "2026-07-01 .. 2026-08-01"],
      ["next month", "2026-09-01 .. 2026-10-01"],
      ["last year", "2025-01-01 .. 2026-01-01"],
      ["2025", "2025-01-01 .. 2026-01-01"],
      ["june 2025", "2025-06-01 .. 2025-07-01"],
      ["next june", "2027-06-01 .. 2027-07-01"],
      ["next october", "2026-10-01 .. 2026-11-01"],
      ["next august", "2027-08-01 .. 2027-09-01"],
      ["last june", "2026-06-01 .. 2026-07-01"],
      ["last december", "2025-12-01 .. 2026-01-01"],
      // Written dates
      ["aug 17", "2026-08-17 .. 2026-08-18"],
      ["Monday, Aug 17th", "2026-08-17 .. 2026-08-18"],
      ["the 17th of august 2025", "2025-08-17 .. 2025-08-18"],
      ["jul 4", "2026-07-04 .. 2026-07-05"],
      ["feb 29", "2024-02-29 .. 2024-03-01"],
      ["march 5 last year", "2025-03-05 .. 2025-03-06"],
      ["the 5th of last month", "2026-07-05 .. 2026-07-06"],
      ["2026/08/17", "2026-08-17 .. 2026-08-18"],
      ["8/17/2026", "2026-08-17 .. 2026-08-18"],
      ["17/8/2026", "2026-08-17 .. 2026-08-18"],
      ["q1", "2026-01-01 .. 2026-04-01"],
      ["Q3 2025", "2025-07-01 .. 2025-10-01"],
      ["last quarter", "2026-04-01 .. 2026-07-01"],
      ["q1 to q2 2025", "2025-01-01 .. 2025-07-01"],
      ["this weekend", "2026-08-22 .. 2026-08-24"],
      ["last weekend", "2026-08-15 .. 2026-08-17"],
      ["next weekend", "2026-08-29 .. 2026-08-31"],
      ["the week of aug 13", "2026-08-10 .. 2026-08-17"],
      // Parts of a month or another unit
      ["first week of june 2025", "2025-06-01 .. 2025-06-08"],
      ["last week of february 2025", "2025-02-22 .. 2025-03-01"],
      ["the second tuesday of march 2026", "2026-03-10 .. 2026-03-11"],
      ["the 1st monday of june 2026", "2026-06-01 .. 2026-06-02"],
      ["the last friday of last month", "2026-07-31 .. 2026-08-01"],
      ["last day of the month", "2026-08-31 .. 2026-09-01"],
      ["the second tuesday of march 2026 3pm", "2026-03-10 15:00 .. 2026-03-10 16:00"],
      ["start of the month to end of the month", "2026-08-01 .. 2026-09-01"],
      ["end of last month to now", "2026-08-01 .. 2026-08-19 14:05"],
      // Parts of a day
      ["this morning", "2026-08-19 06:00 .. 2026-08-19 12:00"],
      ["this afternoon", "2026-08-19 12:00 .. 2026-08-19 18:00"],
      ["yesterday evening", "2026-08-18 18:00 .. 2026-08-19"],
      ["last night", "2026-08-18 18:00 .. 2026-08-19 06:00"],
      ["tonight", "2026-08-19 18:00 .. 2026-08-20 06:00"],
      ["aug 14 night", "2026-08-14 18:00 .. 2026-08-15 06:00"],
      ["last friday night to monday morning", "2026-08-14 18:00 .. 2026-08-17 12:00"],
      ["since monday morning", "2026-08-17 06:00 .. 2026-08-19 14:05"],
      ["this time yesterday", "2026-08-18 14:05 .. 2026-08-18 15:05"],
      ["the same time last week", "2026-08-12 14:05 .. 2026-08-12 15:05"],
      // Holidays
      ["halloween", "2025-10-31 .. 2025-11-01"],
      ["christmas 2025", "2025-12-25 .. 2025-12-26"],
      ["christmas eve to new year's day", "2025-12-24 .. 2026-01-02"],
      ["new year's eve last year", "2025-12-31 .. 2026-01-01"],
      // Amounts
      ["a fortnight ago", "2026-08-05 .. 2026-08-06"],
      ["2 hours ago", "2026-08-19 12:05 .. 2026-08-19 13:05"],
      ["2h 30m ago", "2026-08-19 11:35 .. 2026-08-19 12:35"],
      ["half an hour ago", "2026-08-19 13:35 .. 2026-08-19 14:05"],
      ["3 days ago", "2026-08-16 .. 2026-08-17"],
      ["a couple of weeks ago", "2026-08-05 .. 2026-08-06"],
      ["in 2 weeks", "2026-09-02 .. 2026-09-03"],
      ["2 days ago at 3pm", "2026-08-17 15:00 .. 2026-08-17 16:00"],
      ["last 3 days", "2026-08-16 .. 2026-08-19"],
      ["next 3 days", "2026-08-20 .. 2026-08-23"],
      ["the last 24 hours", "2026-08-18 14:05 .. 2026-08-19 14:05"],
      ["2 hours before noon", "2026-08-19 10:00 .. 2026-08-19 11:00"],
      ["3 days before yesterday", "2026-08-15 .. 2026-08-16"],
      // Times
      ["march 5 2025 2pm", "2025-03-05 14:00 .. 2025-03-05 15:00"],
      ["2pm on march 5 2025", "2025-03-05 14:00 .. 2025-03-05 15:00"],
      ["noon yesterday", "2026-08-18 12:00 .. 2026-08-18 13:00"],
      ["yesterday at midnight", "2026-08-18 .. 2026-08-18 01:00"],
      ["yesterday 12:30 a.m.", "2026-08-18 00:30 .. 2026-08-18 01:30"],
      ["3pm", "2026-08-18 15:00 .. 2026-08-18 16:00"],
      // Times of one day
      ["1-2pm yesterday", "2026-08-18 13:00 .. 2026-08-18 14:00"],
      ["yesterday 11-1pm", "2026-08-18 11:00 .. 2026-08-18 13:00"],
      ["yesterday 1pm to 2:30", "2026-08-18 13:00 .. 2026-08-18 14:30"],
      ["yesterday 09:30-1pm", "2026-08-18 09:30 .. 2026-08-18 13:00"],
      ["between 1pm and 3pm yesterday", "2026-08-18 13:00 .. 2026-08-18 15:00"],
      ["yesterday from 10pm to 2am", "2026-08-18 22:00 .. 2026-08-19 02:00"],
      ["10pm to midnight", "2026-08-18 22:00 .. 2026-08-19"],
      // Two dates
      ["aug 17-19", "2026-08-17 .. 2026-08-20"],
      ["17 to 19 august 2025", "2025-08-17 .. 2025-08-20"],
      ["aug 17 to aug 19 2025", "2025-08-17 .. 2025-08-20"],
      ["dec 30 to jan 2", "2025-12-30 .. 2026-01-03"],
      ["june to august 2025", "2025-06-01 .. 2025-09-01"],
      ["monday to friday", "2026-08-17 .. 2026-08-22"],
      ["last monday to friday", "2026-08-10 .. 2026-08-15"],
      ["monday to yesterday", "2026-08-17 .. 2026-08-19"],
      ["monday 3pm to tuesday 4pm", "2026-08-17 15:00 .. 2026-08-18 16:00"],
      ["2026-08-17 to 2026-08-18", "2026-08-17 .. 2026-08-19"],
      ["8am to 1h ago", "2026-08-19 08:00 .. 2026-08-19 13:05"],
      ["3h ago to 1pm", "2026-08-19 11:05 .. 2026-08-19 13:00"],
      ["1pm to yesterday 4pm", "2026-08-18 13:00 .. 2026-08-18 16:00"],
      ["2 hours before now to now", "2026-08-19 12:05 .. 2026-08-19 14:05"],
      ["a couple of hours ago to now", "2026-08-19 12:05 .. 2026-08-19 14:05"],
      ["twenty-five minutes ago to now", "2026-08-19 13:40 .. 2026-08-19 14:05"],
      ["a hundred minutes ago to now", "2026-08-19 12:25 .. 2026-08-19 14:05"],
      ["start of last week to end of last week", "2026-08-10 .. 2026-08-17"],
      // A start until now
      ["since monday", "2026-08-17 .. 2026-08-19 14:05"],
      ["since aug 25", "2025-08-25 .. 2026-08-19 14:05"],
      ["monday to now", "2026-08-17 .. 2026-08-19 14:05"],
      // A start and a length
      ["aug 10 for 3 days", "2026-08-10 .. 2026-08-13"],
      ["yesterday 1pm for 1:30:00", "2026-08-18 13:00 .. 2026-08-18 14:30"],
      ["2 days ago for 1 day", "2026-08-17 .. 2026-08-18"],
    ])("should read %s", (text, expected) => {
      expect(Input.suggestTimeRange(text, at(NOW))).toEqual(range(expected));
    });

    it.each([
      // Dates that do not exist, or do not fit their weekday
      "feb 30",
      "feb 29 2025",
      "friday aug 17",
      "aug 19-17",
      // Times that no timestamp holds
      "99999999 years ago",
      "now - 99999999 days",
      // More than one meaning
      "3/5/2026",
      "yesterday at 5",
      "yesterday 1 to 2",
      "within 2 hours",
      "a few days ago",
      "monday to 5pm",
      "summer",
      "week 32",
      "mid june",
      "easter",
      "new years",
      "the weekend",
      "last morning",
      "the fifth tuesday of march",
      // A part of the phrase that names nothing
      "the month",
      "q5",
      "the third week of this week",
      "yesterday morning 9am",
      "1pm to yesterday",
      "since feb 30",
      "2 days before now",
      // Words that the parser does not know
      "monday test",
      "test 1",
      "yesterday-ish",
      "yesterday yesterday",
      "1pm 2pm",
      "yesterday 25:00",
      "yesterday 13pm",
      "last",
      "2 hours",
      "5",
      // A zone that is not known, or not on a clock time
      "yesterday 1pm america/nowhere",
      "yesterday 1pm atlantis time",
      "yesterday 1pm cat",
      "yesterday jst",
      "2 hours ago jst",
    ])("should read nothing in %s", (text) => {
      expect(Input.suggestTimeRange(text, at(NOW))).toBeNull();
    });

    it.each([
      // Monday
      ["2026-08-17 09:00", "monday", "2026-08-17 .. 2026-08-18"],
      ["2026-08-17 09:00", "last monday", "2026-08-10 .. 2026-08-11"],
      ["2026-08-17 09:00", "next monday", "2026-08-24 .. 2026-08-25"],
      ["2026-08-17 09:00", "this week", "2026-08-17 .. 2026-08-24"],
      ["2026-08-17 09:00", "last sunday", "2026-08-16 .. 2026-08-17"],
      ["2026-08-17 09:00", "since monday 3pm", "2026-08-10 15:00 .. 2026-08-17 09:00"],
      // Sunday
      ["2026-08-23 14:05", "this week", "2026-08-17 .. 2026-08-24"],
      ["2026-08-23 14:05", "next monday", "2026-08-24 .. 2026-08-25"],
      ["2026-08-23 14:05", "last sunday", "2026-08-16 .. 2026-08-17"],
      // Before the part of the day starts
      [
        "2026-08-21 14:05",
        "since friday night",
        "2026-08-14 18:00 .. 2026-08-21 14:05",
      ],
      [
        "2026-08-17 05:00",
        "monday morning to now",
        "2026-08-10 06:00 .. 2026-08-17 05:00",
      ],
      [
        "2026-08-21 19:00",
        "since friday evening",
        "2026-08-21 18:00 .. 2026-08-21 19:00",
      ],
      // A day of the week is the last one that started, so today on its own day
      ["2026-08-17 09:00", "monday", "2026-08-17 .. 2026-08-18"],
      ["2026-08-17 09:00", "monday 3pm", "2026-08-10 15:00 .. 2026-08-10 16:00"],
      ["2026-08-21 14:05", "friday 5pm", "2026-08-14 17:00 .. 2026-08-14 18:00"],
      ["2026-08-21 14:05", "friday 1pm", "2026-08-21 13:00 .. 2026-08-21 14:00"],
      ["2026-08-21 14:05", "friday 1pm to 3pm", "2026-08-21 13:00 .. 2026-08-21 15:00"],
      [
        "2026-08-21 14:05",
        "10pm to 2am friday",
        "2026-08-20 22:00 .. 2026-08-21 02:00",
      ],
      ["2026-08-21 14:05", "3pm to friday 5pm", "2026-08-14 15:00 .. 2026-08-14 17:00"],
      ["2026-08-21 14:05", "friday 5pm for 2h", "2026-08-14 17:00 .. 2026-08-14 19:00"],
      ["2026-08-18 14:05", "tuesday to monday", "2026-08-18 .. 2026-08-25"],
      ["2026-08-19 14:05", "friday to tomorrow", "2026-08-14 .. 2026-08-21"],
      ["2026-08-19 14:05", "end of friday to now", "2026-08-15 .. 2026-08-19 14:05"],
      ["2026-08-19 14:05", "2 days after friday", "2026-08-16 .. 2026-08-17"],
      [
        "2026-08-19 14:05",
        "2 hours after friday 1pm",
        "2026-08-14 15:00 .. 2026-08-14 16:00",
      ],
      // Its range starts before now and can end after it
      [
        "2026-08-17 09:00",
        "monday 3pm to tuesday 4pm",
        "2026-08-10 15:00 .. 2026-08-11 16:00",
      ],
      [
        "2026-08-18 09:00",
        "monday 3pm to tuesday 4pm",
        "2026-08-17 15:00 .. 2026-08-18 16:00",
      ],
      [
        "2026-08-18 09:00",
        "monday 1pm to yesterday 4pm",
        "2026-08-17 13:00 .. 2026-08-17 16:00",
      ],
      // A date with no year
      ["2026-08-16 14:05", "aug 17", "2025-08-17 .. 2025-08-18"],
      ["2026-08-17 14:05", "aug 17", "2026-08-17 .. 2026-08-18"],
      ["2026-08-18 14:05", "aug 17", "2026-08-17 .. 2026-08-18"],
      ["2026-08-16 14:05", "aug 17-19", "2025-08-17 .. 2025-08-20"],
      ["2026-12-29 13:00", "dec 30", "2025-12-30 .. 2025-12-31"],
      ["2026-12-29 13:00", "friday nov 27", "2026-11-27 .. 2026-11-28"],
      ["2026-12-29 13:00", "monday dec 28 to friday jan 1", "2026-12-28 .. 2027-01-02"],
      ["2026-12-29 13:00", "the week of dec 30", "2026-12-28 .. 2027-01-04"],
      ["2026-06-15 14:05", "start of june to end of june", "2026-06-01 .. 2026-07-01"],
      ["2026-06-15 14:05", "december", "2025-12-01 .. 2026-01-01"],
      ["2026-06-15 14:05", "q4", "2025-10-01 .. 2026-01-01"],
      // A day of the week that only some years give the date
      [
        "2026-12-29 13:00",
        "since friday nov 27 morning",
        "2026-11-27 06:00 .. 2026-12-29 13:00",
      ],
      [
        "2026-12-29 13:00",
        "end of friday nov 27 to now",
        "2026-11-28 .. 2026-12-29 13:00",
      ],
      [
        "2026-12-29 13:00",
        "2 days after friday nov 27 to now",
        "2026-11-29 .. 2026-12-29 13:00",
      ],
      [
        "2026-12-29 13:00",
        "monday dec 21 to friday dec 25 evening",
        "2026-12-21 .. 2026-12-26",
      ],
      [
        "2026-12-29 13:00",
        "monday dec 21 to end of friday dec 25",
        "2026-12-21 .. 2026-12-26",
      ],
      ["2026-08-19 14:05", "friday aug 21", "2026-08-21 .. 2026-08-22"],
      // One edge alone, and both edges when the end comes first in the week
      ["2026-08-19 14:05", "end of friday", "2026-08-15 .. 2026-08-15 01:00"],
      ["2026-08-19 14:05", "start of june", "2026-06-01 .. 2026-06-01 01:00"],
      [
        "2026-08-19 14:05",
        "start of monday to end of friday",
        "2026-08-17 .. 2026-08-22",
      ],
      // The text names a time to come
      ["2026-08-19 14:05", "friday to next monday", "2026-08-14 .. 2026-08-25"],
      ["2026-08-17 09:00", "this friday", "2026-08-21 .. 2026-08-22"],
      ["2026-08-19 14:05", "next monday", "2026-08-24 .. 2026-08-25"],
      // The small hours
      ["2026-08-19 02:00", "last night", "2026-08-18 18:00 .. 2026-08-19 06:00"],
      // The ends of a month and a year
      ["2026-12-31 23:30", "tonight", "2026-12-31 18:00 .. 2027-01-01 06:00"],
      ["2027-01-01 00:30", "last quarter", "2026-10-01 .. 2027-01-01"],
      ["2026-05-31 10:00", "3 months ago", "2026-02-28 .. 2026-03-01"],
      ["2026-05-31 10:00", "next month", "2026-06-01 .. 2026-07-01"],
      ["2026-12-31 23:30", "tomorrow", "2027-01-01 .. 2027-01-02"],
      ["2027-01-01 00:30", "last month", "2026-12-01 .. 2027-01-01"],
      ["2027-01-01 00:30", "last week", "2026-12-21 .. 2026-12-28"],
      ["2027-01-01 00:30", "dec 30 to jan 2", "2026-12-30 .. 2027-01-03"],
      // A leap day
      ["2028-02-29 12:00", "a year ago", "2027-02-28 .. 2027-03-01"],
      ["2028-02-29 12:00", "tomorrow", "2028-03-01 .. 2028-03-02"],
    ])("should read, on %s, %s", (now, text, expected) => {
      expect(Input.suggestTimeRange(text, at(now))).toEqual(range(expected));
    });
  });

  it.each(["0 minutes ago", "0s ago", "in 0 seconds"])(
    "should read %s as now",
    (text) => {
      const now = utc("2026-08-19T18:05:00Z");
      expect(Input.suggestTimeRange(`2h ago to ${text}`, now)).toEqual(
        new TimeRange(now.sub(TimeSpan.hours(2)), now),
      );
    },
  );

  describe("across a clock change", () => {
    beforeEach(() => {
      vi.stubEnv("TZ", "America/New_York");
    });

    it("should count days on the calendar", () => {
      const now = at("2026-11-03 09:00");
      const read = (text: string) => Input.suggestTimeRange(text, now);
      expect(read("last 3 days")).toEqual(range("2026-10-31 .. 2026-11-03"));
      expect(read("oct 31 2026 1pm for 2 days")).toEqual(
        range("2026-10-31 13:00 .. 2026-11-02 13:00"),
      );
    });

    it("should count hours as elapsed time", () => {
      const read = (text: string) =>
        Input.suggestTimeRange(text, at("2026-11-03 09:00"));
      const start = at("2026-10-31 13:00");
      expect(read("oct 31 2026 1pm for 48 hours")).toEqual(
        new TimeRange(start, start.add(TimeSpan.hours(48))),
      );
      expect(read("24 hours before yesterday noon")?.start).toEqual(
        at("2026-11-02 12:00").sub(TimeSpan.hours(24)),
      );
    });
  });

  describe("with a zone", () => {
    beforeEach(() => {
      vi.stubEnv("TZ", "America/New_York");
    });
    const now = utc("2026-08-19T18:05:00Z");
    const read = (text: string) => Input.suggestTimeRange(text, now)?.start;

    it.each([
      ["yesterday 1pm jst", "2026-08-18T04:00:00Z"],
      ["1pm jst yesterday", "2026-08-18T04:00:00Z"],
      ["yesterday 1pm in central european time", "2026-08-18T11:00:00Z"],
      ["yesterday 1pm europe/berlin", "2026-08-18T11:00:00Z"],
      ["yesterday 1pm Asia/Ho_Chi_Minh", "2026-08-18T06:00:00Z"],
      ["yesterday 1pm pacific", "2026-08-18T20:00:00Z"],
      ["yesterday 1pm utc+5:30", "2026-08-18T07:30:00Z"],
      ["yesterday 1pm gmt-3", "2026-08-18T16:00:00Z"],
      ["yesterday utc", "2026-08-18T00:00:00Z"],
    ])("should read %s", (text, expected) => {
      expect(read(text)).toEqual(utc(expected));
    });

    it.each([
      ["America/New_York", "2026-08-20T03:00:00Z", "11am jst", "2026-08-20T02:00:00Z"],
      [
        "America/New_York",
        "2026-08-20T03:00:00Z",
        "11am-1pm jst",
        "2026-08-20T02:00:00Z",
      ],
      ["America/New_York", "2026-08-20T03:00:00Z", "2am utc", "2026-08-20T02:00:00Z"],
      ["Asia/Tokyo", "2026-08-19T17:00:00Z", "1pm pacific", "2026-08-18T20:00:00Z"],
      ["Asia/Tokyo", "2026-08-19T17:00:00Z", "1pm-2pm pacific", "2026-08-18T20:00:00Z"],
      [
        "Asia/Tokyo",
        "2026-08-19T17:00:00Z",
        "since 9am pacific",
        "2026-08-19T16:00:00Z",
      ],
      [
        "Asia/Tokyo",
        "2026-08-20T03:00:00Z",
        "2 hours before 1pm pacific",
        "2026-08-19T18:00:00Z",
      ],
    ])("should read, in %s at %s, the last %s", (zone, time, text, expected) => {
      vi.stubEnv("TZ", zone);
      expect(Input.suggestTimeRange(text, utc(time))?.start).toEqual(utc(expected));
    });

    it("should give the zone to both ends", () => {
      const expected = new TimeRange(
        utc("2026-08-18T17:00:00Z"),
        utc("2026-08-18T18:00:00Z"),
      );
      for (const text of [
        "yesterday from 1pm to 2pm eastern time",
        "yesterday 1pm eastern time to yesterday 2pm",
        "yesterday 1pm to yesterday 2pm eastern time",
      ])
        expect(Input.suggestTimeRange(text, now), text).toEqual(expected);
    });
  });
});

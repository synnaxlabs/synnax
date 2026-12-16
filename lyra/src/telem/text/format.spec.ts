// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Telem } from "@/telem";

const NOW = new TimeStamp(new Date(2026, 7, 23, 14, 5, 0, 0));

describe("describeDay", () => {
  it("should name nearby days and fall back to month and day", () => {
    expect(Telem.Text.describeDay(NOW, NOW)).toBe("Today");
    expect(Telem.Text.describeDay(NOW.sub(TimeSpan.DAY), NOW)).toBe("Yesterday");
    expect(Telem.Text.describeDay(NOW.add(TimeSpan.DAY), NOW)).toBe("Tomorrow");
    expect(Telem.Text.describeDay(NOW.sub(TimeSpan.days(3)), NOW)).toBe("Thursday");
    expect(Telem.Text.describeDay(NOW.sub(TimeSpan.days(30)), NOW)).toBe("Jul 24");
    expect(Telem.Text.describeDay(NOW.sub(TimeSpan.days(400)), NOW)).toBe(
      "Jul 19, 2025",
    );
  });

  it("should name the day in UTC", () => {
    const utc = (...args: [number, number, number, number]): TimeStamp =>
      new TimeStamp(new Date(Date.UTC(...args)));
    const now = utc(2026, 7, 23, 20);
    const name = (ts: TimeStamp): string => Telem.Text.describeDay(ts, now, "UTC");
    expect(name(utc(2026, 7, 23, 2))).toBe("Today");
    expect(name(utc(2026, 7, 20, 2))).toBe("Thursday");
    expect(name(utc(2026, 6, 24, 2))).toBe("Jul 24");
    expect(name(utc(2026, 0, 1, 2))).toBe("Jan 1");
  });
});

describe("formatDate", () => {
  it("should show the year only when it differs from the current one", () => {
    expect(Telem.Text.formatDate(NOW, NOW)).toBe("Aug 23");
    expect(Telem.Text.formatDate(NOW.sub(TimeSpan.days(3)), NOW)).toBe("Aug 20");
    expect(Telem.Text.formatDate(NOW.sub(TimeSpan.days(400)), NOW)).toBe(
      "Jul 19, 2025",
    );
  });
});

describe("nextMidnight", () => {
  it("should return the next local midnight", () => {
    expect(
      Telem.Text.nextMidnight(NOW).equals(new TimeStamp(new Date(2026, 7, 24))),
    ).toBe(true);
  });

  it("should return the next day's midnight at midnight", () => {
    const midnight = new TimeStamp(new Date(2026, 7, 24));
    expect(
      Telem.Text.nextMidnight(midnight).equals(new TimeStamp(new Date(2026, 7, 25))),
    ).toBe(true);
  });

  it("should return the next UTC midnight in UTC", () => {
    const now = new TimeStamp(new Date(Date.UTC(2026, 7, 23, 14, 5)));
    expect(
      Telem.Text.nextMidnight(now, "UTC").equals(
        new TimeStamp(new Date(Date.UTC(2026, 7, 24))),
      ),
    ).toBe(true);
  });
});

describe("formatTime", () => {
  it("should drop zero seconds and keep set precision", () => {
    expect(Telem.Text.formatTime(NOW)).toBe("14:05");
    expect(Telem.Text.formatTime(NOW.add(TimeSpan.seconds(32)))).toBe("14:05:32");
    expect(Telem.Text.formatTime(NOW.add(TimeSpan.milliseconds(250)))).toBe(
      "14:05:00.250",
    );
  });

  it("should drop label digits below the resolution", () => {
    const ts = NOW.add(TimeSpan.seconds(32)).add(TimeSpan.milliseconds(250));
    expect(Telem.Text.formatTime(ts, TimeSpan.MINUTE)).toBe("14:05");
    expect(Telem.Text.formatTime(ts, TimeSpan.SECOND)).toBe("14:05:32");
    expect(Telem.Text.formatTime(ts)).toBe("14:05:32.250");
  });

  it("should show the time of day in UTC", () => {
    const ts = new TimeStamp(new Date(Date.UTC(2026, 7, 23, 14, 5, 32)));
    expect(Telem.Text.formatTime(ts, undefined, "UTC")).toBe("14:05:32");
  });
});

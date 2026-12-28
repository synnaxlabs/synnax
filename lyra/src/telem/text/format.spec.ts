// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { afterEach, beforeEach, describe, expect, it } from "vitest";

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
});

describe("formatDate", () => {
  it("should show the year with no current time", () => {
    expect(Telem.Text.formatDate(NOW)).toBe("Aug 23, 2026");
  });

  it("should show the year only when it differs from the current one", () => {
    expect(Telem.Text.formatDate(NOW, NOW)).toBe("Aug 23");
    expect(Telem.Text.formatDate(NOW.sub(TimeSpan.days(3)), NOW)).toBe("Aug 20");
    expect(Telem.Text.formatDate(NOW.sub(TimeSpan.days(400)), NOW)).toBe(
      "Jul 19, 2025",
    );
  });
});

describe("startOfDay", () => {
  it("should return the local midnight before a time", () => {
    const midnight = new TimeStamp(new Date(2026, 7, 23));
    expect(Telem.Text.startOfDay(NOW).equals(midnight)).toBe(true);
    expect(Telem.Text.startOfDay(midnight).equals(midnight)).toBe(true);
  });
});

describe("toUTCDay and fromUTCDay", () => {
  // Node on Windows does not go back to the host zone when TZ is deleted, so the host
  // zone is set again by name.
  let hostTZ: string;
  beforeEach(() => {
    hostTZ = process.env.TZ ?? Intl.DateTimeFormat().resolvedOptions().timeZone;
  });
  afterEach(() => {
    process.env.TZ = hostTZ;
  });

  it("should store midnight UTC of the local day", () => {
    const day = new TimeStamp("2027-03-03T00:00:00Z");
    process.env.TZ = "America/New_York";
    const evening = new TimeStamp(new Date(2027, 2, 3, 23, 30));
    expect(Telem.Text.toUTCDay(evening).equals(day)).toBe(true);
    process.env.TZ = "Asia/Tokyo";
    const morning = new TimeStamp(new Date(2027, 2, 3, 0, 30));
    expect(Telem.Text.toUTCDay(morning).equals(day)).toBe(true);
  });

  it("should read a day picked in one time zone as the same day in another", () => {
    process.env.TZ = "America/New_York";
    const stored = Telem.Text.toUTCDay(new TimeStamp(new Date(2027, 2, 3)));
    for (const tz of ["America/Los_Angeles", "UTC", "Asia/Tokyo"]) {
      process.env.TZ = tz;
      const read = Telem.Text.fromUTCDay(stored);
      expect(read.equals(new TimeStamp(new Date(2027, 2, 3)))).toBe(true);
    }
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
});

describe("crude inputs", () => {
  const date = NOW.date();

  it("should accept a Date for each instant", () => {
    expect(Telem.Text.describeDay(date, date)).toBe("Today");
    expect(Telem.Text.formatDate(date, date)).toBe("Aug 23");
    expect(Telem.Text.formatTime(date)).toBe("14:05");
    expect(
      Telem.Text.nextMidnight(date).equals(new TimeStamp(new Date(2026, 7, 24))),
    ).toBe(true);
  });

  it("should read a string with no zone and a date triple as local time", () => {
    expect(Telem.Text.formatDate("2026-08-23", NOW)).toBe("Aug 23");
    expect(Telem.Text.formatDate([2026, 8, 23], NOW)).toBe("Aug 23");
    expect(Telem.Text.describeDay([2026, 8, 23], NOW)).toBe("Today");
    expect(Telem.Text.formatTime("2026-08-23 14:05")).toBe("14:05");
    expect(Telem.Text.nextMidnight([2026, 8, 23])).toEqual(
      new TimeStamp(new Date(2026, 7, 24)),
    );
  });

  it("should accept the resolution as a number of nanoseconds", () => {
    const ts = NOW.add(TimeSpan.seconds(32));
    expect(Telem.Text.formatTime(ts, Number(TimeSpan.MINUTE.valueOf()))).toBe("14:05");
  });
});

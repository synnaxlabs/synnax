// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { act, render } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Telem } from "@/telem";

describe("TimeRange", () => {
  it("should render time range with start and end", () => {
    const start = TimeSpan.hours(10);
    const end = TimeSpan.hours(14);
    const range = new TimeRange(start, end);
    const c = render(
      <Telem.Text.TimeRange displayTimeZone="UTC">{range}</Telem.Text.TimeRange>,
    );
    expect(c.container.textContent).toContain("Jan 1, 1970 10:00:00");
    expect(c.container.textContent).toContain("14:00:00");
  });
  it("should render open time range with Started", () => {
    const start = TimeSpan.hours(10);
    const range = new TimeRange(start, TimeStamp.MAX);
    const c = render(
      <Telem.Text.TimeRange displayTimeZone="UTC">{range}</Telem.Text.TimeRange>,
    );
    expect(c.getByText("Started Jan 1, 1970 10:00:00")).toBeTruthy();
  });
  describe("at local noon", () => {
    beforeEach(() => {
      vi.useFakeTimers();
      vi.setSystemTime(new Date(2026, 0, 15, 12));
    });
    afterEach(() => {
      vi.useRealTimers();
    });
    it("should show Today for current date", () => {
      const now = TimeStamp.now();
      const range = new TimeRange(now, now.add(TimeSpan.hours(4)));
      const c = render(<Telem.Text.TimeRange>{range}</Telem.Text.TimeRange>);
      expect(c.container.textContent).toContain("Today");
    });
    it("should lowercase today after Started", () => {
      const earlier = TimeStamp.now().sub(TimeSpan.minutes(5));
      const range = new TimeRange(earlier, TimeStamp.MAX);
      const c = render(<Telem.Text.TimeRange>{range}</Telem.Text.TimeRange>);
      expect(c.container.textContent).toMatch(/^Started today /);
    });
    it("should lowercase today after Starts", () => {
      const later = TimeStamp.now().add(TimeSpan.minutes(5));
      const range = new TimeRange(later, TimeStamp.MAX);
      const c = render(<Telem.Text.TimeRange>{range}</Telem.Text.TimeRange>);
      expect(c.container.textContent).toMatch(/^Starts today /);
    });
    it("should turn Starts into Started when the start passes", () => {
      const later = TimeStamp.now().add(TimeSpan.seconds(30));
      const range = new TimeRange(later, TimeStamp.MAX);
      const c = render(<Telem.Text.TimeRange>{range}</Telem.Text.TimeRange>);
      act(() => {
        vi.advanceTimersByTime(TimeSpan.seconds(30).milliseconds);
      });
      expect(c.container.textContent).toMatch(/^Started today /);
    });
    it("should drop Today after the computer sleeps past midnight", () => {
      const start = TimeStamp.now();
      const range = new TimeRange(start, start.add(TimeSpan.HOUR));
      const c = render(<Telem.Text.TimeRange>{range}</Telem.Text.TimeRange>);
      expect(c.container.textContent).toMatch(/^Today /);
      // A sleep moves the clock and leaves the timers where they were.
      vi.setSystemTime(new Date(2026, 0, 16, 9));
      act(() => {
        vi.advanceTimersByTime(TimeSpan.MINUTE.milliseconds);
      });
      expect(c.container.textContent).toMatch(/^Jan 15 /);
    });
  });
  describe("in July 2026", () => {
    beforeEach(() => {
      vi.useFakeTimers({ now: new Date(2026, 6, 15, 12) });
    });
    afterEach(() => {
      vi.useRealTimers();
    });
    const at = (...args: [number, number, number, number, number?]): TimeStamp =>
      new TimeStamp(new Date(...args));
    const TESTS: [string, TimeStamp, TimeStamp, string][] = [
      [
        "leave out this year",
        at(2026, 2, 3, 10),
        at(2026, 2, 5, 11),
        "Mar 3 10:00:00Mar 5 11:00:00",
      ],
      [
        "show last year once for a range within a day",
        at(2025, 11, 16, 11),
        at(2025, 11, 16, 11, 2),
        "Dec 16, 2025 11:00:0011:02:00",
      ],
      [
        "show last year on both ends of a longer range",
        at(2025, 11, 16, 11),
        at(2025, 11, 18, 9),
        "Dec 16, 2025 11:00:00Dec 18, 2025 09:00:00",
      ],
      [
        "show last year on the start alone of a range over New Year",
        at(2025, 11, 30, 18),
        at(2026, 0, 2, 10),
        "Dec 30, 2025 18:00:00Jan 2 10:00:00",
      ],
      [
        "show the year of a range that started last year",
        at(2025, 10, 3, 8),
        TimeStamp.MAX,
        "Started Nov 3, 2025 08:00:00",
      ],
      [
        "show the year of a range that starts next year",
        at(2027, 0, 12, 9),
        TimeStamp.MAX,
        "Starts Jan 12, 2027 09:00:00",
      ],
    ];
    for (const [title, start, end, expected] of TESTS)
      it(`should ${title}`, () => {
        const range = new TimeRange(start, end);
        const c = render(<Telem.Text.TimeRange>{range}</Telem.Text.TimeRange>);
        expect(c.container.textContent).toBe(expected);
      });
  });
  it("should show the year once the year turns", () => {
    vi.useFakeTimers({ now: new Date(2026, 11, 31, 23, 59, 30) });
    try {
      const start = new TimeStamp(new Date(2026, 11, 30, 10));
      const range = new TimeRange(start, TimeStamp.MAX);
      const c = render(<Telem.Text.TimeRange>{range}</Telem.Text.TimeRange>);
      expect(c.container.textContent).toBe("Started Dec 30 10:00:00");
      act(() => {
        vi.advanceTimersByTime(TimeSpan.seconds(30).milliseconds);
      });
      expect(c.container.textContent).toBe("Started Dec 30, 2026 10:00:00");
    } finally {
      vi.useRealTimers();
    }
  });
  it("should drop today once local midnight passes", () => {
    vi.useFakeTimers({ now: new Date(2026, 0, 15, 23, 59, 30) });
    try {
      const range = new TimeRange(TimeStamp.now().sub(TimeSpan.HOUR), TimeStamp.MAX);
      const c = render(<Telem.Text.TimeRange>{range}</Telem.Text.TimeRange>);
      expect(c.container.textContent).toMatch(/^Started today /);
      act(() => {
        vi.advanceTimersByTime(TimeSpan.seconds(30).milliseconds);
      });
      expect(c.container.textContent).toMatch(/^Started Jan 15 /);
    } finally {
      vi.useRealTimers();
    }
  });
  it("should return null for fully-open time range", () => {
    const range = new TimeRange(TimeStamp.MAX, TimeStamp.MAX);
    const c = render(<Telem.Text.TimeRange>{range}</Telem.Text.TimeRange>);
    expect(c.container.textContent).toBe("");
  });
  it("should show date for multi-day ranges", () => {
    const start = new TimeStamp(1704108000000000);
    const end = start.add(TimeSpan.days(2).add(TimeSpan.hours(4)));
    const range = new TimeRange(start, end);
    const c = render(<Telem.Text.TimeRange>{range}</Telem.Text.TimeRange>);
    const text = c.container.textContent || "";
    expect(text.includes("Jan") || text.includes("Dec")).toBe(true);
  });
  it("should pass through text props", () => {
    const start = TimeSpan.hours(10);
    const end = TimeSpan.hours(14);
    const range = new TimeRange(start, end);
    const c = render(
      <Telem.Text.TimeRange level="h3" color={7}>
        {range}
      </Telem.Text.TimeRange>,
    );
    expect(c.container.querySelector("h3")).toBeTruthy();
  });
  it("should handle zero span ranges", () => {
    const ts = TimeSpan.hours(10);
    const range = new TimeRange(ts, ts);
    const c = render(<Telem.Text.TimeRange>{range}</Telem.Text.TimeRange>);
    expect(c.container.textContent).toBeTruthy();
  });
});

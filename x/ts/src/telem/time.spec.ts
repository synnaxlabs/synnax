// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { afterEach, beforeEach, describe, expect, it, test, vi } from "vitest";

import { binary } from "@/binary";
import { math } from "@/math";
import { primitive } from "@/primitive";
import {
  numericTimeSpanZ,
  Rate,
  stringTimeRangeZ,
  stringTimeStampZ,
  TimeRange,
  TimeSpan,
  TimeStamp,
  type TimestampFormat,
} from "@/telem";

describe("TimeStamp", () => {
  test("construct", () => {
    const ts = new TimeStamp(1000);
    expect(ts.equals(TimeSpan.MICROSECOND)).toBe(true);
  });

  test("construct from NaN", () => {
    const ts = new TimeStamp(NaN);
    expect(ts.isZero).toBe(true);
  });

  test("construct from infinity", () => {
    const ts = new TimeStamp(Infinity);
    expect(ts.equals(TimeStamp.MAX)).toBe(true);
  });

  test("construct from negative infinity", () => {
    const ts = new TimeStamp(-Infinity);
    expect(ts.equals(TimeStamp.MIN)).toBe(true);
  });

  test("construct from CrudeValueExtension", () => {
    const ts = new TimeStamp({ value: 1000n });
    expect(ts.equals(1000)).toBe(true);
  });

  test("toString", () => {
    const ts = new TimeStamp(TimeSpan.days(90))
      .add(TimeSpan.minutes(20))
      .add(TimeSpan.milliseconds(283))
      .add(TimeSpan.microseconds(900));
    const tsString = ts.toString();
    expect(tsString).toEqual("1970-04-01T00:20:00.283Z");
  });

  test("now should advance in steps finer than a millisecond with Temporal", () => {
    const limit = typeof Temporal !== "undefined" ? TimeSpan.MILLISECOND : TimeSpan.DAY;
    // A paused thread lengthens one step, so only the finest step counts. A CI VM
    // clock can tick coarsely for a few milliseconds, so the budget is clock time.
    let finest = TimeSpan.MAX;
    const start = Date.now();
    let prev = TimeStamp.now();
    while (finest.greaterThanOrEqual(limit) && Date.now() - start < 1000) {
      const now = TimeStamp.now();
      if (!now.after(prev)) continue;
      const step = prev.span(now);
      if (step.lessThan(finest)) finest = step;
      prev = now;
    }
    expect(finest.lessThan(limit)).toBe(true);
  });

  describe("now", () => {
    afterEach(() => {
      vi.unstubAllGlobals();
    });

    it("should read Temporal when it exists", () => {
      const epochNanoseconds = 1_700_000_000_123_456_789n;
      vi.stubGlobal("Temporal", { Now: { instant: () => ({ epochNanoseconds }) } });
      expect(TimeStamp.now().valueOf()).toBe(epochNanoseconds);
    });

    it("should read Date when Temporal does not exist", () => {
      vi.stubGlobal("Temporal", undefined);
      expect(TimeStamp.now().valueOf() % TimeSpan.MILLISECOND.valueOf()).toBe(0n);
    });
  });

  test("encode", () => {
    const ts = TimeStamp.now();
    new binary.JSONCodec().encode(ts);
  });

  test("construct from TimeStamp", () => {
    const ts = new TimeStamp(TimeSpan.microseconds(10));
    expect(ts.equals(TimeSpan.microseconds(10))).toBe(true);
  });

  test("construct from a bigint", () => {
    expect(new TimeStamp(42n).valueOf()).toBe(42n);
    expect(new TimeStamp(-5n).valueOf()).toBe(-5n);
    expect(new TimeStamp(math.MAX_INT64 + 1n).valueOf()).toBe(math.MAX_INT64 + 1n);
  });

  describe("construct in the local time zone", () => {
    let originalTZ: string | undefined;
    beforeEach(() => {
      originalTZ = process.env.TZ;
      process.env.TZ = "America/Denver";
    });
    afterEach(() => {
      process.env.TZ = originalTZ;
    });

    test("from a bigint", () => {
      expect(new TimeStamp(42n, "local").valueOf()).toBe(42n);
    });

    test("from a number", () => {
      expect(new TimeStamp(42, "local").valueOf()).toBe(42n);
    });

    test("from a Number object", () => {
      // eslint-disable-next-line no-new-wrappers
      expect(new TimeStamp(new Number(42) as number, "local").valueOf()).toBe(42n);
    });

    test("from a TimeStamp", () => {
      expect(new TimeStamp(new TimeStamp(42n), "local").valueOf()).toBe(42n);
    });

    test("from a TimeSpan", () => {
      const ts = new TimeStamp(TimeSpan.microseconds(10), "local");
      expect(ts.equals(TimeSpan.microseconds(10))).toBe(true);
    });

    test("from a Date", () => {
      const date = new Date("2021-01-01T00:00:00Z");
      expect(new TimeStamp(date, "local").equals(new TimeStamp(date))).toBe(true);
    });

    test("from a value extension", () => {
      expect(new TimeStamp({ value: 42n }, "local").valueOf()).toBe(42n);
    });

    test("from a string with no zone", () => {
      expect(
        new TimeStamp("2021-01-01 12:30", "local").equals(
          new TimeStamp("2021-01-01T19:30:00Z"),
        ),
      ).toBe(true);
    });

    test("from a date string", () => {
      expect(
        new TimeStamp("2021-01-01", "local").equals(new TimeStamp("2021-01-01T07:00Z")),
      ).toBe(true);
    });

    test("from a string with a zone", () => {
      expect(
        new TimeStamp("2021-01-01T12:30:00Z", "local").equals(
          new TimeStamp("2021-01-01 12:30"),
        ),
      ).toBe(true);
    });
  });

  test("constructing from MIN and MAX as numbers", () => {
    expect(new TimeStamp(TimeStamp.MIN.nanoseconds).equals(TimeStamp.MIN)).toBe(true);
    expect(new TimeStamp(TimeStamp.MAX.nanoseconds).equals(TimeStamp.MAX)).toBe(true);
  });

  describe("construct from a string that TimeStamp.parse cannot read", () => {
    const SPECS = ["12:30", "12:30:00.22", "1/2/2021", "2021-02-30", "now", ""];
    SPECS.forEach((text) =>
      it(`should throw for "${text}"`, () => {
        expect(() => new TimeStamp(text)).toThrow(
          `unable to parse "${text}" as a timestamp`,
        );
      }),
    );
  });

  describe("construct from a string of digits", () => {
    it("should read the digits as nanoseconds", () => {
      expect(new TimeStamp("1781000060000000003").valueOf()).toEqual(
        1781000060000000003n,
      );
    });

    it("should read a negative string of digits as nanoseconds", () => {
      expect(new TimeStamp("-5").valueOf()).toEqual(-5n);
    });

    ["1781000060000000003", " 123 ", "123\n", "+5", "-5"].forEach((text) =>
      it(`should read ${JSON.stringify(text)} the same as the schema`, () => {
        expect(new TimeStamp(text)).toEqual(TimeStamp.z.parse(text));
      }),
    );

    ["", "0x10", " "].forEach((text) =>
      it(`should reject ${JSON.stringify(text)} in the constructor and schema`, () => {
        expect(() => new TimeStamp(text)).toThrow();
        expect(TimeStamp.z.safeParse(text).success).toBe(false);
      }),
    );

    it("should still parse a date string as a date", () => {
      expect(new TimeStamp("2021-01-01T12:30:00Z").valueOf()).toEqual(
        1609504200000000000n,
      );
    });

    it("should still throw for digits with a sign but no digits", () => {
      expect(() => new TimeStamp("-")).toThrow('unable to parse "-" as a timestamp');
    });
  });

  describe("datetime-local format parsing", () => {
    test("should parse as UTC by default", () => {
      const ts = new TimeStamp("2025-11-03T17:44:45.500");
      const utcTS = new TimeStamp("2025-11-03T17:44:45.500Z");

      expect(ts.valueOf()).toEqual(utcTS.valueOf());
    });

    test("should handle 1-digit milliseconds with default UTC", () => {
      const ts = new TimeStamp("2025-11-03T17:44:45.5");
      expect(ts.millisecond).toBe(500);
    });

    test("should handle 1-digit milliseconds with local", () => {
      const ts = new TimeStamp("2025-11-03T17:44:45.5", "local");
      expect(ts.millisecond).toBe(500);
    });

    test("should handle 2-digit milliseconds", () => {
      const ts = new TimeStamp("2025-11-03T17:44:45.50");
      expect(ts.millisecond).toBe(500);
    });

    test("should handle 3-digit milliseconds", () => {
      const ts = new TimeStamp("2025-11-03T17:44:45.809");
      expect(ts.millisecond).toBe(809);
    });

    test("should handle 810 milliseconds", () => {
      const ts = new TimeStamp("2025-11-03T17:44:45.810");
      expect(ts.millisecond).toBeGreaterThanOrEqual(809);
      expect(ts.millisecond).toBeLessThanOrEqual(810);
    });

    test("should handle datetime without milliseconds", () => {
      const ts = new TimeStamp("2025-11-03T17:44:45");
      expect(ts.millisecond).toBe(0);
    });

    test("should round-trip when using local TimeZone", () => {
      const input = "2025-11-03T17:44:45.809";
      const ts1 = new TimeStamp(input, "local");
      const output = ts1.toString("ISO", "local").slice(0, -1);
      const ts2 = new TimeStamp(output, "local");

      expect(ts1.valueOf()).toEqual(ts2.valueOf());
    });

    test("should round-trip across DST boundaries", () => {
      // 2025-03-09 is US DST spring-forward, 2025-11-02 is US DST fall-back. These
      // dates may have a different UTC offset than the current date, so we verify the
      // round-trip works regardless of DST transitions.
      const dstDates = [
        "2025-03-09T12:00:00.000",
        "2025-03-10T12:00:00.000",
        "2025-11-02T12:00:00.000",
        "2025-11-03T12:00:00.000",
        "2025-06-15T12:00:00.000",
        "2025-01-15T12:00:00.000",
      ];
      for (const input of dstDates) {
        const ts1 = new TimeStamp(input, "local");
        const output = ts1.toString("ISO", "local").slice(0, -1);
        const ts2 = new TimeStamp(output, "local");
        expect(ts1.valueOf()).toEqual(ts2.valueOf());
      }
    });
  });

  test("construct from date", () => {
    const ts = new TimeStamp([2021, 1, 1], "UTC");
    expect(ts.date().getUTCFullYear()).toEqual(2021);
    expect(ts.date().getUTCMonth()).toEqual(0);
    expect(ts.date().getUTCDate()).toEqual(1);
    expect([0, 1]).toContain(ts.date().getUTCHours());
    expect(ts.date().getUTCMinutes()).toEqual(0);
  });

  test("construct from date time string", () => {
    const ts = new TimeStamp("2021-01-01T00:00:00.000Z", "UTC");
    expect(ts.date().getUTCFullYear()).toEqual(2021);
    expect(ts.date().getUTCHours()).toEqual(0);
    const ts2 = new TimeStamp("2021-01-01");
    expect(ts2.equals(ts)).toBe(true);
  });

  describe("equals", () => {
    it("should return true when comparing two equal TimeStamps", () => {
      const ts1 = new TimeStamp(1000);
      const ts2 = new TimeStamp(1000);
      expect(ts1.equals(ts2)).toBe(true);
    });

    it("should handle an object with a 'value' property", () => {
      const ts1 = new TimeStamp(1000);
      const ts2 = { value: 1000n };
      expect(ts1.equals(ts2)).toBe(true);
    });

    it("should return false when comparing two different TimeStamps", () => {
      const ts1 = new TimeStamp(1000);
      const ts2 = new TimeStamp(2000);
      expect(ts1.equals(ts2)).toBe(false);
    });

    it("should handle comparison with bigint values", () => {
      const ts = new TimeStamp(1000n);
      expect(ts.equals(1000n)).toBe(true);
      expect(ts.equals(2000n)).toBe(false);
    });

    it("should handle comparison with number values", () => {
      const ts = new TimeStamp(1000);
      expect(ts.equals(1000)).toBe(true);
      expect(ts.equals(2000)).toBe(false);
    });

    it("should handle comparison with TimeSpan values", () => {
      const ts = new TimeStamp(TimeSpan.microseconds(500));
      expect(ts.equals(TimeSpan.microseconds(500))).toBe(true);
      expect(ts.equals(TimeSpan.microseconds(600))).toBe(false);
    });

    it("should handle comparison with another TimeStamp instance", () => {
      const ts1 = new TimeStamp(TimeSpan.seconds(10));
      const ts2 = new TimeStamp(TimeSpan.seconds(10));
      const ts3 = new TimeStamp(TimeSpan.seconds(20));
      expect(ts1.equals(ts2)).toBe(true);
      expect(ts1.equals(ts3)).toBe(false);
    });

    it("should handle comparison with Date objects", () => {
      const date = new Date("2024-01-15T10:30:00.000Z");
      const ts = new TimeStamp(date);
      expect(ts.equals(date)).toBe(true);

      const differentDate = new Date("2024-01-16T10:30:00.000Z");
      expect(ts.equals(differentDate)).toBe(false);
    });

    it("should handle comparison with DateComponents arrays", () => {
      const ts = new TimeStamp([2024, 3, 15], "UTC");
      const sameComponents: [number, number, number] = [2024, 3, 15];
      const differentComponents: [number, number, number] = [2024, 3, 16];

      expect(ts.equals(new TimeStamp(sameComponents, "UTC"))).toBe(true);
      expect(ts.equals(new TimeStamp(differentComponents, "UTC"))).toBe(false);
    });

    it("should handle comparison with string representations", () => {
      const ts = new TimeStamp("2021-01-01T00:00:00.000Z", "UTC");
      const sameString = "2021-01-01T00:00:00.000Z";
      const differentString = "2021-01-02T00:00:00.000Z";

      expect(ts.equals(new TimeStamp(sameString, "UTC"))).toBe(true);
      expect(ts.equals(new TimeStamp(differentString, "UTC"))).toBe(false);
    });

    it("should handle edge case comparisons", () => {
      const zeroTs = new TimeStamp(0);
      expect(zeroTs.equals(0)).toBe(true);
      expect(zeroTs.equals(TimeStamp.ZERO)).toBe(true);
      expect(zeroTs.equals(0n)).toBe(true);

      const maxTs = TimeStamp.MAX;
      expect(maxTs.equals(TimeStamp.MAX)).toBe(true);
      expect(maxTs.equals(new TimeStamp(Infinity))).toBe(true);

      const minTs = TimeStamp.MIN;
      expect(minTs.equals(TimeStamp.MIN)).toBe(true);
      expect(minTs.equals(new TimeStamp(-Infinity))).toBe(true);
    });

    it("should handle NaN values", () => {
      const nanTs = new TimeStamp(NaN);
      expect(nanTs.equals(0)).toBe(true); // NaN is converted to zero
      expect(nanTs.equals(TimeStamp.ZERO)).toBe(true);
    });

    it("should handle negative values", () => {
      const negativeTs = new TimeStamp(-1000);
      expect(negativeTs.equals(-1000)).toBe(true);
      expect(negativeTs.equals(-1000n)).toBe(true);
      expect(negativeTs.equals(new TimeStamp(-1000))).toBe(true);
      expect(negativeTs.equals(1000)).toBe(false);
    });

    it("should handle large bigint values", () => {
      const largeValue = 9007199254740992n; // Larger than MAX_SAFE_INTEGER
      const ts = new TimeStamp(largeValue);
      expect(ts.equals(largeValue)).toBe(true);
      expect(ts.equals(largeValue + 1n)).toBe(false);
    });

    it("should handle mixed precision comparisons", () => {
      // TimeStamp created from milliseconds vs microseconds
      const msTs = new TimeStamp(TimeSpan.milliseconds(1));
      const usTs = new TimeStamp(TimeSpan.microseconds(1000));
      expect(msTs.equals(usTs)).toBe(true);

      const differentUsTs = new TimeStamp(TimeSpan.microseconds(999));
      expect(msTs.equals(differentUsTs)).toBe(false);
    });

    it("should maintain transitivity", () => {
      // If a.equals(b) and b.equals(c), then a.equals(c)
      const a = new TimeStamp(1000);
      const b = new TimeStamp(TimeSpan.nanoseconds(1000));
      const c = new TimeStamp(1000n);

      expect(a.equals(b)).toBe(true);
      expect(b.equals(c)).toBe(true);
      expect(a.equals(c)).toBe(true);
    });

    it("should maintain reflexivity", () => {
      // a.equals(a) should always be true
      const ts = new TimeStamp(TimeSpan.seconds(42));
      expect(ts.equals(ts)).toBe(true);
    });

    it("should maintain symmetry", () => {
      const ts1 = new TimeStamp(1000);
      const ts2 = new TimeStamp(1000);

      expect(ts1.equals(ts2)).toBe(true);
      expect(ts2.equals(ts1)).toBe(true);

      const ts3 = new TimeStamp(2000);
      expect(ts1.equals(ts3)).toBe(false);
      expect(ts3.equals(ts1)).toBe(false);
    });

    it("should handle comparison with complex TimeSpan arithmetic", () => {
      const ts = new TimeStamp(
        TimeSpan.hours(1).add(TimeSpan.minutes(30)).add(TimeSpan.seconds(45)),
      );
      const equivalentSpan = TimeSpan.seconds(5445); // 1h 30m 45s = 5445s
      expect(ts.equals(equivalentSpan)).toBe(true);
    });
  });

  describe("schema", () => {
    it("should parse bigint", () => {
      const ts = TimeStamp.z.parse(1000000000n);
      expect(ts).toBeInstanceOf(TimeStamp);
      expect(ts.valueOf()).toBe(1000000000n);
    });

    it("should parse Date object", () => {
      const date = new Date("2024-01-15T10:30:00.000Z");
      const ts = TimeStamp.z.parse(date);
      expect(ts).toBeInstanceOf(TimeStamp);
      expect(ts.valueOf()).toBe(BigInt(date.getTime()) * 1000000n);
    });

    it("should parse TimeSpan", () => {
      const span = new TimeSpan(5000000000n);
      const ts = TimeStamp.z.parse(span);
      expect(ts).toBeInstanceOf(TimeStamp);
      expect(ts.valueOf()).toBe(5000000000n);
    });

    it("should parse DateComponents array", () => {
      const ts = TimeStamp.z.parse([2024, 3, 15]);
      expect(ts).toBeInstanceOf(TimeStamp);
      const expected = new TimeStamp([2024, 3, 15]);
      expect(ts.valueOf()).toBe(expected.valueOf());
    });

    it("should parse DateComponents with missing elements", () => {
      const ts1 = TimeStamp.z.parse([2024]);
      expect(ts1).toBeInstanceOf(TimeStamp);
      expect(ts1.valueOf()).toBe(new TimeStamp([2024, 1, 1]).valueOf());

      const ts2 = TimeStamp.z.parse([2024, 6]);
      expect(ts2).toBeInstanceOf(TimeStamp);
      expect(ts2.valueOf()).toBe(new TimeStamp([2024, 6, 1]).valueOf());
    });

    it("should parse string representation of bigint", () => {
      const ts = TimeStamp.z.parse("123456789000");
      expect(ts).toBeInstanceOf(TimeStamp);
      expect(ts.valueOf()).toBe(123456789000n);
    });

    it("should parse number", () => {
      const ts = TimeStamp.z.parse(987654321);
      expect(ts).toBeInstanceOf(TimeStamp);
      expect(ts.valueOf()).toBe(987654321n);
    });

    it("should parse object with value property", () => {
      const ts = TimeStamp.z.parse({ value: 555555555n });
      expect(ts).toBeInstanceOf(TimeStamp);
      expect(ts.valueOf()).toBe(555555555n);
    });

    it("should pass through existing TimeStamp instance", () => {
      const original = new TimeStamp(777777777n);
      const ts = TimeStamp.z.parse(original);
      expect(ts).toBe(original);
      expect(ts.valueOf()).toBe(777777777n);
    });

    it("should handle edge cases", () => {
      const ts1 = TimeStamp.z.parse(0);
      expect(ts1.valueOf()).toBe(0n);

      const ts2 = TimeStamp.z.parse(Number.MAX_SAFE_INTEGER);
      expect(ts2.valueOf()).toBe(BigInt(Number.MAX_SAFE_INTEGER));
    });
  });

  test("span", () => {
    const ts = new TimeStamp(0);
    expect(ts.span(new TimeStamp(1000)).equals(TimeSpan.microseconds())).toBe(true);
  });

  test("range", () => {
    const ts = new TimeStamp(0);
    expect(
      ts.range(new TimeStamp(1000)).equals(new TimeRange(ts, TimeSpan.microseconds())),
    ).toBe(true);
  });

  test("spanRange", () => {
    const ts = new TimeStamp(0);
    expect(
      ts
        .spanRange(TimeSpan.microseconds())
        .equals(new TimeRange(ts, ts.add(TimeSpan.microseconds()))),
    ).toBe(true);
  });

  test("isZero", () => {
    const ts = new TimeStamp(0);
    expect(ts.isZero).toBe(true);
  });

  test("isMax", () => {
    expect(TimeStamp.MAX.isMax).toBe(true);
    expect(new TimeStamp(Infinity).isMax).toBe(true);
    expect(new TimeStamp(math.MAX_INT64 - 1n).isMax).toBe(false);
    expect(TimeStamp.ZERO.isMax).toBe(false);
  });

  test("after", () => {
    const ts = new TimeStamp(0);
    expect(ts.after(new TimeStamp(-1))).toBe(true);
    const ts2 = new TimeStamp(1);
    expect(ts2.after(new TimeStamp(1))).toBe(false);
  });

  test("before", () => {
    const ts = new TimeStamp(0);
    expect(ts.before(new TimeStamp(1))).toBe(true);
    const ts2 = new TimeStamp(1);
    expect(ts2.before(new TimeStamp(1))).toBe(false);
  });

  test("beforeEq", () => {
    const ts = new TimeStamp(0);
    expect(ts.beforeEq(new TimeStamp(1))).toBe(true);
    const ts2 = new TimeStamp(1);
    expect(ts2.beforeEq(new TimeStamp(1))).toBe(true);
    const ts3 = new TimeStamp(2);
    expect(ts3.beforeEq(new TimeStamp(1))).toBe(false);
  });

  test("afterEq", () => {
    const ts = new TimeStamp(0);
    expect(ts.afterEq(new TimeStamp(-1))).toBe(true);
    const ts2 = new TimeStamp(1);
    expect(ts2.afterEq(new TimeStamp(1))).toBe(true);
    const ts3 = new TimeStamp(0);
    expect(ts3.afterEq(new TimeStamp(1))).toBe(false);
  });

  test("add", () => {
    const ts = new TimeStamp(0);
    expect(
      ts.add(TimeSpan.microseconds()).equals(new TimeStamp(TimeSpan.microseconds(1))),
    ).toBe(true);
  });

  test("sub", () => {
    const ts = new TimeStamp(TimeSpan.microseconds());
    expect(ts.sub(TimeSpan.microseconds()).equals(new TimeStamp(0))).toBe(true);
  });

  describe("arithmetic operations", () => {
    test("add with TimeSpan", () => {
      const ts = new TimeStamp(1000);
      const result = ts.add(TimeSpan.microseconds(500));
      expect(result).toBeInstanceOf(TimeStamp);
      expect(result.valueOf()).toBe(501000n);
    });

    test("add with number", () => {
      const ts = new TimeStamp(1000);
      const result = ts.add(500);
      expect(result).toBeInstanceOf(TimeStamp);
      expect(result.valueOf()).toBe(1500n);
    });

    test("add with bigint", () => {
      const ts = new TimeStamp(1000n);
      const result = ts.add(500n);
      expect(result).toBeInstanceOf(TimeStamp);
      expect(result.valueOf()).toBe(1500n);
    });

    test("sub with TimeSpan", () => {
      const ts = new TimeStamp(1000);
      const result = ts.sub(TimeSpan.nanoseconds(300));
      expect(result).toBeInstanceOf(TimeStamp);
      expect(result.valueOf()).toBe(700n);
    });

    test("sub with number", () => {
      const ts = new TimeStamp(1000);
      const result = ts.sub(300);
      expect(result).toBeInstanceOf(TimeStamp);
      expect(result.valueOf()).toBe(700n);
    });

    test("sub with bigint", () => {
      const ts = new TimeStamp(1000n);
      const result = ts.sub(300n);
      expect(result).toBeInstanceOf(TimeStamp);
      expect(result.valueOf()).toBe(700n);
    });
  });

  describe("toString with formats", () => {
    const ts = new TimeStamp([2022, 12, 15], "UTC")
      .add(TimeSpan.hours(12))
      .add(TimeSpan.minutes(20))
      .add(TimeSpan.milliseconds(12));

    const FORMAT_TESTS: [TimestampFormat, string][] = [
      ["ISO", "2022-12-15T12:20:00.012Z"],
      ["ISODate", "2022-12-15"],
      ["time", "12:20:00"],
      ["preciseTime", "12:20:00.012"],
      ["date", "Dec 15"],
      ["preciseDate", "Dec 15 12:20:00.012"],
      ["dateTime", "Dec 15 12:20:00"],
    ];

    FORMAT_TESTS.forEach(([format, expected]) => {
      test(`should format timestamp as ${format}`, () => {
        expect(ts.toString(format, "UTC")).toEqual(expected);
      });
    });
  });

  describe("toString with now", () => {
    const ts = new TimeStamp("2025-12-09T10:00:00Z");
    const YEAR_TESTS: [TimestampFormat, string][] = [
      ["date", "Dec 9, 2025"],
      ["dateTime", "Dec 9, 2025 10:00:00"],
      ["preciseDate", "Dec 9, 2025 10:00:00.000"],
      ["time", "10:00:00"],
      ["preciseTime", "10:00:00.000"],
    ];

    YEAR_TESTS.forEach(([format, expected]) => {
      test(`should format a timestamp in another year as ${format}`, () => {
        expect(ts.toString(format, "UTC", new TimeStamp([2026, 1, 1]))).toEqual(
          expected,
        );
        expect(ts.toString(format, "UTC", new TimeStamp([2024, 12, 31]))).toEqual(
          expected,
        );
      });
    });

    test("should leave out the year of now", () => {
      expect(ts.toString("dateTime", "UTC", new TimeStamp([2025, 1, 1]))).toEqual(
        "Dec 9 10:00:00",
      );
    });
  });

  describe("toString on a host whose date differs from the UTC date", () => {
    let originalTZ: string | undefined;
    beforeEach(() => {
      originalTZ = process.env.TZ;
    });
    afterEach(() => {
      process.env.TZ = originalTZ;
    });

    test("west of UTC", () => {
      process.env.TZ = "America/Denver";
      const ts = new TimeStamp("2022-12-16T03:20:00Z");
      expect(ts.toString("date", "UTC")).toEqual("Dec 16");
      expect(ts.toString("dateTime", "UTC")).toEqual("Dec 16 03:20:00");
      expect(ts.toString("preciseDate", "UTC")).toEqual("Dec 16 03:20:00.000");
      expect(ts.toString("date", "local")).toEqual("Dec 15");
      expect(ts.toString("dateTime", "local")).toEqual("Dec 15 20:20:00");
    });

    test("east of UTC", () => {
      process.env.TZ = "Asia/Tokyo";
      const ts = new TimeStamp("2022-12-15T20:00:00Z");
      expect(ts.toString("date", "UTC")).toEqual("Dec 15");
      expect(ts.toString("dateTime", "UTC")).toEqual("Dec 15 20:00:00");
      expect(ts.toString("date", "local")).toEqual("Dec 16");
      expect(ts.toString("dateTime", "local")).toEqual("Dec 16 05:00:00");
    });

    test("should compare years in the time zone of the text", () => {
      process.env.TZ = "America/Denver";
      const ts = new TimeStamp("2026-01-01T03:00:00Z");
      const now = new TimeStamp("2026-06-01T00:00:00Z");
      expect(ts.toString("date", "UTC", now)).toEqual("Jan 1");
      expect(ts.toString("date", "local", now)).toEqual("Dec 31, 2025");
    });
  });

  describe("unit getters", () => {
    test("hour", () => {
      expect(TimeStamp.hours(1).add(TimeSpan.minutes(30)).hour).toEqual(1);
    });
    test("hours", () => {
      expect(TimeStamp.hours(1).add(TimeSpan.minutes(30)).hours).toEqual(1.5);
    });
    test("minute", () => {
      expect(TimeStamp.minutes(1).add(TimeStamp.seconds(20)).minute).toEqual(1);
    });
    test("minutes", () => {
      expect(TimeStamp.minutes(1).add(TimeStamp.seconds(30)).minutes).toEqual(1.5);
    });
    test("second", () => {
      expect(TimeStamp.seconds(1).add(TimeStamp.milliseconds(20)).second).toEqual(1);
    });
    test("seconds", () => {
      expect(TimeStamp.seconds(1).add(TimeStamp.milliseconds(500)).seconds).toEqual(
        1.5,
      );
    });
    test("millisecond", () => {
      expect(
        TimeStamp.milliseconds(1).add(TimeStamp.microseconds(20)).millisecond,
      ).toEqual(1);
    });
    test("milliseconds", () => {
      expect(
        TimeStamp.milliseconds(1).add(TimeStamp.microseconds(500)).milliseconds,
      ).toEqual(1.5);
    });
    test("microseconds", () => {
      expect(
        TimeStamp.microseconds(500).add(TimeSpan.nanoseconds(20)).microseconds,
      ).toEqual(500.02);
    });
    test("nanoseconds", () => {
      expect(
        TimeStamp.microseconds(1).add(TimeSpan.nanoseconds(30)).nanoseconds,
      ).toEqual(1030);
    });
    test("year", () => {
      expect(new TimeStamp([2022, 12, 15]).year).toEqual(2022);
    });
    test("month", () => {
      expect(new TimeStamp([2022, 12, 15]).month).toEqual(11);
    });
    test("day", () => {
      expect(new TimeStamp([2022, 12, 15], "UTC").day).toEqual(15);
    });
  });

  describe("unit setters", () => {
    test("setYear", () => {
      const ts = new TimeStamp([2022, 12, 15]);
      const updated = ts.setYear(2023);
      expect(updated.year).toEqual(2023);
      expect(updated.month).toEqual(ts.month); // Other components should remain unchanged
      expect(updated.day).toEqual(ts.day);
    });

    test("setMonth", () => {
      const ts = new TimeStamp([2022, 12, 15]);
      const updated = ts.setMonth(5); // June (0-indexed)
      expect(updated.month).toEqual(5);
      expect(updated.year).toEqual(ts.year); // Other components should remain unchanged
      expect(updated.day).toEqual(ts.day);
    });

    test("setDay", () => {
      const ts = new TimeStamp([2022, 12, 15]);
      const updated = ts.setDay(20);
      expect(updated.day).toEqual(20);
      expect(updated.year).toEqual(ts.year);
      expect(updated.month).toEqual(ts.month);
    });

    test("setHour", () => {
      const ts = new TimeStamp([2022, 12, 15]).add(TimeSpan.hours(10));
      const updated = ts.setHour(15);
      expect(updated.hour).toEqual(15);
      expect(updated.year).toEqual(ts.year);
      expect(updated.month).toEqual(ts.month);
      expect(updated.day).toEqual(ts.day);
    });

    test("setMinute", () => {
      const ts = new TimeStamp([2022, 12, 15])
        .add(TimeSpan.hours(10))
        .add(TimeSpan.minutes(30));
      const updated = ts.setMinute(45);
      expect(updated.minute).toEqual(45);
      expect(updated.hour).toEqual(ts.hour);
      expect(updated.year).toEqual(ts.year);
      expect(updated.month).toEqual(ts.month);
      expect(updated.day).toEqual(ts.day);
    });

    test("setSecond", () => {
      const ts = new TimeStamp([2022, 12, 15])
        .add(TimeSpan.hours(10))
        .add(TimeSpan.minutes(30))
        .add(TimeSpan.seconds(20));
      const updated = ts.setSecond(45);
      expect(updated.second).toEqual(45);
      expect(updated.minute).toEqual(ts.minute); // Other components should remain unchanged
      expect(updated.hour).toEqual(ts.hour);
      expect(updated.year).toEqual(ts.year);
      expect(updated.month).toEqual(ts.month);
      expect(updated.day).toEqual(ts.day);
    });

    test("setMillisecond", () => {
      const ts = new TimeStamp([2022, 12, 15])
        .add(TimeSpan.hours(10))
        .add(TimeSpan.minutes(30))
        .add(TimeSpan.seconds(20))
        .add(TimeSpan.milliseconds(100));
      const updated = ts.setMillisecond(500);
      expect(updated.millisecond).toEqual(500);
      expect(updated.second).toEqual(ts.second); // Other components should remain unchanged
      expect(updated.minute).toEqual(ts.minute);
      expect(updated.hour).toEqual(ts.hour);
      expect(updated.year).toEqual(ts.year);
      expect(updated.month).toEqual(ts.month);
      expect(updated.day).toEqual(ts.day);
    });

    test("localHour", () => {
      const ts = new TimeStamp([2022, 12, 15]).add(TimeSpan.hours(10));
      const localHour = ts.localHour;
      const expectedLocalHour = ts.date().getHours();
      expect(localHour).toEqual(expectedLocalHour);
      const utcHour = ts.hour;
      const tzOffsetHours = new Date().getTimezoneOffset() / 60;
      if (tzOffsetHours !== 0) expect(localHour).not.toEqual(utcHour);
    });

    test("setLocalHour", () => {
      const ts = new TimeStamp([2022, 12, 15])
        .add(TimeSpan.hours(10))
        .add(TimeSpan.minutes(30))
        .add(TimeSpan.seconds(20));
      const targetLocalHour = 15;
      const updated = ts.setLocalHour(targetLocalHour);
      expect(updated.localHour).toEqual(targetLocalHour);
      expect(updated.date().getMinutes()).toEqual(ts.date().getMinutes());
      expect(updated.date().getSeconds()).toEqual(ts.date().getSeconds());
      expect(updated.year).toEqual(ts.year);
      expect(updated.month).toEqual(ts.month);
      expect(updated.day).toEqual(ts.day);
    });

    test("setLocalHour edge cases", () => {
      const ts1 = new TimeStamp([2022, 12, 15]).add(TimeSpan.hours(12));
      const midnight = ts1.setLocalHour(0);
      expect(midnight.localHour).toEqual(0);

      const ts2 = new TimeStamp([2022, 12, 15]).add(TimeSpan.hours(12));
      const elevenPM = ts2.setLocalHour(23);
      expect(elevenPM.localHour).toEqual(23);
    });

    test("localHour and setLocalHour round trip", () => {
      const ts = new TimeStamp([2022, 12, 15])
        .add(TimeSpan.hours(10))
        .add(TimeSpan.minutes(30));

      const originalLocalHour = ts.localHour;
      const roundTrip = ts.setLocalHour(originalLocalHour);

      // The timestamp should remain effectively the same
      expect(roundTrip.localHour).toEqual(originalLocalHour);
      expect(roundTrip.date().getMinutes()).toEqual(ts.date().getMinutes());
      expect(roundTrip.date().getSeconds()).toEqual(ts.date().getSeconds());

      // The valueOf() might differ slightly due to milliseconds precision
      // but should be within 1 second
      const diff = Math.abs(Number(roundTrip.valueOf() - ts.valueOf()));
      expect(diff).toBeLessThan(1000000000); // Less than 1 second in nanoseconds
    });

    describe("timezone sensitive", () => {
      let originalTZ: string | undefined;
      beforeEach(() => {
        originalTZ = process.env.TZ;
        process.env.TZ = "Pacific/Auckland";
      });
      afterEach(() => {
        process.env.TZ = originalTZ;
      });

      test("DateComponents construct midnight UTC east of UTC", () => {
        const ts = new TimeStamp([2021, 1, 1]);
        expect(ts.valueOf()).toEqual(BigInt(Date.UTC(2021, 0, 1)) * 1_000_000n);
        expect(ts.toString("ISODate")).toEqual("2021-01-01");
      });

      test("localYear", () => {
        // 2022-12-31T23:00:00Z -> Auckland (UTC+13): 2023-01-01T12:00:00
        const ts = new TimeStamp(Date.UTC(2022, 11, 31, 23, 0, 0, 0) * 1e6);
        expect(ts.year).toEqual(2022);
        expect(ts.localYear).toEqual(2023);
      });

      test("setLocalYear", () => {
        const ts = new TimeStamp(Date.UTC(2022, 5, 15, 10, 30, 20, 0) * 1e6);
        const updated = ts.setLocalYear(2025);
        expect(updated.localYear).toEqual(2025);
        expect(updated.localMonth).toEqual(ts.localMonth);
        expect(updated.localDay).toEqual(ts.localDay);
        expect(updated.localHour).toEqual(ts.localHour);
      });

      test("localMonth", () => {
        // 2022-06-30T23:00:00Z -> Auckland (UTC+12): 2022-07-01T11:00:00
        const ts = new TimeStamp(Date.UTC(2022, 5, 30, 23, 0, 0, 0) * 1e6);
        expect(ts.month).toEqual(5); // June (0-indexed)
        expect(ts.localMonth).toEqual(6); // July (0-indexed)
      });

      test("setLocalMonth", () => {
        const ts = new TimeStamp(Date.UTC(2022, 5, 15, 10, 30, 0, 0) * 1e6);
        const updated = ts.setLocalMonth(11);
        expect(updated.localMonth).toEqual(11);
        expect(updated.localDay).toEqual(ts.localDay);
        expect(updated.localHour).toEqual(ts.localHour);
      });

      test("localDay", () => {
        // 2022-06-15T23:00:00Z -> Auckland (UTC+12): 2022-06-16T11:00:00
        const ts = new TimeStamp(Date.UTC(2022, 5, 15, 23, 0, 0, 0) * 1e6);
        expect(ts.day).toEqual(15);
        expect(ts.localDay).toEqual(16);
      });

      test("setLocalDay", () => {
        const ts = new TimeStamp(Date.UTC(2022, 5, 15, 10, 30, 0, 0) * 1e6);
        const updated = ts.setLocalDay(25);
        expect(updated.localDay).toEqual(25);
        expect(updated.localMonth).toEqual(ts.localMonth);
        expect(updated.localHour).toEqual(ts.localHour);
      });

      test("localMinute", () => {
        const ts = new TimeStamp(Date.UTC(2022, 5, 15, 10, 30, 0, 0) * 1e6);
        expect(ts.localMinute).toEqual(ts.date().getMinutes());
      });

      test("setLocalMinute", () => {
        const ts = new TimeStamp(Date.UTC(2022, 5, 15, 10, 0, 0, 0) * 1e6);
        const updated = ts.setLocalMinute(45);
        expect(updated.localMinute).toEqual(45);
        expect(updated.localHour).toEqual(ts.localHour);
        expect(updated.localSecond).toEqual(ts.localSecond);
      });

      test("localSecond", () => {
        const ts = new TimeStamp(Date.UTC(2022, 5, 15, 10, 0, 42, 0) * 1e6);
        expect(ts.localSecond).toEqual(ts.date().getSeconds());
      });

      test("setLocalSecond", () => {
        const ts = new TimeStamp(Date.UTC(2022, 5, 15, 10, 0, 0, 0) * 1e6);
        const updated = ts.setLocalSecond(30);
        expect(updated.localSecond).toEqual(30);
        expect(updated.localMinute).toEqual(ts.localMinute);
        expect(updated.localHour).toEqual(ts.localHour);
      });

      test("localMillisecond", () => {
        const ts = new TimeStamp(Date.UTC(2022, 5, 15, 10, 0, 0, 500) * 1e6);
        expect(ts.localMillisecond).toEqual(ts.date().getMilliseconds());
      });

      test("setLocalMillisecond", () => {
        const ts = new TimeStamp(Date.UTC(2022, 5, 15, 10, 0, 0, 0) * 1e6);
        const updated = ts.setLocalMillisecond(750);
        expect(updated.localMillisecond).toEqual(750);
        expect(updated.localSecond).toEqual(ts.localSecond);
        expect(updated.localHour).toEqual(ts.localHour);
      });

      test("local getters and setters round trip", () => {
        const ts = new TimeStamp(Date.UTC(2022, 5, 15, 10, 30, 20, 500) * 1e6);
        const roundTrip = ts
          .setLocalYear(ts.localYear)
          .setLocalMonth(ts.localMonth)
          .setLocalDay(ts.localDay)
          .setLocalHour(ts.localHour)
          .setLocalMinute(ts.localMinute)
          .setLocalSecond(ts.localSecond)
          .setLocalMillisecond(ts.localMillisecond);

        expect(roundTrip.localYear).toEqual(ts.localYear);
        expect(roundTrip.localMonth).toEqual(ts.localMonth);
        expect(roundTrip.localDay).toEqual(ts.localDay);
        expect(roundTrip.localHour).toEqual(ts.localHour);
        expect(roundTrip.localMinute).toEqual(ts.localMinute);
        expect(roundTrip.localSecond).toEqual(ts.localSecond);
        expect(roundTrip.localMillisecond).toEqual(ts.localMillisecond);
      });
    });
  });

  describe("parse", () => {
    it("should parse a date as midnight in the given time zone", () => {
      expect(TimeStamp.parse("2026-08-23")?.equals(new TimeStamp([2026, 8, 23]))).toBe(
        true,
      );
      expect(
        TimeStamp.parse("2026-08-23", "local")?.equals(
          new TimeStamp(new Date(2026, 7, 23)),
        ),
      ).toBe(true);
    });

    it("should parse a date-time with a space or a T", () => {
      const expected = new TimeStamp(new Date(2026, 7, 23, 14, 5, 32));
      expect(TimeStamp.parse("2026-08-23 14:05:32", "local")?.equals(expected)).toBe(
        true,
      );
      expect(TimeStamp.parse("2026-08-23T14:05:32", "local")?.equals(expected)).toBe(
        true,
      );
      expect(
        TimeStamp.parse("2026-08-23 14:05")?.equals(
          new TimeStamp(new Date(Date.UTC(2026, 7, 23, 14, 5))),
        ),
      ).toBe(true);
    });

    it("should keep a fraction down to the nanosecond, grouped or not", () => {
      const expected = new TimeStamp(new Date(Date.UTC(2026, 7, 23, 14, 5, 0, 250)))
        .add(TimeSpan.microseconds(137))
        .add(TimeSpan.nanoseconds(4));
      expect(TimeStamp.parse("2026-08-23 14:05:00.250137004")?.equals(expected)).toBe(
        true,
      );
      expect(TimeStamp.parse("2026-08-23 14:05:00.250 137 004")?.equals(expected)).toBe(
        true,
      );
    });

    it("should read a twelve-hour time", () => {
      const expected = new TimeStamp(new Date(Date.UTC(2026, 7, 23, 14, 5)));
      expect(TimeStamp.parse("2026-08-23 2:05 pm")?.equals(expected)).toBe(true);
      expect(
        TimeStamp.parse("2026-08-23 12:05 am")?.equals(
          new TimeStamp(new Date(Date.UTC(2026, 7, 23, 0, 5))),
        ),
      ).toBe(true);
    });

    it("should parse an ISO string with a zone whatever the time zone", () => {
      const expected = new TimeStamp(new Date(Date.UTC(2026, 7, 23, 14, 5, 0, 250)));
      expect(
        TimeStamp.parse("2026-08-23T14:05:00.250Z", "local")?.equals(expected),
      ).toBe(true);
      expect(TimeStamp.parse("2026-08-23T16:05:00.250+02:00")?.equals(expected)).toBe(
        true,
      );
    });

    it("should parse a date-time with a space and a zone", () => {
      const expected = new TimeStamp(new Date(Date.UTC(2026, 7, 23, 14, 5)));
      expect(TimeStamp.parse("2026-08-23 14:05:00Z")?.equals(expected)).toBe(true);
      expect(TimeStamp.parse("2026-08-23 16:05:00+02:00")?.equals(expected)).toBe(true);
      expect(new TimeStamp("2026-08-23 14:05:00Z").equals(expected)).toBe(true);
    });

    it("should return null for text that is not an instant", () => {
      const invalid = [
        "",
        "soon",
        "14:05",
        "2026-02-31",
        "2026-02-29 10:00",
        "2026-13-01",
        "2026-08-23 24:00",
        "2026-08-23 14:60",
        "2026-08-23 14:05:60",
        "2026-08-23 13:00 pm",
      ];
      for (const text of invalid) expect(TimeStamp.parse(text), text).toBeNull();
    });

    it("should return null for a day that does not exist in text with a zone", () => {
      const invalid = [
        "2026-02-29T00:00:00Z",
        "2026-02-31T12:00:00+02:00",
        "2026-04-31 10:00Z",
      ];
      for (const text of invalid) expect(TimeStamp.parse(text), text).toBeNull();
    });

    describe("in a time zone with daylight saving time", () => {
      let originalTZ: string | undefined;
      beforeEach(() => {
        originalTZ = process.env.TZ;
        process.env.TZ = "America/New_York";
      });
      afterEach(() => {
        process.env.TZ = originalTZ;
      });

      it("should return null for a local time skipped by the clock change", () => {
        expect(TimeStamp.parse("2026-03-08 02:30", "local")).toBeNull();
      });

      it("should parse a local time next to the clock change", () => {
        const expected = new TimeStamp(new Date(Date.UTC(2026, 2, 8, 7, 30)));
        expect(TimeStamp.parse("2026-03-08 03:30", "local")?.equals(expected)).toBe(
          true,
        );
      });

      it("should parse a date whose midnight is skipped by the clock change", () => {
        process.env.TZ = "America/Santiago";
        const expected = new TimeStamp(new Date(Date.UTC(2026, 8, 6, 4)));
        expect(TimeStamp.parse("2026-09-06", "local")?.equals(expected)).toBe(true);
      });
    });
  });

  describe("toPreciseString", () => {
    const base = new TimeStamp(new Date(Date.UTC(2026, 7, 23, 14, 5, 0)));

    it("should drop trailing zero groups of the fraction", () => {
      expect(base.toPreciseString()).toBe("2026-08-23 14:05:00");
      expect(base.add(TimeSpan.milliseconds(250)).toPreciseString()).toBe(
        "2026-08-23 14:05:00.250",
      );
      expect(base.add(TimeSpan.nanoseconds(4)).toPreciseString()).toBe(
        "2026-08-23 14:05:00.000 000 004",
      );
    });

    it("should format in local time", () => {
      const local = new TimeStamp(new Date(2026, 7, 23, 14, 5, 0));
      expect(local.toPreciseString("local")).toBe("2026-08-23 14:05:00");
    });

    it("should round trip through parse", () => {
      const ts = base.add(TimeSpan.microseconds(250137)).add(TimeSpan.nanoseconds(4));
      expect(TimeStamp.parse(ts.toPreciseString())?.equals(ts)).toBe(true);
      expect(TimeStamp.parse(ts.toPreciseString("local"), "local")?.equals(ts)).toBe(
        true,
      );
    });
  });

  describe("isSameDay", () => {
    it("should compare calendar days in the given time zone", () => {
      const morning = new TimeStamp(new Date(2026, 7, 23, 0, 30));
      const night = new TimeStamp(new Date(2026, 7, 23, 23, 30));
      const next = new TimeStamp(new Date(2026, 7, 24, 0, 30));
      expect(morning.isSameDay(night, "local")).toBe(true);
      expect(night.isSameDay(next, "local")).toBe(false);
      const utcNight = new TimeStamp(new Date(Date.UTC(2026, 7, 23, 23, 30)));
      const utcNext = new TimeStamp(new Date(Date.UTC(2026, 7, 24, 0, 30)));
      expect(utcNight.isSameDay(utcNext)).toBe(false);
      expect(utcNight.isSameDay(utcNight.sub(TimeSpan.HOUR))).toBe(true);
    });
  });

  describe("setters and sub-millisecond digits", () => {
    it("should keep the digits below a millisecond", () => {
      const ts = new TimeStamp(new Date(2026, 0, 31, 14, 5, 0, 250)).add(
        TimeSpan.microseconds(137),
      );
      const sub = TimeSpan.microseconds(137);
      expect(ts.setLocalMonth(5).remainder(TimeSpan.MILLISECOND).equals(sub)).toBe(
        true,
      );
      expect(ts.setYear(2030).remainder(TimeSpan.MILLISECOND).equals(sub)).toBe(true);
      expect(ts.setMillisecond(1).remainder(TimeSpan.MILLISECOND).equals(sub)).toBe(
        true,
      );
    });
  });

  describe("remainder", () => {
    test("day", () => {
      const expectedRemainder = TimeStamp.hours(12)
        .add(TimeSpan.minutes(20))
        .add(TimeSpan.milliseconds(12));
      const ts = new TimeStamp([2022, 12, 15])
        .add(TimeStamp.hours(12))
        .add(TimeSpan.minutes(20))
        .add(TimeSpan.milliseconds(12));
      const remainder = ts.remainder(TimeSpan.DAY);
      expect(
        remainder.equals(expectedRemainder),
        `expected ${new TimeSpan(expectedRemainder).toString()} got ${new TimeSpan(
          remainder,
        ).toString()}`,
      ).toBe(true);
    });
    test("second", () => {
      const expectedRemainder = TimeSpan.milliseconds(12);
      const ts = new TimeStamp([2022, 12, 15])
        .add(TimeStamp.hours(12))
        .add(TimeSpan.minutes(20))
        .add(TimeSpan.milliseconds(12));
      const remainder = ts.remainder(TimeSpan.seconds());
      expect(remainder.equals(expectedRemainder)).toBe(true);
    });
  });

  describe("sort", () => {
    interface Spec {
      a: TimeStamp;
      b: TimeStamp;
      expected: number;
    }
    const TESTS: Spec[] = [
      {
        a: TimeStamp.seconds(3),
        b: TimeStamp.seconds(2),
        expected: TimeSpan.seconds(1).nanoseconds,
      },
      {
        a: TimeStamp.seconds(2),
        b: TimeStamp.seconds(3),
        expected: TimeSpan.seconds(-1).nanoseconds,
      },
      { a: TimeStamp.seconds(2), b: TimeStamp.seconds(2), expected: 0 },
    ];
    TESTS.forEach(({ a, b, expected }) => {
      test(`TimeStamp.sort(${a.toString()}, ${b.toString()}) = ${expected}`, () => {
        expect(TimeStamp.sort(a, b)).toEqual(expected);
      });
    });
  });

  describe("formatBySpan", () => {
    test("should return 'date' for spans >= 30 days", () => {
      const ts = new TimeStamp([2022, 12, 15], "UTC");
      const span = TimeSpan.days(30);
      expect(ts.formatBySpan(span)).toBe("date");
    });

    test("should return 'dateTime' for spans >= 1 day", () => {
      const ts = new TimeStamp([2022, 12, 15], "UTC");
      const span = TimeSpan.days(1);
      expect(ts.formatBySpan(span)).toBe("dateTime");
    });

    test("should return 'time' for spans >= 1 hour", () => {
      const ts = new TimeStamp([2022, 12, 15], "UTC");
      const span = TimeSpan.hours(1);
      expect(ts.formatBySpan(span)).toBe("time");
    });

    test("should return 'preciseTime' for spans >= 1 second", () => {
      const ts = new TimeStamp([2022, 12, 15], "UTC");
      const span = TimeSpan.seconds(1);
      expect(ts.formatBySpan(span)).toBe("preciseTime");
    });

    test("should return 'preciseTime' for spans < 1 second", () => {
      const ts = new TimeStamp([2022, 12, 15], "UTC");
      const span = TimeSpan.milliseconds(500);
      expect(ts.formatBySpan(span)).toBe("preciseTime");
    });

    test("should work with very small spans", () => {
      const ts = new TimeStamp([2022, 12, 15], "UTC");
      const span = TimeSpan.microseconds(100);
      expect(ts.formatBySpan(span)).toBe("preciseTime");
    });
  });

  describe("hash", () => {
    it("returns the bigint nanosecond value as a string", () => {
      expect(new TimeStamp(1234567890n).hash()).toBe("1234567890");
    });

    it("is stable across instances representing the same value", () => {
      expect(new TimeStamp(42n).hash()).toBe(new TimeStamp(42n).hash());
    });

    it("differs across distinct values", () => {
      expect(new TimeStamp(1n).hash()).not.toBe(new TimeStamp(2n).hash());
    });

    it("satisfies primitive.isHashable", () => {
      expect(primitive.isHashable(new TimeStamp(0n))).toBe(true);
    });
  });
});

describe("TimeSpan", () => {
  test("construct from static", () => {
    expect(TimeSpan.nanoseconds(1).equals(1)).toBe(true);
    expect(TimeSpan.microseconds(1).equals(1000)).toBe(true);
    expect(TimeSpan.milliseconds(1).equals(1000000)).toBe(true);
    expect(TimeSpan.seconds(1).equals(1e9)).toBe(true);
    expect(TimeSpan.minutes(1).equals(6e10)).toBe(true);
    expect(TimeSpan.hours(1).equals(36e11)).toBe(true);
  });

  test("construct from CrudeValueExtension", () => {
    const ts = new TimeSpan({ value: 1000n });
    expect(ts.equals(1000)).toBe(true);
  });

  test("construct from a Rate gives its period", () => {
    expect(new TimeSpan(new Rate(2)).equals(TimeSpan.milliseconds(500))).toBe(true);
  });

  describe("fromMilliseconds", () => {
    it("should interpret a pure number or bigint as milliseconds", () => {
      const ts = TimeSpan.fromMilliseconds(1000);
      expect(ts.equals(TimeSpan.seconds())).toBe(true);
    });
    it("should interpret a TimeSpan as a normal TimeSpan", () => {
      const ts = TimeSpan.fromMilliseconds(TimeSpan.milliseconds(30));
      expect(ts.equals(TimeSpan.milliseconds(30))).toBe(true);
    });
  });

  test("seconds", () => {
    expect(TimeSpan.seconds(1).seconds).toEqual(1);
  });

  test("isZero", () => {
    expect(TimeSpan.ZERO.isZero).toBe(true);
    expect(TimeSpan.seconds(1).isZero).toBe(false);
  });

  test("add", () => {
    expect(TimeSpan.seconds(1).add(TimeSpan.SECOND).equals(2e9)).toBe(true);
  });

  test("sub", () => {
    expect(TimeSpan.seconds(1).sub(TimeSpan.SECOND).isZero).toBe(true);
  });

  describe("arithmetic operations", () => {
    test("add with TimeSpan", () => {
      const ts1 = new TimeSpan(1000);
      const ts2 = new TimeSpan(500);
      const result = ts1.add(ts2);
      expect(result).toBeInstanceOf(TimeSpan);
      expect(result.valueOf()).toBe(1500n);
    });

    test("add with number", () => {
      const ts = new TimeSpan(1000);
      const result = ts.add(500);
      expect(result).toBeInstanceOf(TimeSpan);
      expect(result.valueOf()).toBe(1500n);
    });

    test("add with bigint", () => {
      const ts = new TimeSpan(1000n);
      const result = ts.add(500n);
      expect(result).toBeInstanceOf(TimeSpan);
      expect(result.valueOf()).toBe(1500n);
    });

    test("sub with TimeSpan", () => {
      const ts1 = new TimeSpan(1000);
      const ts2 = new TimeSpan(300);
      const result = ts1.sub(ts2);
      expect(result).toBeInstanceOf(TimeSpan);
      expect(result.valueOf()).toBe(700n);
    });

    test("sub with number", () => {
      const ts = new TimeSpan(1000);
      const result = ts.sub(300);
      expect(result).toBeInstanceOf(TimeSpan);
      expect(result.valueOf()).toBe(700n);
    });

    test("sub with bigint", () => {
      const ts = new TimeSpan(1000n);
      const result = ts.sub(300n);
      expect(result).toBeInstanceOf(TimeSpan);
      expect(result.valueOf()).toBe(700n);
    });

    test("abs of positive value", () => {
      const ts = new TimeSpan(1000);
      expect(ts.abs().valueOf()).toBe(1000n);
    });

    test("abs of negative value", () => {
      const ts = new TimeSpan(-500);
      expect(ts.abs().valueOf()).toBe(500n);
    });

    test("abs of zero", () => {
      expect(TimeSpan.ZERO.abs().valueOf()).toBe(0n);
    });

    test("abs returns TimeSpan instance", () => {
      const ts = new TimeSpan(-1000);
      expect(ts.abs()).toBeInstanceOf(TimeSpan);
    });

    test("mult", () => {
      const ts = new TimeSpan(1000);
      const result = ts.mult(2);
      expect(result).toBeInstanceOf(TimeSpan);
      expect(result.valueOf()).toBe(2000n);
    });

    test("mult with decimal", () => {
      const ts = new TimeSpan(1000);
      const result = ts.mult(0.5);
      expect(result).toBeInstanceOf(TimeSpan);
      expect(result.valueOf()).toBe(500n);
    });

    test("mult with negative", () => {
      const ts = new TimeSpan(1000);
      const result = ts.mult(-2);
      expect(result).toBeInstanceOf(TimeSpan);
      expect(result.valueOf()).toBe(-2000n);
    });

    test("div", () => {
      const ts = new TimeSpan(1000);
      const result = ts.div(2);
      expect(result).toBeInstanceOf(TimeSpan);
      expect(result.valueOf()).toBe(500n);
    });

    test("div with decimal", () => {
      const ts = new TimeSpan(1000);
      const result = ts.div(0.5);
      expect(result).toBeInstanceOf(TimeSpan);
      expect(result.valueOf()).toBe(2000n);
    });

    test("div resulting in fractional nanoseconds truncates", () => {
      const ts = new TimeSpan(1001);
      const result = ts.div(2);
      expect(result).toBeInstanceOf(TimeSpan);
      expect(result.valueOf()).toBe(500n); // 1001/2 = 500.5, truncated to 500
    });
  });

  const TRUNCATE_TESTS: Array<[TimeSpan, TimeSpan, TimeSpan]> = [
    [TimeSpan.days(1).add(TimeSpan.nanoseconds(50)), TimeSpan.DAY, TimeSpan.days(1)],
    [TimeSpan.hours(1).add(TimeSpan.minutes(30)), TimeSpan.HOUR, TimeSpan.hours(1)],
    [
      TimeSpan.days(200).add(TimeSpan.nanoseconds(999)),
      TimeSpan.NANOSECOND,
      TimeSpan.days(200).add(TimeSpan.nanoseconds(999)),
    ],
    [
      TimeSpan.days(200).add(TimeSpan.nanoseconds(999)),
      TimeSpan.MICROSECOND,
      TimeSpan.days(200),
    ],
    [TimeSpan.days(-1).sub(TimeSpan.hours(1)), TimeSpan.DAY, TimeSpan.days(-1)],
  ];

  test("truncate", () => {
    TRUNCATE_TESTS.forEach(([ts, unit, expected]) => {
      expect(
        ts.truncate(unit).equals(expected),
        `expected ${expected.toString()} got ${ts.truncate(unit).toString()}`,
      ).toBe(true);
    });
  });

  const REMAINDER_TESTS: Array<[TimeSpan, TimeSpan, TimeSpan]> = [
    [
      TimeSpan.days(1).add(TimeSpan.nanoseconds(50)),
      TimeSpan.DAY,
      TimeSpan.nanoseconds(50),
    ],
    [TimeSpan.hours(1).add(TimeSpan.minutes(30)), TimeSpan.HOUR, TimeSpan.minutes(30)],
  ];

  test("remainder", () => {
    REMAINDER_TESTS.forEach(([ts, unit, expected]) => {
      expect(ts.remainder(unit).equals(expected)).toBe(true);
    });
  });

  const TO_STRING_TESTS: Array<[TimeSpan, string]> = [
    [TimeSpan.ZERO, "0s"],
    [TimeSpan.nanoseconds(1), "1ns"],
    [TimeSpan.microseconds(1), "1μs"],
    [TimeSpan.milliseconds(1), "1ms"],
    [TimeSpan.seconds(1), "1s"],
    [TimeSpan.minutes(1), "1min"],
    [TimeSpan.hours(1), "1h"],
    [TimeSpan.days(1), "1d"],
    [
      TimeSpan.milliseconds(1)
        .add(TimeSpan.microseconds(500))
        .add(TimeSpan.nanoseconds(50)),
      "1ms 500μs 50ns",
    ],
    [TimeSpan.seconds(1).add(TimeSpan.microseconds(500)), "1s 500μs"],
    [TimeSpan.days(200).add(TimeSpan.nanoseconds(999)), "200d 999ns"],
  ];

  test("toString", () => {
    TO_STRING_TESTS.forEach(([ts, expected]) => {
      expect(ts.toString()).toEqual(expected);
    });
  });

  describe("toString with semantic format", () => {
    const TESTS: [TimeSpan, string][] = [
      [TimeSpan.ZERO, "0s"],
      [TimeSpan.nanoseconds(50), "< 1s"],
      [TimeSpan.microseconds(50), "< 1s"],
      [TimeSpan.milliseconds(50), "< 1s"],
      [TimeSpan.milliseconds(999), "< 1s"],

      [TimeSpan.seconds(1), "1s"],
      [TimeSpan.seconds(30), "30s"],
      [TimeSpan.seconds(59), "59s"],

      // Minutes with seconds (< 5 minutes)
      [TimeSpan.seconds(60), "1min"],
      [TimeSpan.seconds(90), "1min 30s"],
      [TimeSpan.seconds(119), "1min 59s"],
      [TimeSpan.seconds(120), "2min"],
      [TimeSpan.seconds(150), "2min 30s"],
      [TimeSpan.seconds(240), "4min"],
      [TimeSpan.seconds(270), "4min 30s"],

      // Minutes without seconds (>= 5 minutes)
      [TimeSpan.seconds(300), "5min"],
      [TimeSpan.seconds(330), "5min"], // seconds dropped
      [TimeSpan.minutes(30), "30min"],
      [TimeSpan.minutes(59), "59min"],

      // Hours with minutes (< 3 hours)
      [TimeSpan.minutes(60), "1h"],
      [TimeSpan.minutes(90), "1h 30min"],
      [TimeSpan.minutes(119), "1h 59min"],
      [TimeSpan.minutes(120), "2h"],
      [TimeSpan.minutes(150), "2h 30min"],
      [TimeSpan.minutes(179), "2h 59min"],

      // Hours without minutes (>= 3 hours)
      [TimeSpan.minutes(180), "3h"],
      [TimeSpan.minutes(195), "3h"], // minutes dropped
      [TimeSpan.hours(12), "12h"],
      [TimeSpan.hours(23), "23h"],

      // Days with hours (< 2 days)
      [TimeSpan.hours(24), "1d"],
      [TimeSpan.hours(25), "1d 1h"],
      [TimeSpan.hours(36), "1d 12h"],
      [TimeSpan.hours(47), "1d 23h"],

      // Days without hours (>= 2 days)
      [TimeSpan.hours(48), "2d"],
      [TimeSpan.hours(50), "2d"], // hours dropped
      [TimeSpan.days(3), "3d"],
      [TimeSpan.days(6), "6d"],

      // Days past a week stay in days.
      [TimeSpan.days(7), "7d"],
      [TimeSpan.days(8), "8d"],
      [TimeSpan.days(14), "14d"],
      [TimeSpan.days(30), "30d"],
      [TimeSpan.days(365), "365d"],
      [TimeSpan.days(750), "750d"],

      [TimeSpan.seconds(3661), "1h 1min"],
      [TimeSpan.minutes(1441), "1d"], // 24h 1m, but minutes are dropped at day level
      [TimeSpan.minutes(1500), "1d 1h"], // 25h exactly
      [TimeSpan.hours(169), "7d"],

      [TimeSpan.seconds(-30), "-30s"],
      [TimeSpan.minutes(-90), "-1h 30min"],
      [TimeSpan.hours(-25), "-1d 1h"],
      [TimeSpan.days(-8), "-8d"],
      [TimeSpan.days(-400), "-400d"],
    ];

    TESTS.forEach(([ts, expected]) => {
      test(`${ts.valueOf()} => ${expected}`, () => {
        expect(ts.toString("semantic")).toEqual(expected);
      });
    });
  });

  describe("toString with format", () => {
    test("toString with semantic format", () => {
      const ts = TimeSpan.hours(25);
      expect(ts.toString("semantic")).toEqual("1d 1h");
    });

    test("toString with default format", () => {
      const ts = TimeSpan.hours(25);
      expect(ts.toString()).toEqual("1d 1h");
    });

    test("toString with full format", () => {
      const ts = TimeSpan.hours(25).add(TimeSpan.minutes(30)).add(TimeSpan.seconds(15));
      expect(ts.toString("full")).toEqual("1d 1h 30min 15s");
    });
  });

  describe("parse", () => {
    it("should parse unit runs", () => {
      const cases: [string, TimeSpan][] = [
        ["30s", TimeSpan.seconds(30)],
        ["2h 30m", TimeSpan.minutes(150)],
        ["2h30m", TimeSpan.minutes(150)],
        ["1.5h", TimeSpan.minutes(90)],
        ["90min", TimeSpan.minutes(90)],
        ["500ms", TimeSpan.milliseconds(500)],
        ["250us", TimeSpan.microseconds(250)],
        ["250µs", TimeSpan.microseconds(250)],
        ["10ns", TimeSpan.nanoseconds(10)],
        ["2D 3H", TimeSpan.days(2).add(TimeSpan.hours(3))],
        ["250μs", TimeSpan.microseconds(250)],
        [".5h", TimeSpan.minutes(30)],
        ["14min 7s", TimeSpan.seconds(14 * 60 + 7)],
        ["1 hour 30 minutes", TimeSpan.minutes(90)],
        ["2 days", TimeSpan.days(2)],
        ["3 secs", TimeSpan.seconds(3)],
        ["2hrs", TimeSpan.hours(2)],
        ["2w", TimeSpan.days(14)],
        ["1 week", TimeSpan.days(7)],
        ["1mo", TimeSpan.days(30)],
        ["2 months", TimeSpan.days(60)],
        ["1y", TimeSpan.days(365)],
        ["1 Year", TimeSpan.days(365)],
        ["5 msec", TimeSpan.milliseconds(5)],
        ["3 microseconds", TimeSpan.microseconds(3)],
        ["4 nanoseconds", TimeSpan.nanoseconds(4)],
      ];
      for (const [text, expected] of cases)
        expect(TimeSpan.parse(text)?.equals(expected), text).toBe(true);
    });

    it("should parse uncommon units", () => {
      const cases: [string, TimeSpan][] = [
        ["2 shakes", TimeSpan.nanoseconds(20)],
        ["3cs", TimeSpan.milliseconds(30)],
        ["3 centiseconds", TimeSpan.milliseconds(30)],
        ["4ds", TimeSpan.milliseconds(400)],
        ["1 decisecond", TimeSpan.milliseconds(100)],
        ["2das", TimeSpan.seconds(20)],
        ["1 decasecond", TimeSpan.seconds(10)],
        ["3hs", TimeSpan.seconds(300)],
        ["1 hectosecond", TimeSpan.seconds(100)],
        ["2ks", TimeSpan.seconds(2000)],
        ["1 kilosecond", TimeSpan.seconds(1000)],
        ["1Ms", TimeSpan.seconds(1e6)],
        ["1 megasecond", TimeSpan.seconds(1e6)],
        ["1 milliday", TimeSpan.milliseconds(86400)],
        ["2 moments", TimeSpan.seconds(180)],
        ["1 centiday", TimeSpan.seconds(864)],
        ["1 deciday", TimeSpan.seconds(8640)],
        ["1 decaday", TimeSpan.days(10)],
        ["1 fortnight", TimeSpan.days(14)],
        ["1 microfortnight", TimeSpan.microseconds(1209600)],
        ["1 semester", TimeSpan.days(180)],
        ["1 olympiad", TimeSpan.days(1460)],
        ["2 lustra", TimeSpan.days(3650)],
        ["1 decade", TimeSpan.days(3650)],
        ["1 decade 2 decadays", TimeSpan.days(3670)],
      ];
      for (const [text, expected] of cases)
        expect(TimeSpan.parse(text)?.equals(expected), text).toBe(true);
    });

    it("should read Ms as megaseconds and other cases of it as milliseconds", () => {
      expect(TimeSpan.parse("5Ms")?.equals(TimeSpan.seconds(5e6))).toBe(true);
      for (const text of ["5ms", "5MS", "5mS"])
        expect(TimeSpan.parse(text)?.equals(TimeSpan.milliseconds(5)), text).toBe(true);
    });

    it("should parse clock form as hours, minutes, and seconds", () => {
      const cases: [string, TimeSpan][] = [
        ["1:30", TimeSpan.minutes(90)],
        ["0:05", TimeSpan.minutes(5)],
        ["1:30:29", TimeSpan.minutes(90).add(TimeSpan.seconds(29))],
        ["36:00:00", TimeSpan.hours(36)],
        ["0:00:30.25", TimeSpan.milliseconds(30250)],
      ];
      for (const [text, expected] of cases)
        expect(TimeSpan.parse(text)?.equals(expected), text).toBe(true);
    });

    it("should round trip through toString", () => {
      const span = TimeSpan.days(2)
        .add(TimeSpan.hours(3))
        .add(TimeSpan.milliseconds(500))
        .add(TimeSpan.microseconds(7))
        .add(TimeSpan.nanoseconds(9));
      expect(TimeSpan.parse(span.toString())?.equals(span)).toBe(true);
    });

    it("should return null for text that is not a unit run or a clock", () => {
      for (const text of [
        "",
        "soon",
        "5 parsecs",
        "1:",
        "1:30:",
        "1:30:00:00",
        "1h 1:30",
        "45",
        "2h and 5m",
        "5 minutely",
        "1.h",
      ])
        expect(TimeSpan.parse(text), text).toBeNull();
    });
  });

  describe("schema", () => {
    it("should parse bigint", () => {
      const ts = TimeSpan.z.parse(1000000000n);
      expect(ts).toBeInstanceOf(TimeSpan);
      expect(ts.valueOf()).toBe(1000000000n);
    });

    it("should parse number", () => {
      const ts = TimeSpan.z.parse(987654321);
      expect(ts).toBeInstanceOf(TimeSpan);
      expect(ts.valueOf()).toBe(987654321n);
    });

    it("should parse string representation of bigint", () => {
      const ts = TimeSpan.z.parse("123456789000");
      expect(ts).toBeInstanceOf(TimeSpan);
      expect(ts.valueOf()).toBe(123456789000n);
    });

    it("should parse a signed string of nanoseconds", () => {
      expect(TimeSpan.z.parse("-42").valueOf()).toBe(-42n);
    });

    it("should fail on a string that is not a count of nanoseconds", () => {
      for (const text of ["abc", "1.5", "", "1s"])
        expect(TimeSpan.z.safeParse(text).success, text).toBe(false);
    });

    it("should parse object with value property", () => {
      const ts = TimeSpan.z.parse({ value: 555555555n });
      expect(ts).toBeInstanceOf(TimeSpan);
      expect(ts.valueOf()).toBe(555555555n);
    });

    it("should pass through existing TimeSpan instance", () => {
      const original = new TimeSpan(777777777n);
      const ts = TimeSpan.z.parse(original);
      expect(ts).toStrictEqual(original);
      expect(ts.valueOf()).toBe(777777777n);
    });

    it("should parse TimeStamp", () => {
      const timestamp = new TimeStamp(999999999n);
      const ts = TimeSpan.z.parse(timestamp);
      expect(ts).toBeInstanceOf(TimeSpan);
      expect(ts.valueOf()).toBe(999999999n);
    });

    it("should parse Rate", () => {
      const rate = new Rate(100);
      const ts = TimeSpan.z.parse(rate);
      expect(ts).toBeInstanceOf(TimeSpan);
      expect(ts.equals(TimeSpan.milliseconds(10))).toBe(true);
    });

    it("should handle edge cases", () => {
      const ts1 = TimeSpan.z.parse(0);
      expect(ts1.valueOf()).toBe(0n);

      const ts2 = TimeSpan.z.parse(Number.MAX_SAFE_INTEGER);
      expect(ts2.valueOf()).toBe(BigInt(Number.MAX_SAFE_INTEGER));
    });
  });

  describe("hash", () => {
    it("returns the bigint nanosecond value as a string", () => {
      expect(TimeSpan.milliseconds(500).hash()).toBe("500000000");
    });

    it("is stable across instances representing the same value", () => {
      expect(TimeSpan.seconds(1).hash()).toBe(TimeSpan.seconds(1).hash());
    });

    it("satisfies primitive.isHashable", () => {
      expect(primitive.isHashable(TimeSpan.ZERO)).toBe(true);
    });
  });
});

describe("Rate", () => {
  test("construct", () => expect(new Rate(1).equals(1)).toBe(true));

  test("toString", () => expect(new Rate(5).toString()).toEqual("5 Hz"));

  test("period", () => expect(new Rate(1).period.equals(TimeSpan.SECOND)).toBe(true));

  test("period", () =>
    expect(new Rate(2).period.equals(TimeSpan.milliseconds(500))).toBe(true));

  test("sampleCount", () =>
    expect(new Rate(1).sampleCount(TimeSpan.SECOND)).toEqual(1));

  test("span", () =>
    expect(new Rate(1).span(4).equals(TimeSpan.seconds(4))).toBe(true));

  test("Hz", () => expect(Rate.hz(1).equals(1)).toBe(true));

  describe("schema", () => {
    it("should parse number", () => {
      const rate = Rate.z.parse(50);
      expect(rate).toBeInstanceOf(Rate);
      expect(rate.valueOf()).toBe(50);
    });

    it("should pass through existing Rate instance", () => {
      const original = new Rate(100);
      const rate = Rate.z.parse(original);
      expect(rate).toBe(original);
      expect(rate.valueOf()).toBe(100);
    });

    const testCases = [
      { input: 1, expected: 1 },
      { input: 0.5, expected: 0.5 },
      { input: 1000, expected: 1000 },
      { input: 0, expected: 0 },
    ];

    testCases.forEach(({ input, expected }) => {
      it(`should parse ${input} to Rate with value ${expected}`, () => {
        const rate = Rate.z.parse(input);
        expect(rate).toBeInstanceOf(Rate);
        expect(rate.valueOf()).toBe(expected);
      });
    });
  });

  describe("hash", () => {
    it("returns the Hz value as a string", () => {
      expect(new Rate(100).hash()).toBe("100");
    });

    it("is stable across instances representing the same value", () => {
      expect(new Rate(60).hash()).toBe(new Rate(60).hash());
    });

    it("satisfies primitive.isHashable", () => {
      expect(primitive.isHashable(new Rate(1))).toBe(true);
    });
  });
});

describe("TimeRange", () => {
  describe("crude inputs", () => {
    const tr = new TimeRange(1000n, 3000n);
    const start = new Date(TimeStamp.seconds(1).milliseconds);
    const second = new TimeRange(TimeStamp.seconds(1), TimeStamp.seconds(2));

    it("should compare with a crude time range and a crude delta", () => {
      expect(tr.equals({ start: 1000n, end: new TimeSpan(3000) })).toBe(true);
      expect(tr.equals({ start: 1000n, end: 3001n })).toBe(false);
      expect(tr.equals({ start: 1000n, end: 3001n }, 1)).toBe(true);
      expect(second.equals({ start, end: TimeSpan.seconds(2) })).toBe(true);
    });

    it("should find an overlap with a crude time range and a crude delta", () => {
      expect(tr.overlapsWith({ start: 2000n, end: 4000n })).toBe(true);
      expect(tr.overlapsWith({ start: 3000n, end: 4000n })).toBe(false);
      expect(tr.overlapsWith({ start: 2000n, end: 4000n }, 1000)).toBe(true);
      expect(tr.overlapsWith({ start: 2000n, end: 4000n }, 1001)).toBe(false);
    });

    it("should contain a crude time range, up to its own end", () => {
      expect(tr.contains({ start: 1000n, end: 3000n })).toBe(true);
      expect(tr.contains({ start: 1000n, end: 3001n })).toBe(false);
      expect(second.contains({ start, end: TimeSpan.seconds(2) })).toBe(true);
      expect(second.contains(start)).toBe(true);
    });

    it("should bound by a crude time range", () => {
      const bounded = tr.boundBy({ start: 2000n, end: 5000n });
      expect(bounded).toBeInstanceOf(TimeRange);
      expect(bounded.equals(new TimeRange(2000n, 3000n))).toBe(true);
    });
  });

  describe("crude spans", () => {
    const day = Number(TimeSpan.DAY.valueOf());
    const ts = TimeStamp.days(2).add(TimeSpan.HOUR);

    it("should truncate and take the remainder of a timestamp", () => {
      expect(ts.truncate(day).equals(TimeStamp.days(2))).toBe(true);
      expect(ts.remainder(day).equals(TimeSpan.HOUR)).toBe(true);
    });

    it("should truncate and take the remainder of a span", () => {
      const span = TimeSpan.days(2).add(TimeSpan.HOUR);
      expect(span.truncate(day).equals(TimeSpan.days(2))).toBe(true);
      expect(span.remainder(TimeSpan.DAY.valueOf()).equals(TimeSpan.HOUR)).toBe(true);
    });

    it("should choose a format", () => {
      expect(ts.formatBySpan(day)).toBe("dateTime");
      expect(ts.formatBySpan(day * 30)).toBe("date");
    });
  });

  test("construct", () => {
    const tr = new TimeRange(new TimeStamp(0), new TimeStamp(1000));
    expect(tr.start.equals(new TimeStamp(0))).toBe(true);
    expect(tr.end.equals(new TimeStamp(1000))).toBe(true);
  });

  test("construct from object", () => {
    const tr = new TimeRange({
      start: new TimeStamp(1000),
      end: new TimeStamp(100000),
    });
    expect(tr.start.equals(new TimeStamp(1000))).toBe(true);
    expect(tr.end.equals(new TimeStamp(100000))).toBe(true);
  });

  test("span", () => {
    const tr = new TimeRange(new TimeStamp(0), new TimeStamp(1000));
    expect(tr.span.equals(TimeSpan.MICROSECOND)).toBe(true);
  });

  test("isValid", () => {
    const tr = new TimeRange(new TimeStamp(0), new TimeStamp(1000));
    expect(tr.isValid).toBe(true);
    const tr2 = new TimeRange(new TimeStamp(1000), new TimeStamp(0));
    expect(tr2.isValid).toBe(false);
  });

  test("isZero", () => {
    const tr = new TimeRange(new TimeStamp(0), new TimeStamp(0));
    expect(tr.isZero).toBe(true);
    const tr2 = new TimeRange(new TimeStamp(0), new TimeStamp(1000));
    expect(tr2.isZero).toBe(false);
  });

  test("isOpenEnded", () => {
    expect(TimeRange.MAX.isOpenEnded).toBe(true);
    expect(new TimeRange(TimeStamp.MAX, TimeStamp.MAX).isOpenEnded).toBe(true);
    expect(new TimeRange(0, math.MAX_INT64 - 1n).isOpenEnded).toBe(false);
    expect(TimeRange.ZERO.isOpenEnded).toBe(false);
  });

  test("swap", () => {
    const tr = new TimeRange(new TimeStamp(0), new TimeStamp(1000));
    expect(tr.swap().equals(new TimeRange(new TimeStamp(1000), new TimeStamp(0)))).toBe(
      true,
    );
  });
  describe("contains", () => {
    test("TimeStamp", () => {
      const tr = new TimeRange(new TimeStamp(0), new TimeStamp(1000));
      expect(tr.contains(new TimeStamp(500))).toBe(true);
      expect(tr.contains(new TimeStamp(1001))).toBe(false);
    });
    test("TimeRange", () => {
      const tr = new TimeRange(new TimeStamp(0), new TimeStamp(1000));
      expect(tr.contains(new TimeRange(new TimeStamp(500), new TimeStamp(600)))).toBe(
        true,
      );
      expect(tr.contains(new TimeRange(new TimeStamp(500), new TimeStamp(1001)))).toBe(
        false,
      );
    });
    test("TimeRange that shares an end", () => {
      const tr = new TimeRange(new TimeStamp(0), new TimeStamp(1000));
      expect(tr.contains(new TimeRange(new TimeStamp(500), new TimeStamp(1000)))).toBe(
        true,
      );
      expect(tr.contains(tr)).toBe(true);
      expect(tr.contains(new TimeStamp(1000))).toBe(false);
    });
  });
  describe("comparisons", () => {
    // The allocating forms of equals, overlapsWith, and contains that the bigint forms
    // replace.
    const reference = {
      equals: (a: TimeRange, b: TimeRange, delta: TimeSpan): boolean => {
        if (delta.isZero) return a.start.equals(b.start) && a.end.equals(b.end);
        let startDist = a.start.sub(b.start).valueOf();
        let endDist = a.end.sub(b.end).valueOf();
        if (startDist < 0) startDist = -startDist;
        if (endDist < 0) endDist = -endDist;
        return startDist <= delta.valueOf() && endDist <= delta.valueOf();
      },
      overlapsWith: (a: TimeRange, b: TimeRange, delta: TimeSpan): boolean => {
        const other = b.makeValid();
        const rng = a.makeValid();
        if (rng.equals(other)) return rng.span.greaterThanOrEqual(delta);
        if (other.end.equals(rng.start) || rng.end.equals(other.start)) return false;
        const startOverlap = TimeStamp.max(rng.start, other.start);
        const endOverlap = TimeStamp.min(rng.end, other.end);
        if (endOverlap.before(startOverlap)) return false;
        return new TimeSpan(endOverlap.sub(startOverlap)).greaterThanOrEqual(delta);
      },
      contains: (r: TimeRange, ts: TimeStamp): boolean =>
        r.start.beforeEq(ts) && r.end.after(ts),
    };
    const MAX = math.MAX_INT64;
    const stamps = [-10n, -1n, 0n, 1n, 5n, 10n, MAX - 1n, MAX, MAX + 3n].map(
      (v) => new TimeStamp(v),
    );
    const ranges = stamps.flatMap((start) =>
      stamps.map((end) => new TimeRange(start, end)),
    );
    const deltas = [-1n, 0n, 1n, 5n, 11n, MAX].map((v) => new TimeSpan(v));

    it("should match the allocating forms for every edge value", () => {
      const mismatches: string[] = [];
      const check = (name: string, got: boolean, want: boolean): void => {
        if (got !== want) mismatches.push(`${name}: got ${got}`);
      };
      for (const a of ranges) {
        for (const ts of stamps)
          check(
            `${a.hash()} contains ${ts.hash()}`,
            a.contains(ts),
            reference.contains(a, ts),
          );
        for (const b of ranges) {
          check(
            `${a.hash()} contains ${b.hash()}`,
            a.contains(b),
            b.start.afterEq(a.start) && b.end.beforeEq(a.end),
          );
          for (const delta of deltas) {
            const suffix = `${b.hash()} by ${delta.valueOf()}`;
            check(
              `${a.hash()} overlaps ${suffix}`,
              a.overlapsWith(b, delta),
              reference.overlapsWith(a, b, delta),
            );
            check(
              `${a.hash()} equals ${suffix}`,
              a.equals(b, delta),
              reference.equals(a, b, delta),
            );
          }
        }
      }
      expect(mismatches).toEqual([]);
    });

    it("should contain a crude timestamp", () => {
      const tr = new TimeRange(new TimeStamp(0n), new TimeStamp(10n));
      expect(tr.contains(0)).toBe(true);
      expect(tr.contains(9n)).toBe(true);
      expect(tr.contains(10)).toBe(false);
      expect(tr.contains({ value: -1n })).toBe(false);
    });

    it("should count shared time only from TimeStamp.MIN to TimeStamp.MAX", () => {
      const early = new TimeRange(new TimeStamp(-10n), new TimeStamp(10n));
      const inner = new TimeRange(new TimeStamp(-5n), new TimeStamp(5n));
      expect(early.overlapsWith(inner, new TimeSpan(5n))).toBe(true);
      expect(early.overlapsWith(inner, new TimeSpan(6n))).toBe(false);
      const late = new TimeRange(new TimeStamp(MAX - 5n), new TimeStamp(MAX + 10n));
      const past = new TimeRange(new TimeStamp(MAX - 2n), new TimeStamp(MAX + 5n));
      expect(late.overlapsWith(past, new TimeSpan(2n))).toBe(true);
      expect(late.overlapsWith(past, new TimeSpan(3n))).toBe(false);
    });
  });

  describe("overlapsWith", () => {
    it("should return true if the end of one time range is after the start of the next time range", () => {
      const tr = new TimeRange(new TimeStamp(0), new TimeStamp(1000));
      const one = new TimeRange(new TimeStamp(500), new TimeStamp(600));
      expect(tr.overlapsWith(one)).toBe(true);
      expect(one.overlapsWith(tr)).toBe(true);
    });
    it("should return false if two time ranges are clearly separate", () => {
      const tr = new TimeRange(new TimeStamp(0), new TimeStamp(1000));
      const one = new TimeRange(new TimeStamp(1001), new TimeStamp(2000));
      expect(tr.overlapsWith(one)).toBe(false);
      expect(one.overlapsWith(tr)).toBe(false);
    });
    it("should return false if the end of the first time range is the start of the next time range", () => {
      const tr = new TimeRange(new TimeStamp(0), new TimeStamp(1000));
      const one = new TimeRange(new TimeStamp(1000), new TimeStamp(2000));
      expect(tr.overlapsWith(one)).toBe(false);
      expect(one.overlapsWith(tr)).toBe(false);
    });
    it("should return true only if the overlap is within a threshold", () => {
      const tr = new TimeRange(TimeStamp.milliseconds(0), TimeStamp.milliseconds(1000));
      const one = new TimeRange(
        TimeStamp.milliseconds(998),
        TimeStamp.milliseconds(2000),
      );
      expect(tr.overlapsWith(one, TimeSpan.milliseconds(2))).toBe(true);
      expect(one.overlapsWith(tr, TimeSpan.milliseconds(3))).toBe(false);
    });
    it("should return two for two ZERO time ranges", () => {
      const tr = new TimeRange(TimeStamp.ZERO, TimeStamp.ZERO);
      const one = new TimeRange(TimeStamp.ZERO, TimeStamp.ZERO);
      expect(tr.overlapsWith(one)).toBe(true);
    });
    it("should overlap a range that contains it, in either direction", () => {
      const outer = new TimeRange(TimeStamp.ZERO, TimeStamp.seconds(10));
      const inner = new TimeRange(TimeStamp.seconds(2), TimeStamp.seconds(3));
      expect(outer.overlapsWith(inner)).toBe(true);
      expect(inner.overlapsWith(outer)).toBe(true);
      expect(outer.overlapsWith(inner, TimeSpan.seconds(1))).toBe(true);
      expect(inner.overlapsWith(outer, TimeSpan.seconds(2))).toBe(false);
    });
    it("should not overlap an equal range sharing less than delta", () => {
      const tr = new TimeRange(TimeStamp.ZERO, TimeStamp.seconds(10));
      const same = new TimeRange(TimeStamp.ZERO, TimeStamp.seconds(10));
      expect(tr.overlapsWith(same, TimeSpan.seconds(10))).toBe(true);
      expect(tr.overlapsWith(same, TimeSpan.seconds(11))).toBe(false);
    });
    it("should be symmetric when one range is inverted", () => {
      const tr = new TimeRange(TimeStamp.ZERO, TimeStamp.seconds(10));
      const swapped = tr.swap();
      const delta = TimeSpan.seconds(20);
      expect(tr.overlapsWith(swapped, delta)).toBe(false);
      expect(swapped.overlapsWith(tr, delta)).toBe(false);
      expect(tr.overlapsWith(swapped)).toBe(true);
      expect(swapped.overlapsWith(tr)).toBe(true);
    });
    it("should be symmetric and match shared time for any two ranges", () => {
      const stamps = [0, 1, 5, 10, 15, 20].map((s) => TimeStamp.seconds(s));
      const ranges = stamps.flatMap((start) =>
        stamps.map((end) => new TimeRange(start, end)),
      );
      const deltas = [0, 1, 5, 10, 25].map((s) => TimeSpan.seconds(s));
      for (const a of ranges)
        for (const b of ranges) {
          const r1 = a.makeValid();
          const r2 = b.makeValid();
          const shared = TimeStamp.min(r1.end, r2.end).sub(
            TimeStamp.max(r1.start, r2.start),
          );
          for (const delta of deltas) {
            const overlaps = a.overlapsWith(b, delta);
            expect(overlaps).toBe(b.overlapsWith(a, delta));
            if (overlaps)
              expect(shared.valueOf()).toBeGreaterThanOrEqual(delta.valueOf());
          }
          if (!r1.span.isZero && !r2.span.isZero)
            expect(a.overlapsWith(b)).toBe(shared.valueOf() > 0n);
        }
    });
  });

  describe("boundBy", () => {
    it("should bound the time range to the provided constraints", () => {
      const tr = new TimeRange(TimeSpan.seconds(1), TimeSpan.seconds(4));
      const bound = new TimeRange(TimeSpan.seconds(2), TimeSpan.seconds(3));
      const bounded = tr.boundBy(bound);
      const expected = new TimeRange(TimeSpan.seconds(2), TimeSpan.seconds(3));
      expect(bounded.equals(expected)).toBe(true);
    });
    it("should bound the time range even if the start is after the end", () => {
      const tr = new TimeRange(TimeSpan.seconds(4), TimeSpan.seconds(1));
      const bound = new TimeRange(TimeSpan.seconds(2), TimeSpan.seconds(3));
      const bounded = tr.boundBy(bound);
      const expected = new TimeRange(TimeSpan.seconds(3), TimeSpan.seconds(2));
      expect(bounded.equals(expected)).toBe(true);
    });
  });

  describe("roughlyEquals", () => {
    it("should return true if the two time ranges are within the provided threshold", () => {
      const tr = new TimeRange(TimeSpan.seconds(1), TimeSpan.seconds(4));
      const one = new TimeRange(
        TimeSpan.seconds(1),
        TimeSpan.seconds(4).add(TimeSpan.milliseconds(500)),
      );
      expect(tr.equals(one, TimeSpan.seconds(1))).toBe(true);
      expect(tr.equals(one, TimeSpan.seconds(0))).toBe(false);
    });
  });

  test("toString", () => {
    const ts = new TimeStamp(TimeSpan.days(2))
      .add(TimeSpan.minutes(20))
      .add(TimeSpan.milliseconds(283))
      .add(TimeSpan.microseconds(900));
    const ts2 = new TimeStamp(TimeSpan.days(4))
      .add(TimeSpan.minutes(20))
      .add(TimeSpan.milliseconds(283))
      .add(TimeSpan.microseconds(900));
    const tr = ts.range(ts2);
    const trString = tr.toString();
    expect(trString).toEqual("1970-01-03T00:20:00.283Z - 1970-01-05T00:20:00.283Z");
  });

  describe("sort", () => {
    interface Spec {
      a: TimeRange;
      b: TimeRange;
      expected: number;
    }
    const TESTS: Spec[] = [
      { a: new TimeRange(1, 2), b: new TimeRange(2, 3), expected: -1 },
      { a: new TimeRange(2, 3), b: new TimeRange(1, 2), expected: 1 },
      { a: new TimeRange(1, 2), b: new TimeRange(1, 2), expected: 0 },
      { a: new TimeRange(2, 0), b: new TimeRange(1, 1), expected: 1 },
      { a: new TimeRange(2, 2), b: new TimeRange(3, 0), expected: -1 },
      { a: new TimeRange(2, 8), b: new TimeRange(2, 9), expected: -1 },
      { a: new TimeRange(2, 9), b: new TimeRange(2, 8), expected: 1 },
    ];
    TESTS.forEach(({ a, b, expected }) => {
      test(`TimeRange.sort(${a.toString()}, ${b.toString()}) = ${expected}`, () => {
        expect(TimeRange.sort(a, b)).toEqual(expected);
      });
    });
  });

  describe("merge", () => {
    it("should merge overlapping time ranges", () => {
      const trs = [
        new TimeRange(TimeSpan.seconds(1), TimeSpan.seconds(4)),
        new TimeRange(TimeSpan.seconds(2), TimeSpan.seconds(3)),
        new TimeRange(TimeSpan.seconds(3), TimeSpan.seconds(5)),
        new TimeRange(TimeSpan.seconds(6), TimeSpan.seconds(7)),
      ];
      const expected = new TimeRange(TimeSpan.seconds(1), TimeSpan.seconds(7));
      const merged = TimeRange.merge(...trs);
      expect(merged).toEqual(expected);
    });
    it("should merge time ranges that are adjacent", () => {
      const trs = [
        new TimeRange(TimeSpan.seconds(1), TimeSpan.seconds(4)),
        new TimeRange(TimeSpan.seconds(4), TimeSpan.seconds(5)),
      ];
      const expected = new TimeRange(TimeSpan.seconds(1), TimeSpan.seconds(5));
      const merged = TimeRange.merge(...trs);
      expect(merged).toEqual(expected);
    });
    it("should make ranges valid by swapping start and end", () => {
      const trs = [
        new TimeRange(TimeSpan.seconds(4), TimeSpan.seconds(1)),
        new TimeRange(TimeSpan.seconds(2), TimeSpan.seconds(3)),
      ];
      const expected = new TimeRange(TimeSpan.seconds(1), TimeSpan.seconds(4));
      const merged = TimeRange.merge(...trs);
      expect(merged).toEqual(expected);
    });
    it("should work with zero ranges", () => {
      const trs: TimeRange[] = [];
      const expected = TimeRange.MAX.swap();
      const merged = TimeRange.merge(...trs);
      expect(merged).toEqual(expected);
    });
  });
  describe("numericBounds", () => {
    it("should return correct numeric bounds for a valid time range", () => {
      const tr = new TimeRange(TimeSpan.seconds(1), TimeSpan.seconds(4));
      const bounds = tr.numericBounds;
      expect(bounds.lower).toBe(tr.start.nanoseconds);
      expect(bounds.upper).toBe(tr.end.nanoseconds);
    });

    it("should return correct numeric bounds for an invalid time range", () => {
      const tr = new TimeRange(TimeSpan.seconds(4), TimeSpan.seconds(1));
      const bounds = tr.numericBounds;
      expect(bounds.lower).toBe(tr.start.nanoseconds);
      expect(bounds.upper).toBe(tr.end.nanoseconds);
    });

    it("should handle zero time range", () => {
      const tr = new TimeRange(TimeStamp.ZERO, TimeStamp.ZERO);
      const bounds = tr.numericBounds;
      expect(bounds.lower).toBe(0);
      expect(bounds.upper).toBe(0);
    });

    it("should handle large time values", () => {
      const tr = new TimeRange(TimeSpan.days(365), TimeSpan.days(730));
      const bounds = tr.numericBounds;
      expect(bounds.lower).toBe(tr.start.nanoseconds);
      expect(bounds.upper).toBe(tr.end.nanoseconds);
    });
  });

  describe("string", () => {
    it("should keep every nanosecond of each bound", () => {
      const start = new TimeStamp(1_781_000_000_123_456_789n);
      const tr = new TimeRange(start, TimeStamp.MAX);
      expect(tr.string).toEqual({
        start: "1781000000123456789",
        end: "9223372036854775807",
      });
    });

    it("should round-trip through stringTimeRangeZ and JSON", () => {
      const tr = new TimeRange(1_781_000_000_000_000_001n, 1_781_000_000_000_000_003n);
      const parsed = stringTimeRangeZ.parse(JSON.parse(JSON.stringify(tr.string)));
      expect(BigInt(parsed.start)).toBe(tr.start.valueOf());
      expect(BigInt(parsed.end)).toBe(tr.end.valueOf());
    });
  });

  describe("schema", () => {
    it("should parse object with start and end TimeStamps", () => {
      const tr = TimeRange.z.parse({
        start: new TimeStamp(1000),
        end: new TimeStamp(2000),
      });
      expect(tr).toBeInstanceOf(TimeRange);
      expect(tr.start.valueOf()).toBe(1000n);
      expect(tr.end.valueOf()).toBe(2000n);
    });

    it("should pass through existing TimeRange instance", () => {
      const original = new TimeRange(new TimeStamp(1000), new TimeStamp(2000));
      const tr = TimeRange.z.parse(original);
      expect(tr).toStrictEqual(original);
      expect(tr.start.valueOf()).toBe(1000n);
      expect(tr.end.valueOf()).toBe(2000n);
    });

    it("should parse object with various timestamp formats", () => {
      const tr = TimeRange.z.parse({
        start: 1000,
        end: "2000",
      });
      expect(tr).toBeInstanceOf(TimeRange);
      expect(tr.start.valueOf()).toBe(1000n);
      expect(tr.end.valueOf()).toBe(2000n);
    });

    const testCases = [
      {
        input: { start: 0, end: 1000 },
        expectedStart: 0n,
        expectedEnd: 1000n,
      },
      {
        input: { start: new Date("2024-01-01"), end: new Date("2024-01-02") },
        expectedStart: BigInt(new Date("2024-01-01").getTime()) * 1000000n,
        expectedEnd: BigInt(new Date("2024-01-02").getTime()) * 1000000n,
      },
    ];

    testCases.forEach(({ input, expectedStart, expectedEnd }, i) => {
      it(`should parse test case ${i + 1}`, () => {
        const tr = TimeRange.z.parse(input);
        expect(tr).toBeInstanceOf(TimeRange);
        expect(tr.start.valueOf()).toBe(expectedStart);
        expect(tr.end.valueOf()).toBe(expectedEnd);
      });
    });
  });

  describe("hash", () => {
    it("composes the start and end hashes with a dash", () => {
      const tr = new TimeRange(new TimeStamp(100n), new TimeStamp(200n));
      expect(tr.hash()).toBe("100-200");
    });

    it("is stable across instances representing the same range", () => {
      const a = new TimeRange(new TimeStamp(1n), new TimeStamp(2n));
      const b = new TimeRange(new TimeStamp(1n), new TimeStamp(2n));
      expect(a.hash()).toBe(b.hash());
    });

    it("differs when start or end differs", () => {
      const base = new TimeRange(new TimeStamp(1n), new TimeStamp(2n));
      expect(base.hash()).not.toBe(
        new TimeRange(new TimeStamp(1n), new TimeStamp(3n)).hash(),
      );
      expect(base.hash()).not.toBe(
        new TimeRange(new TimeStamp(0n), new TimeStamp(2n)).hash(),
      );
    });

    it("satisfies primitive.isHashable", () => {
      expect(primitive.isHashable(TimeRange.ZERO)).toBe(true);
    });
  });
});

describe("numericTimeSpanZ", () => {
  it("should parse a number of nanoseconds", () => {
    expect(numericTimeSpanZ.parse(1000)).toBe(1000);
  });

  it("should parse a decimal string", () => {
    expect(numericTimeSpanZ.parse("1000")).toBe(1000);
  });

  it("should parse a bigint", () => {
    expect(numericTimeSpanZ.parse(1000n)).toBe(1000);
  });

  it("should parse a TimeSpan", () => {
    expect(numericTimeSpanZ.parse(TimeSpan.milliseconds(100))).toBe(100_000_000);
  });

  it("should parse a TimeSpan after structuredClone", () => {
    const cloned: unknown = structuredClone(TimeSpan.seconds(5));
    expect(numericTimeSpanZ.parse(cloned)).toBe(5_000_000_000);
  });

  it("should round a span above 2^53 ns to the nearest number", () => {
    const span = new TimeSpan(2n ** 53n + 1n);
    expect(numericTimeSpanZ.parse(span)).toBe(2 ** 53);
    expect(numericTimeSpanZ.parse(2n ** 53n + 1n)).toBe(2 ** 53);
  });
});

describe("stringTimeStampZ", () => {
  const ns = 1_765_000_000_123_456_789n;

  it("should parse a decimal string", () => {
    expect(stringTimeStampZ.parse(ns.toString())).toBe(ns.toString());
  });

  it("should parse a number", () => {
    expect(stringTimeStampZ.parse(1000)).toBe("1000");
  });

  it("should parse a bigint", () => {
    expect(stringTimeStampZ.parse(ns)).toBe(ns.toString());
  });

  it("should parse a TimeStamp with no loss of precision", () => {
    expect(stringTimeStampZ.parse(new TimeStamp(ns))).toBe(ns.toString());
  });

  it("should parse a TimeStamp after structuredClone", () => {
    const cloned: unknown = structuredClone(new TimeStamp(ns));
    expect(stringTimeStampZ.parse(cloned)).toBe(ns.toString());
  });
});

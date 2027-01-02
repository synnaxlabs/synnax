// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import {
  dynamicWindow,
  resolveWindow,
  staticWindow,
  TimeRange,
  TimeSpan,
  TimeStamp,
  windowZ,
} from "@/telem";

describe("windowZ", () => {
  it("should parse a dynamic window", () => {
    expect(windowZ.parse({ variant: "dynamic", timeSpan: 60e9 })).toEqual({
      variant: "dynamic",
      timeSpan: 60e9,
    });
  });

  it("should keep a static window's endpoints as decimal strings", () => {
    const window = {
      variant: "static",
      timeRange: { start: "1788000000000000123", end: "1788000000000000456" },
    };
    expect(windowZ.parse(window)).toEqual(window);
  });

  it("should coerce numeric static endpoints to strings", () => {
    expect(
      windowZ.parse({ variant: "static", timeRange: { start: 0, end: 1000n } }),
    ).toEqual({ variant: "static", timeRange: { start: "0", end: "1000" } });
  });

  it("should reject a static window without a time range", () => {
    expect(() => windowZ.parse({ variant: "static", start: "0", end: "1" })).toThrow();
  });
});

describe("staticWindow", () => {
  it("should keep int64 bounds exact", () => {
    const end = 2n ** 62n + 1n;
    expect(staticWindow(new TimeRange(5n, end))).toEqual({
      variant: "static",
      timeRange: { start: "5", end: String(end) },
    });
  });

  it("should take a range of bigints", () => {
    const end = 2n ** 62n + 1n;
    expect(staticWindow({ start: 5n, end })).toEqual({
      variant: "static",
      timeRange: { start: "5", end: String(end) },
    });
  });
});

describe("dynamicWindow", () => {
  it("should hold the span in nanoseconds", () => {
    expect(dynamicWindow(TimeSpan.minutes(2))).toEqual({
      variant: "dynamic",
      timeSpan: 120e9,
    });
  });
});

describe("resolveWindow", () => {
  it("should take a crude end", () => {
    const tr = resolveWindow(dynamicWindow(4), 10n);
    expect(tr.equals(new TimeRange(6n, 10n))).toBe(true);
  });

  const now = new TimeStamp(10_000n);

  it("should end a dynamic window now", () => {
    const tr = resolveWindow(dynamicWindow(4_000), now);
    expect([tr.start.valueOf(), tr.end.valueOf()]).toEqual([6_000n, 10_000n]);
  });

  it("should return the exact range of a static window", () => {
    const end = 2n ** 62n + 1n;
    const tr = resolveWindow(staticWindow(new TimeRange(5n, end)), now);
    expect([tr.start.valueOf(), tr.end.valueOf()]).toEqual([5n, end]);
  });

  it("should return the exact range of a static window before the epoch", () => {
    const tr = resolveWindow(staticWindow(new TimeRange(-5n, 5n)), now);
    expect([tr.start.valueOf(), tr.end.valueOf()]).toEqual([-5n, 5n]);
  });
});

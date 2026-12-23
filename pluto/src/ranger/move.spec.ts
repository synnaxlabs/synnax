// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type CrudeTimeStamp, TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Ranger } from "@/ranger";

const OPEN = TimeStamp.MAX;
const tr = (start: CrudeTimeStamp, end: CrudeTimeStamp): TimeRange =>
  new TimeRange(start, end);
const at = (value: CrudeTimeStamp): TimeStamp => new TimeStamp(value);

describe("moveStart", () => {
  it("should keep the end when the edit stays before it", () => {
    expect(Ranger.moveStart(tr(100, 200), at(150))).toEqual(tr(150, 200));
  });
  it("should slide the end to keep the duration when the edit crosses it", () => {
    expect(Ranger.moveStart(tr(100, 200), at(300))).toEqual(tr(300, 400));
  });
  it("should leave an open end alone", () => {
    expect(Ranger.moveStart(tr(100, OPEN), at(500))).toEqual(tr(500, OPEN));
  });
  it("should clear the end when unscheduling", () => {
    expect(Ranger.moveStart(tr(100, 200), OPEN)).toEqual(tr(OPEN, OPEN));
  });
});

describe("moveEnd", () => {
  it("should keep the start when the edit stays after it", () => {
    expect(Ranger.moveEnd(tr(100, 200), at(150))).toEqual(tr(100, 150));
  });
  it("should slide the start to keep the duration when the edit crosses it", () => {
    expect(Ranger.moveEnd(tr(100, 200), at(50))).toEqual(tr(-50, 50));
  });
  it("should clamp the start when the range was open", () => {
    expect(Ranger.moveEnd(tr(100, OPEN), at(50))).toEqual(tr(50, 50));
  });
  it("should keep the start when clearing the end", () => {
    expect(Ranger.moveEnd(tr(100, 200), OPEN)).toEqual(tr(100, OPEN));
  });
});

describe("exact bounds", () => {
  // A float64 cannot hold these instants to the nanosecond.
  const range = tr(1_781_000_000_000_000_001n, 1_781_000_060_000_000_003n);

  it("should keep every nanosecond of the end when the start moves", () => {
    const next = Ranger.moveStart(range, range.start.add(TimeSpan.SECOND));
    expect(next.end.valueOf()).toBe(range.end.valueOf());
  });

  it("should keep every nanosecond of the start when the end moves", () => {
    const next = Ranger.moveEnd(range, range.end.sub(TimeSpan.SECOND));
    expect(next.start.valueOf()).toBe(range.start.valueOf());
  });

  it("should keep every nanosecond of the duration when the edit crosses", () => {
    const next = Ranger.moveStart(range, range.end.add(TimeSpan.SECOND));
    expect(next.span.valueOf()).toBe(range.span.valueOf());
  });
});

describe("crude inputs", () => {
  it("should move the start of a range of bigints to a bigint", () => {
    expect(Ranger.moveStart({ start: 100n, end: 200n }, 150n)).toEqual(tr(150, 200));
  });

  it("should move the end of a range of numbers to a number", () => {
    expect(Ranger.moveEnd({ start: 100, end: 200 }, 150)).toEqual(tr(100, 150));
  });
});

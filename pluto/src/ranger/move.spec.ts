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
  it("should keep the end", () => {
    expect(Ranger.moveStart(tr(100, 200), at(150))).toEqual(tr(150, 200));
  });
  it("should leave an open end alone", () => {
    expect(Ranger.moveStart(tr(100, OPEN), at(500))).toEqual(tr(500, OPEN));
  });
  it("should clear the end when unscheduling", () => {
    expect(Ranger.moveStart(tr(100, 200), OPEN)).toEqual(tr(OPEN, OPEN));
  });
});

describe("checkStart", () => {
  it("should refuse a start after the end", () => {
    expect(Ranger.checkStart(tr(100, 200), 201)).toBe(
      "Start must not be after the end",
    );
  });
  it("should accept a start at the end", () => {
    expect(Ranger.checkStart(tr(100, 200), 200)).toBeNull();
  });
  it("should accept any start of an open range", () => {
    expect(Ranger.checkStart(tr(100, OPEN), 500)).toBeNull();
  });
  it("should accept an unscheduled start", () => {
    expect(Ranger.checkStart(tr(100, 200), OPEN)).toBeNull();
  });
});

describe("checkEnd", () => {
  it("should refuse an end before the start", () => {
    expect(Ranger.checkEnd(tr(100, 200), 99)).toBe("End must not be before the start");
  });
  it("should refuse an end before the start of an open range", () => {
    expect(Ranger.checkEnd(tr(100, OPEN), 99)).toBe("End must not be before the start");
  });
  it("should accept an end at the start", () => {
    expect(Ranger.checkEnd(tr(100, 200), 100)).toBeNull();
  });
  it("should accept an open end", () => {
    expect(Ranger.checkEnd(tr(100, 200), OPEN)).toBeNull();
  });
});

describe("exact bounds", () => {
  // A float64 cannot hold these instants to the nanosecond.
  const range = tr(1_781_000_000_000_000_001n, 1_781_000_060_000_000_003n);

  it("should keep every nanosecond of the end when the start moves", () => {
    const next = Ranger.moveStart(range, range.start.add(TimeSpan.SECOND));
    expect(next.end.valueOf()).toBe(range.end.valueOf());
  });
});

describe("crude inputs", () => {
  it("should move the start of a range of bigints to a bigint", () => {
    expect(Ranger.moveStart({ start: 100n, end: 200n }, 150n)).toEqual(tr(150, 200));
  });
});

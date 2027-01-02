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

import { Input } from "@/input";

describe("formatInstant", () => {
  it("should read an instant and a now given as bigints", () => {
    const now = new TimeStamp(new Date(2026, 7, 23, 14, 5));
    const value = now.add(123_456_789n);
    expect(Input.formatInstant(value.valueOf(), now.valueOf())).toBe(
      Input.formatInstant(value, now),
    );
    expect(Input.formatInstant(value.valueOf(), now.valueOf())).toBe(
      "Today 14:05:00.123 456 789",
    );
  });

  it("should take a crude resolution", () => {
    const now = new TimeStamp(new Date(2026, 7, 23, 14, 5));
    const second = TimeSpan.SECOND.valueOf();
    expect(Input.formatInstant(now.add(123_456_789n), now, second)).toBe("Today 14:05");
  });
});

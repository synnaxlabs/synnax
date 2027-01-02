// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { delayText, settle, type Steps } from "@/feature/cluster/step";

const read = (ms: number, last: Steps = {}): Steps =>
  settle({ link: TimeSpan.milliseconds(ms) }, last);

describe("settle", () => {
  it("should give a longer delay a higher step, by its logarithm", () => {
    const steps = [0.2, 10, 100, 1000].map((ms) => read(ms).link);
    expect(steps).toEqual([0, 2, 7, 13]);
  });

  it("should keep the step while a delay moves a little around it", () => {
    let steps = read(20);
    const first = steps;
    for (const ms of [18, 23, 19, 24, 17, 22]) steps = read(ms, steps);
    expect(steps).toBe(first);
  });

  it("should keep the step at the border of two steps, from both sides", () => {
    // 13.8 ms is half way between two steps.
    const below = read(13);
    const above = read(15);
    expect(above.link).toBe(below.link + 1);
    expect(read(15, below)).toBe(below);
    expect(read(13, above)).toBe(above);
  });

  it("should follow a delay that really changed", () => {
    expect(read(200, read(20)).link).toBe(read(200).link);
  });

  it("should keep the step of a link that gives no reading now", () => {
    const steps = read(200);
    expect(settle({}, steps)).toBe(steps);
  });
});

describe("delayText", () => {
  it.each([
    [0.3, "<1 ms"],
    [11.6, "12 ms"],
    [1240, "1.2 s"],
  ])("should say %d ms as %s", (milliseconds, expected) => {
    expect(delayText(TimeSpan.milliseconds(milliseconds))).toEqual(expected);
  });
});

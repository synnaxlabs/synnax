// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type numeric, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";
import type { z } from "zod";

import { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";

const BIG = 1778020940471336960n;

/** Connects the transformer to a source that holds the value. */
const connect = <I, O>(t: telem.UnarySourceTransformer<I, O, z.ZodType>, value: I) => {
  const source = new telemTest.TestSource<I>(value);
  t.setSources({ in: source });
  const handler = vi.fn();
  t.onChange(handler);
  return { source, handler, data: () => t.value().data };
};

describe("StringifyNumber", () => {
  it.each<
    [string, Partial<z.input<typeof telem.stringifyNumberProps>>, numeric.Value, string]
  >([
    ["a prefix and a suffix", { prefix: "$", suffix: " USD" }, 42, "$42.00 USD"],
    [
      "each digit of a bigint above 2^53",
      { precision: 0, notation: "standard" },
      BIG,
      "1778020940471336960",
    ],
    ["scientific notation", { notation: "scientific" }, BIG, "1.78ᴇ18"],
    ["no text for NaN", {}, NaN, ""],
  ])("should give %s", (_, props, value, expected) => {
    const t = new telem.StringifyNumber({ precision: 2, ...props });
    expect(connect(t, value).data()).toBe(expected);
  });
});

describe("RollingAverage", () => {
  it.each<[string, number, numeric.Value, number[], number]>([
    ["the value when the window is less than 2", 1, 42, [], 42],
    ["a bigint as a number", 1, 123n, [], 123],
    ["the latest value until the window holds a sample", 3, 42, [], 42],
    ["the average of the samples before the window fills", 4, 0, [2, 4], 3],
    ["the average of the last samples", 3, 0, [1, 2, 3, 10, 20, 30], 20],
    ["NaN while a NaN is the newest sample", 3, 0, [4, NaN], NaN],
    ["NaN while a NaN is in the window", 3, 0, [4, NaN, 6], NaN],
    ["the average once a NaN leaves the window", 3, 0, [NaN, 2, 4, 6], 4],
  ])("should give %s", (_, windowSize, first, rest, expected) => {
    const t = new telem.RollingAverage({ windowSize });
    const { source, data } = connect(t, first);
    rest.forEach((v) => source.setValue(v));
    expect(data()).toBe(expected);
  });

  it("should take one sample for each growth of the count, also while the end holds", () => {
    const t = new telem.RollingAverage({ windowSize: 3 });
    const { source, data } = connect(t, 0);
    source.end = TimeStamp.seconds(10);
    source.appended = 1;
    source.setValue(2);
    source.appended = 2;
    source.setValue(4);
    expect(data()).toBe(3);
    source.setValue(10);
    expect(data()).toBe(3);
  });
});

describe("WithinBounds", () => {
  it.each([
    [10, 5, 15, true],
    [20, 5, 15, false],
    // Stored with the lower above the upper.
    [5, 15, 5, true],
    [10, 15, 5, true],
    [15, 15, 5, false],
    [20, 15, 5, false],
  ])(
    "should find if %d is in the bounds %d and %d",
    (value, lower, upper, expected) => {
      const t = new telem.WithinBounds({ trueBound: { lower, upper } });
      expect(connect(t, value).data()).toBe(expected);
    },
  );
});

// Staleness counts arrivals, so a window above 1 must not stretch the countdown, and a
// sample that leaves the boolean unchanged must still reach the listener.
describe("a sample that changes no result", () => {
  it.each([
    ["RollingAverage", () => connect(new telem.RollingAverage({ windowSize: 5 }), 10)],
    [
      "WithinBounds",
      () => connect(new telem.WithinBounds({ trueBound: { lower: 5, upper: 15 } }), 10),
    ],
  ])("should notify through %s", (_, create) => {
    const { source, handler } = create();
    [11, 12, 13].forEach((v) => source.setValue(v));
    expect(handler).toHaveBeenCalledTimes(3);
  });
});

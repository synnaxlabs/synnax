// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { reportBigInts, writeBigIntsAsText } from "@/testutil/bigint";

describe("writeBigIntsAsText", () => {
  it("should write each bigint as text and keep the other values", () => {
    const errors = [
      { message: "boom", cause: { time: 5n, keys: [6n, "a"], none: null } },
      { message: "expected 1 to be greater than 2", actual: 1n, expected: 2n },
    ];
    expect(writeBigIntsAsText(errors)).toEqual([
      { message: "boom", cause: { time: "5n", keys: ["6n", "a"], none: null } },
      { message: "expected 1 to be greater than 2", actual: "1n", expected: "2n" },
    ]);
  });

  it("should write the bigints of an object that holds itself", () => {
    const cause: Record<string, unknown> = { time: 5n };
    cause.self = cause;
    writeBigIntsAsText(cause);
    expect(cause.time).toBe("5n");
    expect(cause.self).toBe(cause);
  });

  it("should return undefined for a test with no errors", () => {
    expect(writeBigIntsAsText(undefined)).toBeUndefined();
  });
});

describe("reportBigInts", () => {
  reportBigInts();

  it.fails("should let a test with a bigint in its error fail", () => {
    throw new Error("boom", { cause: { time: 5n } });
  });
});

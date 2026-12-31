// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { afterAll, describe, expect, it, onTestFailed, type TestError } from "vitest";

import { reportBigInts } from "@/testutil";

describe("reportBigInts", () => {
  reportBigInts();

  // A check inside an `it.fails` test cannot fail it, so the checks run after the tests.
  const checks: (() => void)[] = [];
  afterAll(() => checks.forEach((check) => check()));
  const expectError = (expected: Record<string, unknown>): void => {
    const errors: TestError[] = [];
    onTestFailed(({ task }) => {
      errors.push(...(task.result?.errors ?? []));
    });
    checks.push(() => expect(errors).toMatchObject([expected]));
  };

  it.fails("should write the bigints in the cause of an error as text", () => {
    expectError({
      message: "boom",
      cause: { time: "5n", keys: ["6n", "a"], none: null },
    });
    throw new Error("boom", { cause: { time: 5n, keys: [6n, "a"], none: null } });
  });

  it.fails("should write the bigints of a cause that holds itself as text", () => {
    expectError({ cause: { time: "5n" } });
    const cause: Record<string, unknown> = { time: 5n };
    cause.self = cause;
    throw new Error("boom", { cause });
  });

  it.fails("should write the bigints that an assertion compares as text", () => {
    expectError({ actual: "1n", expected: "2n" });
    expect(1n).toBeGreaterThan(2n);
  });
});

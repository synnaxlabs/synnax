// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it, onTestFailed, type TestError } from "vitest";

import { reportBigInts } from "@/testutil";

describe("reportBigInts", () => {
  reportBigInts();
  const errors: TestError[] = [];
  const recordErrors = () =>
    onTestFailed(({ task }) => {
      errors.push(...(task.result?.errors ?? []));
    });

  it.fails("should fail a test whose error has a bigint in its cause", () => {
    recordErrors();
    const cause: Record<string, unknown> = { time: 5n, keys: [6n, "a"], none: null };
    cause.self = cause;
    throw new Error("boom", { cause });
  });

  it.fails("should fail a test that compares bigints", () => {
    recordErrors();
    expect(1n).toBeGreaterThan(2n);
  });

  it("should write each bigint in the errors as text", () => {
    const [thrown, compared] = errors;
    expect(thrown.message).toBe("boom");
    expect(thrown.cause).toMatchObject({ time: "5n", keys: ["6n", "a"], none: null });
    expect(compared.message).toBe("expected 1 to be greater than 2");
    expect(compared.actual).toBe("1n");
  });
});

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { beforeEach, onTestFailed } from "vitest";

/** @returns the value with each bigint in it as text. Changes objects in place. */
export const writeBigIntsAsText = (
  value: unknown,
  seen: Set<unknown> = new Set(),
): unknown => {
  if (typeof value === "bigint") return `${value}n`;
  if (typeof value !== "object" || value === null || seen.has(value)) return value;
  seen.add(value);
  for (const [key, child] of Object.entries(value))
    Reflect.set(value, key, writeBigIntsAsText(child, seen));
  return value;
};

/**
 * Writes each bigint in the errors of a failed test as text, such as "5n". A browser
 * sends the errors to Vitest as JSON, which cannot hold a bigint, so the report of the
 * failure would be lost. Call it once from the setup file of a browser project.
 */
export const reportBigInts = (): void => {
  beforeEach(() => {
    onTestFailed(({ task }) => {
      writeBigIntsAsText(task.result?.errors);
    });
  });
};

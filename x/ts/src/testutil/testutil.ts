// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { assert } from "vitest";

import { id } from "@/id";
import { sleep } from "@/sleep";
import { type CrudeTimeSpan, TimeSpan } from "@/telem";

export const toString = (value: unknown): string =>
  JSON.stringify(value, (_, value) => {
    if (typeof value === "bigint") return value.toString();
    return value;
  });

/**
 * Calls fn once per interval until the duration elapses. A bare number is milliseconds.
 * @throws the first error that fn throws.
 */
export const expectAlways = async (
  fn: () => void | Promise<void>,
  duration: CrudeTimeSpan = TimeSpan.milliseconds(200),
  interval: CrudeTimeSpan = TimeSpan.milliseconds(20),
): Promise<void> => {
  const span = TimeSpan.fromMilliseconds(duration).milliseconds;
  const start = Date.now();
  while (Date.now() - start < span) {
    await fn();
    await sleep.sleep(interval);
  }
};

/**
 * Throws when value is null or undefined, narrowing it for subsequent use.
 * Excludes void as well as null and undefined: NonNullable leaves `void & {}`
 * behind, which drops every property off a `T | void` return.
 */
export function assertDefined<T>(
  value: T,
  message = "expected value to be defined",
): asserts value is Exclude<T, null | undefined | void> {
  assert(value != null, message);
}

/**
 * Returns the item at index, so a spec needs no `!` under `noUncheckedIndexedAccess`.
 * A negative index counts back from the end, as in `Array.at`.
 * @throws {AssertionError} if no item is at index.
 */
export const mustAt = <T>(items: ArrayLike<T>, index: number): T => {
  const i = index < 0 ? items.length + index : index;
  assert(
    Number.isInteger(i) && i >= 0 && i < items.length,
    `expected an item at index ${index}, got ${items.length} ${
      items.length === 1 ? "item" : "items"
    }`,
  );
  return items[i] as T;
};

/**
 * Generates a unique, Core-safe resource name: letters, digits, and underscores only,
 * prefixed so failures are traceable back to tests. With a lowercase prefix, the name
 * is also the handle that the Core makes of it.
 */
export const uniqueName = (prefix: string = "test"): string =>
  `${prefix}_${id.create().toLowerCase()}`;

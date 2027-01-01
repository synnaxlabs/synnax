// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

const freezeAll = (value: unknown, visited: WeakSet<object>): void => {
  if (typeof value !== "object" || value === null || visited.has(value)) return;
  visited.add(value);
  // A typed array with elements throws on freeze.
  if (ArrayBuffer.isView(value)) return;
  Object.freeze(value);
  for (const v of Object.values(value)) freezeAll(v, visited);
};

/**
 * Freezes the value and every object it holds, in place. Typed arrays and other views
 * of an ArrayBuffer stay unfrozen, since they cannot be frozen.
 * @param value - The value to freeze. Primitives are returned unchanged.
 * @returns The same value, now deeply frozen.
 */
export const freeze = <T>(value: T): T => {
  freezeAll(value, new WeakSet());
  return value;
};

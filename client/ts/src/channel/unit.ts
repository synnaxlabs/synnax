// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnitKey } from "@/channel/types.gen";
import { ValidationError } from "@/errors";

/** The entry of a channel's units for the samples from before it had a unit. */
export const UNLABELED_UNIT: UnitKey = 0;

/** The unit that a program names for a channel whose unit it ignores. */
export const IGNORED_UNIT: UnitKey = 65535;

const keysOf = (units: Record<UnitKey, string>): UnitKey[] =>
  Object.keys({ [UNLABELED_UNIT]: "", ...units }).map(Number);

/**
 * @param units - The units that a channel has had.
 * @returns every entry with the unit.
 */
export const findUnits = (units: Record<UnitKey, string>, unit: string): UnitKey[] =>
  keysOf(units).filter((key) => (units[key] ?? "") === unit);

/**
 * @param units - The units that a channel has had.
 * @returns the entry with the unit that new samples of the channel take, or null when
 * no entry has it.
 */
export const findUnit = (
  units: Record<UnitKey, string>,
  unit: string,
): UnitKey | null => {
  const keys = findUnits(units, unit);
  return keys.length === 0 ? null : Math.max(...keys);
};

// The first unit of a channel gets a key up to this one, and each later one a key above
// it.
const LAST_FIRST_UNIT: UnitKey = 32767;
// The keys above this one name no unit of the channel.
const LAST_UNIT: UnitKey = 65533;

const ENCODER = new TextEncoder();

// The 32-bit FNV-1a hash.
const hash = (text: string): number => {
  let sum = 0x811c9dc5;
  for (const byte of ENCODER.encode(text)) sum = Math.imul(sum ^ byte, 0x01000193);
  return sum >>> 0;
};

/**
 * The Core follows the same rule. The key comes from the text, so an older copy of a
 * channel does not give the key of stored samples to another unit. The key is above the
 * lowest one with text, so a new unit never takes the place of the first one.
 *
 * @param units - The units that a channel has had.
 * @param text - The new unit, in the form that the Core stores.
 * @returns the entry that the new unit takes.
 * @throws {ValidationError} if no entry is left, as the Core does.
 */
export const nextUnit = (units: Record<UnitKey, string>, text: string): UnitKey => {
  const keys = keysOf(units);
  const named = keys.filter((key) => (units[key] ?? "") !== "");
  let [low, high] = [UNLABELED_UNIT + 1, LAST_FIRST_UNIT];
  // A first unit that lost its text keeps its place.
  if (keys.length > 1 || named.length > 0) {
    const first = named.length === 0 ? UNLABELED_UNIT : Math.min(...named);
    [low, high] = [Math.min(Math.max(first, high) + 1, LAST_UNIT), LAST_UNIT];
  }
  const size = high - low + 1;
  let offset = hash(text) % size;
  for (let i = 0; i < size; i++) {
    if (!(low + offset in units)) return low + offset;
    offset = (offset + 1) % size;
  }
  throw new ValidationError("the channel has had too many units");
};

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnitKey } from "@/channel/types.gen";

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

// The first unit of a channel gets a key in the first range, and each later one a key
// in the second. The keys above that name no unit of the channel.
const FIRST_UNITS = { start: 1, size: 32767 };
const LATER_UNITS = { start: 32768, size: 32766 };

const ENCODER = new TextEncoder();

// The 32-bit FNV-1a hash.
const hash = (text: string): number => {
  let sum = 0x811c9dc5;
  for (const byte of ENCODER.encode(text)) sum = Math.imul(sum ^ byte, 0x01000193);
  return sum >>> 0;
};

/**
 * The Core follows the same rule. The key comes from the text, so an older copy of a
 * channel does not give the key of stored samples to another unit.
 *
 * @param units - The units that a channel has had.
 * @param text - The new unit, in the form that the Core stores.
 * @returns the entry that the new unit takes. The Core refuses a unit when no entry is
 * left.
 */
export const nextUnit = (units: Record<UnitKey, string>, text: string): UnitKey => {
  const isFirst = Object.values(units).every((other) => other === "");
  const { start, size } = isFirst ? FIRST_UNITS : LATER_UNITS;
  let offset = hash(text) % size;
  for (let i = 0; i < size && start + offset in units; i++)
    offset = (offset + 1) % size;
  return start + offset;
};

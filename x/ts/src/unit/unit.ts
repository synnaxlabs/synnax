// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type Entry, TABLE } from "@/unit/table.gen";

// The fewest characters of a text in capitals that find reads as a unit in small
// letters. A shorter one is too often something else, such as NA.
const MIN_CAPITALS = 3;

const EXACT = new Map<string, Entry>();
// Without the texts that two units share.
const CAPITALS = new Map<string, Entry>();
// The other units that people write with each symbol.
const LOOSE = new Map<string, Entry[]>();

const shared = new Set<string>();
for (const unit of TABLE) {
  for (const text of [unit.symbol, ...unit.aliases]) {
    EXACT.set(text, unit);
    const upper = text.toUpperCase();
    if ((CAPITALS.get(upper) ?? unit) !== unit) shared.add(upper);
    CAPITALS.set(upper, unit);
  }
  for (const symbol of unit.loose)
    LOOSE.set(symbol, [...(LOOSE.get(symbol) ?? []), unit]);
}
shared.forEach((text) => CAPITALS.delete(text));

/** @returns the unit that text names, or undefined when Synnax knows no such unit. */
export const find = (text: string): Entry | undefined => {
  text = text
    .trim()
    // The Greek letter and the ohm sign look the same as the characters in the table.
    .replaceAll("\u03bc", "µ")
    .replaceAll("\u2126", "Ω")
    .replaceAll("^2", "²")
    .replaceAll("^3", "³");
  const exact = EXACT.get(text);
  if (exact != null) return exact;
  if ([...text].length < MIN_CAPITALS || text !== text.toUpperCase()) return undefined;
  return CAPITALS.get(text);
};

const meanings = (unit: Entry): Entry[] => [unit, ...(LOOSE.get(unit.symbol) ?? [])];

const equivalent = (a: Entry, b: Entry): boolean =>
  a.kind === b.kind && a.factor === b.factor && a.offset === b.offset;

/**
 * @returns whether a and b name two units in which one number means two things. It is
 * false when either names no unit that Synnax knows, and when a loose use of either can
 * mean the other, such as lb and lbf.
 */
export const differ = (a: string, b: string): boolean => {
  const unitA = find(a);
  const unitB = find(b);
  if (unitA == null || unitB == null) return false;
  return !meanings(unitA).some((ma) =>
    meanings(unitB).some((mb) => equivalent(ma, mb)),
  );
};

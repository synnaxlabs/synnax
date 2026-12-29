// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { UNITS } from "@/unit/constants.gen";
import type { Unit } from "@/unit/types.gen";

// The fewest characters of a text that find reads without regard to case. A shorter one
// is too often something else, such as NA.
const MIN_ANY_CASE = 3;

const EXACT = new Map<string, Unit>();
// Each symbol, alias, and name in small letters, without the ones that two units share.
const FOLDED = new Map<string, Unit>();
// Each of those texts with its first letter as the list has it.
const PREFIXED = new Set<string>();
// The other units that people write with each symbol.
const LOOSE = new Map<string, Unit[]>();

const shared = new Set<string>();
for (const unit of UNITS) {
  const texts = [unit.symbol, ...unit.aliases];
  texts.forEach((text) => EXACT.set(text, unit));
  for (const text of [...texts, unit.name, unit.name.toLowerCase()]) {
    const folded = text.toLowerCase();
    if ((FOLDED.get(folded) ?? unit) !== unit) shared.add(folded);
    FOLDED.set(folded, unit);
    PREFIXED.add(text.slice(0, 1) + folded.slice(1));
  }
  for (const symbol of unit.loose)
    LOOSE.set(symbol, [...(LOOSE.get(symbol) ?? []), unit]);
}
shared.forEach((text) => FOLDED.delete(text));

/**
 * @returns the unit that text names, by its symbol, an alias, or its name. A text of
 * three or more characters matches in any case when only one unit fits, except that a
 * first m or M keeps its case unless the whole text is in capitals, because it tells
 * milli from mega. It is undefined for text that names no unit, or that could name two,
 * such as C.
 */
export const find = (text: string): Unit | undefined => {
  text = text
    .trim()
    // The Greek letter and the ohm sign look the same as the characters in the list.
    .replaceAll("\u03bc", "µ")
    .replaceAll("\u2126", "Ω")
    .replaceAll("^2", "²")
    .replaceAll("^3", "³");
  const exact = EXACT.get(text);
  if (exact != null) return exact;
  if ([...text].length < MIN_ANY_CASE) return undefined;
  const folded = text.toLowerCase();
  if (
    folded.startsWith("m") &&
    text !== text.toUpperCase() &&
    !PREFIXED.has(text.slice(0, 1) + folded.slice(1))
  )
    return undefined;
  return FOLDED.get(folded);
};

const meanings = (unit: Unit): Unit[] => [unit, ...(LOOSE.get(unit.symbol) ?? [])];

const equivalent = (a: Unit, b: Unit): boolean =>
  a.kind === b.kind &&
  a.zero === b.zero &&
  a.factor * b.divisor === b.factor * a.divisor;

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

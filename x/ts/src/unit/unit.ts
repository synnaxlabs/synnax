// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type CrudeDataType, DataType } from "@/telem";
import { UNITS } from "@/unit/constants.gen";
import type { Unit } from "@/unit/types.gen";

// The fewest characters of a text that find reads without regard to case. A shorter one
// is too often something else, such as NA.
const MIN_ANY_CASE = 3;

const EXACT = new Map<string, Unit>();
// Each symbol, alias, and name in small letters, without the ones that two units share.
const FOLDED = new Map<string, Unit>();
// The other units that people write with each symbol.
const LOOSE = new Map<string, Unit[]>();

const shared = new Set<string>();
for (const unit of UNITS) {
  const texts = [unit.symbol, ...unit.aliases];
  texts.forEach((text) => EXACT.set(text, unit));
  for (const text of [...texts, unit.name]) {
    const folded = text.toLowerCase();
    if ((FOLDED.get(folded) ?? unit) !== unit) shared.add(folded);
    FOLDED.set(folded, unit);
  }
  for (const symbol of unit.loose)
    LOOSE.set(symbol, [...(LOOSE.get(symbol) ?? []), unit]);
}
shared.forEach((text) => FOLDED.delete(text));

/**
 * @returns the unit that text names, by its symbol, an alias, or its name. A text of
 * three or more characters matches in any case when only one unit fits. The first m or
 * M of a symbol must then have its own case, because it tells milli from mega, unless
 * the text is all in capitals. It is undefined for text that names no unit, or that
 * could name two, such as C.
 */
export const find = (text: string): Unit | undefined => {
  text = text
    .trim()
    // The Greek mu, the ohm sign, the increment sign, and the dot operator look like
    // characters in the list. Go and TypeScript fold the Turkish capital I differently.
    .replaceAll("\u03bc", "µ")
    .replaceAll("\u2126", "Ω")
    .replaceAll("\u2206", "Δ")
    .replaceAll("\u22c5", "·")
    .replaceAll("\u0130", "I")
    .replaceAll("^2", "²")
    .replaceAll("^3", "³");
  const exact = EXACT.get(text);
  if (exact != null) return exact;
  const folded = text.toLowerCase();
  const unit = FOLDED.get(folded);
  if (unit == null || text.length < MIN_ANY_CASE) return undefined;
  if (
    folded.startsWith("m") &&
    text[0] !== unit.symbol[0] &&
    text !== text.toUpperCase() &&
    folded === unit.symbol.toLowerCase()
  )
    return undefined;
  return unit;
};

/**
 * @returns the symbol of the unit that text names, or else text with no space around
 * it, so two texts of one unit compare equal.
 */
export const normalize = (text: string): string => find(text)?.symbol ?? text.trim();

/**
 * @returns whether samples of the data type can have a unit. Every number type can.
 * Text, a boolean, and a timestamp measure nothing.
 */
export const measures = (crudeDataType: CrudeDataType): boolean => {
  const dataType =
    crudeDataType instanceof DataType ? crudeDataType : new DataType(crudeDataType);
  return (
    dataType.isNumeric &&
    !dataType.equals(DataType.TIMESTAMP) &&
    !dataType.equals(DataType.BOOLEAN)
  );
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

// As shares of a size: how far stray digits can move an answer, and half a step of a
// float32 sample, within which the sample can stand for the exact value.
const MAX_STRAY = 1e-15;
const HALF_STEP_32 = 2 ** -24;

// The most digits that a person types in a setting, and how far a conversion there and
// back can move it, as a share of its size.
const TYPED_DIGITS = 10;
const TOLERANCE = 1e-12;

// How far a stored setting can show from what the channel holds, as a share of its
// size. A whole number of bar holds 15 psi as 14.5, and 10 psi would store as the same.
const STORED_TOLERANCE = 0.01;

// Returns value with the fewest digits that isSame accepts, or value when none does.
const shorten = (value: number, isSame: (short: number) => boolean): number => {
  if (isSame(0)) return 0;
  for (let digits = 1; digits <= TYPED_DIGITS; digits++) {
    const short = Number(value.toPrecision(digits));
    if (isSame(short)) return short;
  }
  return value;
};

// How far a difference can move for a shorter number, as a share of its size.
const DIFFERENCE_TOLERANCE = 0.001;

// Returns the shortest number that is within tolerance of value, as a share of size.
const tidy = (value: number, size: number, tolerance: number): number => {
  const stray = tolerance * size;
  if (!Number.isFinite(stray)) return value;
  return shorten(value, (short) => Math.abs(short - value) <= stray);
};

// Returns how a data type rounds a number, or undefined when it keeps every digit.
const roundingOf = (dataType: DataType): ((value: number) => number) | undefined => {
  if (dataType.equals(DataType.FLOAT32)) return Math.fround;
  return dataType.isInteger ? Math.round : undefined;
};

/** Turns a number in one unit into the same quantity in another. */
export class Conversion {
  // up and down are the ratio of the two sizes. One number for both would add stray
  // digits to a round answer, such as 3 ft in inches.
  private readonly up: number;
  private readonly down: number;
  // The zeros of the two units, or 0 when the ratio alone converts.
  private readonly fromZero: number;
  private readonly toZero: number;
  /** What zero in the old unit is in the new unit. */
  readonly offset: number;

  private constructor(
    private readonly from: Unit,
    private readonly to: Unit,
  ) {
    const up = from.factor * to.divisor;
    const down = from.divisor * to.factor;
    [this.up, this.down] = up === down ? [1, 1] : [up, down];
    // To take 273.15 off a few nanokelvins and add it again would lose them, so units
    // with one zero convert by the ratio alone.
    const shift = to.zero - (from.zero * this.up) / this.down;
    const shifts = Math.abs(shift) > 1e-12 * Math.abs(to.zero);
    [this.fromZero, this.toZero] = shifts ? [from.zero, to.zero] : [0, 0];
    this.offset = shifts ? shift : 0;
  }

  /**
   * @returns the conversion from one unit to another, by the texts that name them. It
   * is undefined when either names no unit that Synnax knows, and when the two measure
   * different things, such as psi and psig.
   */
  static between(from: string, to: string): Conversion | undefined {
    const [a, b] = [find(from), find(to)];
    if (a == null || b == null || a.kind !== b.kind) return undefined;
    return new Conversion(a, b);
  }

  /**
   * @param dataType - The data type that stored value, if one did.
   * @returns value in the new unit. A whole answer has no stray digits: 4.1 bar is 410
   * kPa, and not 409.99999999999994.
   */
  value(value: number, dataType?: DataType): number {
    const next = ((value - this.fromZero) * this.up) / this.down + this.toZero;
    const whole = Math.round(next);
    const halfStep = dataType?.equals(DataType.FLOAT32) ? HALF_STEP_32 : 0;
    const stray =
      MAX_STRAY * (Math.abs(whole) + Math.abs(this.offset)) +
      halfStep * Math.abs(whole - this.offset);
    return Math.abs(next - whole) <= stray ? whole : next;
  }

  /**
   * @returns a number that a person set, such as a limit, in the new unit. A round
   * answer has no stray digits, so 800 psi in bar and back is 800 psi again.
   */
  setting(value: number): number {
    const next = this.value(value);
    return tidy(next, this.sizeOf(next), TOLERANCE);
  }

  /**
   * @returns a difference that a person set, such as a step, in the new unit. The ratio
   * alone converts it, so 5 °C is 9 °F and not 41 °F. The answer is short enough to
   * read on a button: 5 psi is 0.345 bar, which is within 0.1%.
   */
  difference(value: number): number {
    const next = (value * this.up) / this.down;
    return tidy(next, Math.abs(next), DIFFERENCE_TOLERANCE);
  }

  /**
   * @param value - The value that a channel stored.
   * @param dataType - The data type of the channel, which rounds what it stores.
   * @returns the setting for the value: the shortest number in the new unit that the
   * channel stores as the same value, at most 1% from it, or 1% of the offset near the
   * zero of a temperature. When that takes more than ten digits, it is the full number.
   */
  storedSetting(value: number, dataType: DataType): number {
    const round = roundingOf(dataType);
    if (round == null) return this.setting(value);
    const sample = round(value);
    const next = this.value(sample);
    const far = STORED_TOLERANCE * this.sizeOf(next);
    const back = this.invert();
    return shorten(
      next,
      (short) => Math.abs(short - next) <= far && round(back.value(short)) === sample,
    );
  }

  // The offset counts, so a number near the zero of a temperature has a size too.
  private sizeOf(next: number): number {
    return Math.max(Math.abs(next), Math.abs(this.offset));
  }

  /** What a step of one in the old unit is in the new unit. */
  get slope(): number {
    return this.up / this.down;
  }

  /** @returns the conversion from the new unit back to the old one. */
  invert(): Conversion {
    return new Conversion(this.to, this.from);
  }
}

/** How a number shows on a screen that asks for a unit. */
export interface Shown {
  /** The unit to write beside the number. */
  unit: string;
  /** Turns the recorded number into the shown one. Absent shows the recorded number. */
  conversion?: Conversion;
  /** True when the number cannot show in the unit that the screen asks for. */
  mismatched: boolean;
}

/**
 * @returns how a number recorded in one unit shows on a screen that asks for another.
 * An empty asked shows the recorded unit. An asked text that names no unit is only a
 * suffix, and so is any text beside a number whose unit nobody knows.
 */
export const show = (recorded: string, asked: string): Shown => {
  if (asked === "") return { unit: recorded, mismatched: false };
  const [from, to] = [find(recorded), find(asked)];
  if (from != null && from === to) return { unit: asked, mismatched: false };
  const conversion = Conversion.between(recorded, asked);
  if (conversion != null) return { unit: asked, conversion, mismatched: false };
  const mismatched =
    recorded !== "" && to != null && (from == null || differ(recorded, asked));
  return { unit: mismatched ? recorded : asked, mismatched };
};

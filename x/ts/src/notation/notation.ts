// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Notation } from "@/notation/types.gen";
import type { bounds } from "@/spatial";

/** The bounds of a display precision. A float64 holds about 17 significant digits. */
export const PRECISION_BOUNDS: bounds.Bounds = { lower: 0, upper: 17 };

// Returns the digits of the value's decimal form, and the exponent of the first digit.
// A number keeps fractionDigits digits after the first, or its shortest form when
// fractionDigits is undefined.
const decompose = (
  value: number | bigint,
  fractionDigits?: number,
): { sign: string; digits: string; exp: number } => {
  if (typeof value === "number") {
    const exponential = value.toExponential(fractionDigits);
    const e = exponential.indexOf("e");
    const mantissa = exponential.slice(0, e);
    const exp = exponential.slice(e + 1);
    const sign = mantissa.startsWith("-") ? "-" : "";
    return { sign, digits: mantissa.replace(/[-.]/g, ""), exp: Number(exp) };
  }
  const sign = value < 0n ? "-" : "";
  const magnitude = value.toString().slice(sign.length);
  return {
    sign,
    digits: magnitude.replace(/(?!^)0+$/, ""),
    exp: magnitude.length - 1,
  };
};

// Returns how many places past the first digit an engineering mantissa puts the
// decimal point.
const engineeringShift = (exp: number): number => ((exp % 3) + 3) % 3;

// Moves the decimal point in the digits, so no float rounding touches them. When
// precision is defined, the digits are padded or cut to precision places after it.
const placePoint = (
  { sign, digits, exp }: { sign: string; digits: string; exp: number },
  notation: Notation,
  precision?: number,
): string => {
  const shift = notation === "engineering" ? engineeringShift(exp) : 0;
  let all = digits;
  if (precision != null)
    all = digits.slice(0, shift + precision + 1).padEnd(shift + precision + 1, "0");
  const whole = all.slice(0, shift + 1).padEnd(shift + 1, "0");
  const fraction = all.slice(shift + 1);
  const mantissa = fraction.length > 0 ? `${whole}.${fraction}` : whole;
  return `${sign}${mantissa}ᴇ${exp - shift}`;
};

/**
 * Converts a number to a string representation with a specified precision and notation.
 *
 * @param value - The number to be converted.
 * @param precision - The number of decimal places to include in the output. Must be
 * between 0 and 20. When undefined, the output keeps every digit of the value.
 * @param notation - The notation to use for the conversion. Can be "standard",
 * "scientific", or "engineering".
 * @returns The string representation of the number.
 *
 * Edge cases:
 * - If the value is `NaN`, returns "NaN".
 * - If the value is `Infinity`, returns "∞".
 * - If the value is `-Infinity`, returns "-∞".
 * - Scientific and engineering output is renormalized after rounding so the mantissa
 *   stays in its canonical range (|m| < 10 for scientific, |m| < 1000 for engineering).
 *   For example, 9.999 at precision 1 in scientific renders as "1.0ᴇ1", not "10.0ᴇ0".
 *
 * Examples:
 *
 * ```typescript
 * stringifyNumber(1234.5678, 2, "standard"); // "1234.57"
 * stringifyNumber(1234.5678, 2, "scientific"); // "1.23ᴇ3"
 * stringifyNumber(1234.5678, 2, "engineering"); // "1.23ᴇ3"
 * stringifyNumber(0.0001234, 4, "standard"); // "0.0001"
 * stringifyNumber(0.0001234, 4, "scientific"); // "1.2340ᴇ-4"
 * stringifyNumber(0.0001234, 4, "engineering"); // "123.4000ᴇ-6"
 * stringifyNumber(NaN, 2, "standard"); // "NaN"
 * stringifyNumber(Infinity, 2, "standard"); // "∞"
 * stringifyNumber(-Infinity, 2, "standard"); // "-∞"
 * stringifyNumber(1234.5, undefined, "scientific"); // "1.2345ᴇ3"
 * stringifyNumber(2n ** 64n, undefined, "engineering"); // "18.446744073709551616ᴇ18"
 * ```
 */
export const stringifyNumber = (
  value: number | bigint,
  precision: number | undefined,
  notation: Notation,
): string => {
  if (Number.isNaN(value)) return "NaN";
  if (value === Infinity) return "∞";
  if (value === -Infinity) return "-∞";
  if (precision == null)
    return notation === "standard"
      ? value.toString()
      : placePoint(decompose(value), notation);
  // Standard notation on bigint must preserve full integer precision; coercing through
  // Number() would quantize values above 2^53. All other branches are float-mantissa
  // truncated by definition, so coercing bigint to number is safe.
  if (typeof value === "bigint" && notation === "standard")
    return precision === 0 ? value.toString() : `${value}.${"0".repeat(precision)}`;
  if (typeof value === "bigint")
    return stringifyNumber(Number(value), precision, notation);
  if (notation === "standard") {
    const fixed = value.toFixed(precision);
    // A value that rounds to zero has no sign, so noise near zero does not flicker one.
    return fixed[0] === "-" && Number(fixed) === 0 ? fixed.slice(1) : fixed;
  }
  // toExponential rounds the exact value. Rounding can carry the value to the next
  // power of ten, so the digits are placed by the exponent after rounding: 9.999 at
  // precision 1 in scientific becomes "1.0ᴇ1", not "10.0ᴇ0".
  // The shift comes from the finest rounding any shift needs. When that rounding
  // carries, each coarser one carries too, so the padded digits are exact zeros.
  const extra =
    notation === "engineering"
      ? engineeringShift(decompose(value, precision + 2).exp)
      : 0;
  return placePoint(decompose(value, precision + extra), notation, precision);
};

/**
 * Converts a string that stringifyNumber wrote back to a number. A bigint comes back as
 * the nearest number.
 *
 * @param value - The string to convert.
 * @returns The number, or `NaN` when the string is not a number.
 */
export const parseNumber = (value: string): number =>
  Number(value.replace("ᴇ", "e").replace("∞", "Infinity"));

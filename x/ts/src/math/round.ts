// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { bounds } from "@/spatial";

const LARGE_SPAN_DECIMAL_PLACES = 2;
const MEDIUM_SPAN_DECIMAL_PLACES = 3;

// The number of additional decimal places to show past the precision of the span.
const EXTRA_DECIMAL_PLACES = 2;

const SIGNIFICANT_FIGURES = 5;
const MIN_SPAN_THRESHOLD = 1e-10;

/**
 * Intelligently rounds a number using span-based or significant figure logic. Designed
 * for UI display where floating-point noise needs to be cleaned up.
 * @param crude - Optional bounds or `[lower, upper]` couple. Uses span-based rounding
 * when span is significant, otherwise uses significant figures.
 * @returns The rounded number.
 */
export const smartRound = (value: number, crude?: bounds.Crude<number>): number => {
  if (Number.isNaN(value) || !Number.isFinite(value)) return value;
  const absValue = Math.abs(value);
  if (absValue === 0) return 0;
  let useSpanBased = false;
  let span = 0;
  if (crude != null) {
    const b = Array.isArray(crude) ? { lower: crude[0], upper: crude[1] } : crude;
    span = b.upper - b.lower;
    const spanRatio = span / absValue;
    useSpanBased = span > 0 && spanRatio > MIN_SPAN_THRESHOLD;
  }
  if (useSpanBased) {
    let decimalPlaces: number;
    if (span >= 1000) decimalPlaces = LARGE_SPAN_DECIMAL_PLACES;
    else if (span >= 1) decimalPlaces = MEDIUM_SPAN_DECIMAL_PLACES;
    else {
      const decimalPlacesInSpan = Math.ceil(-Math.log10(span));
      decimalPlaces = decimalPlacesInSpan + EXTRA_DECIMAL_PLACES;
    }
    return roundTo(value, decimalPlaces);
  }
  if (absValue >= 1000) return roundTo(value, LARGE_SPAN_DECIMAL_PLACES);
  if (absValue >= 1) return roundTo(value, MEDIUM_SPAN_DECIMAL_PLACES);
  const magnitude = Math.floor(Math.log10(absValue));
  return roundTo(value, SIGNIFICANT_FIGURES - magnitude - 1);
};

// The scaled value overflows when the value is too large to hold a fraction, or when it
// is so small that the multiplier itself overflows. Neither can be rounded.
const roundTo = (value: number, decimalPlaces: number): number => {
  const multiplier = 10 ** decimalPlaces;
  const scaled = value * multiplier;
  if (!Number.isFinite(scaled)) return value;
  return Math.round(scaled) / multiplier;
};

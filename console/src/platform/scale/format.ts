// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { notation } from "@synnaxlabs/x";

/** @returns the fraction digits that show a number with about four digits. */
export const digitsOf = (value: number): number =>
  Math.min(4, Math.max(0, 3 - Math.floor(Math.log10(Math.abs(value)))));

/** @returns a value with its unit, or alone when the unit is empty. */
export const format = (value: number, unit: string): string => {
  const text = notation.stringifyNumber(value, digitsOf(value), "standard");
  return unit === "" ? text : `${text} ${unit}`;
};

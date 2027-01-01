// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import * as z from "zod";

/** What a field asked its target for last. */
export interface Asked<V> {
  value: V;
  /** How many values the field has sent. A rise marks a new request for one value. */
  sends: number;
}

/** @returns the schema of an {@link Asked} that holds a value of the given schema. */
export const askedZ = <V extends z.ZodType>(value: V) =>
  z.object({ value, sends: z.number() });

// How far a measured number can be from what was asked, as a share of the change.
const TOLERANCE = 0.05;

/** What tells how close two numbers must be to agree. */
export interface AgreeOptions {
  /**
   * The number that the device reported when the command went out. Absent when nobody
   * knows it, such as after a reload.
   */
  from?: number;
  /** How many decimals the number that the device reports shows with. */
  precision?: number;
}

const round = (value: number, precision?: number): number =>
  precision == null ? value : Number(value.toFixed(precision));

/**
 * @returns whether a device reports what it was asked for. Two numbers agree when they
 * show the same, or when the device is within 5% of the change that was asked. The key
 * of an entry and a text agree only when they are equal.
 */
export const agree = <V extends number | string>(
  asked: V,
  reported: V,
  { from, precision }: AgreeOptions = {},
): boolean => {
  if (typeof asked !== "number" || typeof reported !== "number")
    return asked === reported;
  if (round(asked, precision) === round(reported, precision)) return true;
  if (from == null) return false;
  return Math.abs(reported - asked) <= TOLERANCE * Math.abs(asked - from);
};

/**
 * @returns whether a check follows the value that a device reports: it is what the
 * device was asked for, and it is not old.
 * @param asked - Null while nobody knows it, as while a person types another value.
 * @param reported - Null while the device reports nothing that asked can equal.
 */
export const showsCheck = <V extends number | string>(
  asked: V | null | undefined,
  reported: V | null | undefined,
  stale: boolean,
  options?: AgreeOptions,
): boolean =>
  asked != null && reported != null && !stale && agree(asked, reported, options);

/**
 * @returns whether a device that reported from when it was asked has moved toward what
 * it was asked for: a number by more than 5% of the change, and the key of an entry or
 * a text by any change.
 */
export const approaches = <V extends number | string>(
  asked: V,
  reported: V,
  from: V,
): boolean => {
  if (
    typeof asked !== "number" ||
    typeof reported !== "number" ||
    typeof from !== "number"
  )
    return reported !== from;
  const change = asked - from;
  return (reported - from) * Math.sign(change) > TOLERANCE * Math.abs(change);
};

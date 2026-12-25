// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { primitive } from "@/primitive";
import type { TimeSpan, TimeStamp } from "@/telem/time";

export type CrudeValueExtension<V extends NonNullable<primitive.Value>> = {
  value: V;
};

interface ValueTypes {
  bigint: bigint;
  number: number;
  string: string;
}

/** @returns true if value is an object whose `value` property is of the given type. */
export const isCrudeValueExtension = <T extends keyof ValueTypes>(
  value: unknown,
  type: T,
): value is CrudeValueExtension<ValueTypes[T]> =>
  value != null &&
  typeof value === "object" &&
  "value" in value &&
  // eslint-disable-next-line valid-typeof -- T limits type to typeof results.
  typeof value.value === type;

/**
 * ValueExtension is a utility class that can be extended to implement objects that
 * pseudo-extend a primitive value with additional functionality.
 */
export class ValueExtension<V extends NonNullable<primitive.Value>> {
  /** The underlying primitive value */
  protected readonly value: V;

  constructor(value: V) {
    this.value = value;
  }

  /** Overrides the JS default valueOf() function to return the primitive value. */
  valueOf(): V {
    return this.value;
  }

  /** Encodes only the primitive value during JSON stringification. */
  toJSON(): V {
    return this.value;
  }

  /** @returns a string representation of the item. */
  toString(): string {
    return this.value.toString();
  }
}

export type TelemValue =
  | number
  | bigint
  | string
  | boolean
  | Date
  | TimeStamp
  | TimeSpan
  | Uint8Array<ArrayBuffer>;

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { scale } from "@synnaxlabs/client";
import { DataType, payload } from "@synnaxlabs/x";

const NUMBERS: ReadonlySet<payload.Kind> = new Set(["float", "integer", "unsigned"]);

/** @returns whether a channel of the data type can hold scaled values. */
export const holdsScaled = (dataType: string): boolean => {
  const kind = payload.kindOf(dataType);
  return kind != null && NUMBERS.has(kind);
};

interface TypedInput {
  dataType: string;
  scale?: scale.Key;
  raw?: scale.RawReadings;
}

/**
 * @returns the data type of the channel that deploying creates for an input. A scaled
 * number gets float64, so the channel keeps its fraction.
 */
export const newChannelDataType = ({ dataType, scale }: TypedInput): string =>
  scale != null && holdsScaled(dataType) ? DataType.FLOAT64.toString() : dataType;

/**
 * @returns whether the form of an input shows its scaling. A deploy refuses a scale and
 * raw readings on an input that holds no numbers, so they show until the user removes
 * them.
 */
export const shows = ({ dataType, scale, raw }: TypedInput): boolean =>
  scale != null || raw != null || holdsScaled(dataType);

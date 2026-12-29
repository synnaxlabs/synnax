// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { scale } from "@synnaxlabs/client";
import { payload } from "@synnaxlabs/x";

/** @returns whether a channel of the data type can hold scaled values. */
export const holdsScaled = (dataType: string): boolean =>
  payload.isNumber(payload.kindOf(dataType));

/** The fields of a task input that decide its scaling. */
export interface TypedInput {
  /** Absent takes the type of the channel, or a float for a new one. */
  dataType?: string;
  scale?: scale.Key;
  raw?: scale.RawReadings;
}

/**
 * @returns whether the form of an input shows its scaling. A deploy refuses a scale and
 * raw readings on an input that holds no numbers, so they show until the user removes
 * them.
 */
export const shows = ({ dataType, scale, raw }: TypedInput): boolean =>
  scale != null || raw != null || dataType == null || holdsScaled(dataType);

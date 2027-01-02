// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnitKey } from "@/channel/types.gen";

/** The entry of a channel's units for the samples from before it had a unit. */
export const UNLABELED_UNIT: UnitKey = 0;

/** The unit that a program names for a channel whose unit it ignores. */
export const IGNORED_UNIT: UnitKey = 65535;

/**
 * @param units - The units that a channel has had.
 * @returns every entry with the unit.
 */
export const findUnits = (units: Record<UnitKey, string>, unit: string): UnitKey[] =>
  Object.keys({ [UNLABELED_UNIT]: "", ...units })
    .map(Number)
    .filter((key) => (units[key] ?? "") === unit);

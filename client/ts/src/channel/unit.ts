// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { math } from "@synnaxlabs/x";

import type { UnitKey } from "@/channel/types.gen";

/** The entry of a channel's units for the samples from before it had a unit. */
export const UNLABELED_UNIT: UnitKey = 0;
/** The entry of a channel's units for the samples whose unit a repair lost. */
export const LOST_UNIT: UnitKey = math.MAX_UINT16;

const entries = (units: Record<UnitKey, string>): [UnitKey, string][] =>
  Object.entries({ [UNLABELED_UNIT]: "", ...units })
    .map(([key, unit]): [UnitKey, string] => [Number(key), unit])
    .filter(([key]) => key !== LOST_UNIT);

/**
 * @param units - The units that a channel has had.
 * @returns the entry with the unit that new samples of the channel take, or null when
 * no entry has it. The entry of the samples with a lost unit never counts.
 */
export const findUnit = (
  units: Record<UnitKey, string>,
  unit: string,
): UnitKey | null => {
  const keys = entries(units).filter(([, text]) => text === unit);
  return keys.length === 0 ? null : Math.max(...keys.map(([key]) => key));
};

/** @returns the entry that a new unit of a channel takes. */
export const nextUnit = (units: Record<UnitKey, string>): UnitKey =>
  Math.max(...entries(units).map(([key]) => key)) + 1;

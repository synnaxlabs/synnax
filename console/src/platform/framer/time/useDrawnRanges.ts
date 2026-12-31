// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ranger } from "@synnaxlabs/client";
import { Color, Ranger } from "@synnaxlabs/pluto";
import { color } from "@synnaxlabs/x";

import type { SavedData } from "@/platform/saved-data";

/**
 * @returns the ranges as the timeline draws them, without the deleted ones. Undefined
 * until they load.
 */
export const useDrawnRanges = (
  keys: ranger.Key[],
): SavedData.DrawnRange[] | undefined => {
  const ranges = Ranger.useResultMultiple({ keys }).data;
  const colors = Color.useValues(ranges?.map((r) => r.color) ?? []);
  return ranges?.map(({ key, name, timeRange }, i) => {
    const value = colors[i];
    const hex = value == null ? undefined : color.hex(value);
    return { key, name, timeRange, color: hex };
  });
};

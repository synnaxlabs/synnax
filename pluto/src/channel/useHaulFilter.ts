// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { query } from "@synnaxlabs/client";
import type { Haul } from "@synnaxlabs/lyra/haul";
import type { CrudeDataType } from "@synnaxlabs/x";

import { filterHaulItems, type HaulItem } from "@/channel/types";
import { Synnax } from "@/synnax";

/**
 * A drop cannot wait for a fetch, so the filter reads each data type from the cache. A
 * channel that the cache does not hold passes.
 *
 * @returns a filter for the channel items of a drag. It leaves out the channels with a
 * data type in excluded.
 */
export const useHaulFilter = (
  excluded: CrudeDataType[],
): ((items: Haul.Item[]) => HaulItem[]) => {
  const client = Synnax.use();
  return (items) =>
    filterHaulItems(items).filter(({ key }) => {
      const ch = client?.channels.watch(key).getCached();
      return !query.isLive(ch) || !excluded.some((t) => ch.dataType.equals(t));
    });
};

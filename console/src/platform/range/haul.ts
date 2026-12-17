// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ranger, resource } from "@synnaxlabs/client";
import type { Haul } from "@synnaxlabs/lyra/haul";
import { Mosaic, Ranger } from "@synnaxlabs/pluto";

/**
 * @returns the items a dragged range carries: one a plot adds as a range, and one the
 * layout opens as the range's tab where no plot takes the drop.
 */
export const createHaulItems = (range: ranger.Payload): Haul.Item[] => [
  Ranger.createHaulItem(range),
  Mosaic.createTabCreateHaulItem(resource.idToString(ranger.resourceID(range.key)), {
    yielding: true,
  }),
];

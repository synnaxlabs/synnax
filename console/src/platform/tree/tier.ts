// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { project } from "@synnaxlabs/client";
import { context } from "@synnaxlabs/lyra/context";
import type { Haul } from "@synnaxlabs/lyra/haul";

import type { Dropped } from "@/platform/tree/item";

/** A tier of records: a project, or null for Global, the records in no project. */
export type Tier = project.Key | null;

/** Returns the tier of the part that holds the tree, or undefined outside a part. */
const [TierContext, useTier] = context.create<Tier | undefined>({
  displayName: "Tree.TierContext",
  defaultValue: undefined,
});

export { TierContext, useTier };

const HAUL_TYPE = "tree_tier";

interface HaulData {
  tier: Tier;
  moved: Dropped[];
}

interface HaulItem extends Haul.Item<typeof HAUL_TYPE, string, HaulData> {}

/**
 * Returns the haul item that carries what a drag takes out of the tree of a tier. The
 * tree of another tier does not show those items, so it reads them from here.
 */
export const createHaulItem = (tier: Tier, moved: Dropped[]): HaulItem => ({
  key: tier ?? "",
  type: HAUL_TYPE,
  data: { tier, moved },
});

const isHaulItem = (item: Haul.Item): item is HaulItem => item.type === HAUL_TYPE;

/** Returns what the drag moves into tier from another one, or null when it does not. */
export const movedInto = (
  tier: Tier | undefined,
  items: Haul.Item[],
): Dropped[] | null => {
  const item = items.find(isHaulItem);
  if (item == null || tier === undefined || item.data.tier === tier) return null;
  return item.data.moved;
};

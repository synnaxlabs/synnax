// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { TreeState } from "@/platform/tree/types";

/**
 * Returns the key of the nearest shown node that holds every one of the keys, or
 * undefined when one of them does not show.
 */
export const getCommonParent = (
  { getParent }: Pick<TreeState, "getParent">,
  keys: string[],
): string | undefined => {
  const chains = keys.map((key) => {
    const chain = new Set<string>();
    for (let parent = getParent(key); parent != null; parent = getParent(parent))
      chain.add(parent);
    return chain;
  });
  if (chains.length === 0) return undefined;
  return [...chains[0]].find((key) => chains.every((chain) => chain.has(key)));
};

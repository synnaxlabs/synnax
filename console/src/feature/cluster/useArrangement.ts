// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useMemoDeepEqual } from "@synnaxlabs/lyra/memo";

import { arrange, type Edge, type Picture } from "@/feature/cluster/layout";

/**
 * Arranges the Cores again only when they, their links, or the shape change. It is its
 * own hook so that the compiler does not also tie this slow step to each new reading.
 */
export const useArrangement = (
  count: number,
  edges: Edge[],
  shape: number,
): Picture => {
  const params = useMemoDeepEqual({ count, edges, shape });
  return arrange(params.count, params.edges, params.shape);
};

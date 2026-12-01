// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { context } from "@synnaxlabs/lyra/context";

/** Occupied holds, by node key, the keys of the handles that hold a pipe. */
type Occupied = ReadonlyMap<string, ReadonlySet<string>>;

const [Context, useContext] = context.create<Occupied>({
  defaultValue: new Map(),
  displayName: "Handle.Context",
});

/** OccupiedProvider tells each handle whether a pipe holds it. */
export const OccupiedProvider = Context;

/** occupiedOf returns the handles that the pipes hold. */
export const occupiedOf = (
  pipes: Pick<schematic.Edge, "source" | "target">[],
): Occupied => {
  const out = new Map<string, Set<string>>();
  for (const { source, target } of pipes)
    for (const { node, param } of [source, target]) {
      const params = out.get(node);
      if (params == null) out.set(node, new Set([param]));
      else params.add(param);
    }
  return out;
};

/** useOccupied returns true when a pipe holds the handle of the node. */
export const useOccupied = (node: string | null, param: string): boolean => {
  const occupied = useContext();
  return node != null && occupied.get(node)?.has(param) === true;
};

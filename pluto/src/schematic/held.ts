// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { useMemoDeepEqual } from "@synnaxlabs/lyra/memo";

import { Edge } from "@/schematic/edge";
import { Node } from "@/schematic/node";

// Bends change on each frame of a drag. A port keeps its line until an end or a
// tube changes.
export const useOccupiedPorts = (
  edges: readonly schematic.Edge[],
): ReturnType<typeof Node.Handle.occupiedOf> => {
  const held = useMemoDeepEqual(
    edges.map(({ key, source, target, config }): Node.Handle.HeldLine => {
      const spec = Edge.resolveSpec(config.variant);
      if (!Edge.tubular(spec.draw)) return { key, source, target };
      const width = Edge.Lines.widthOf(spec.draw, config.strokeWidth);
      if (spec.draw !== "jacketed") return { key, source, target, tube: { width } };
      const inner = Edge.Lines.tubeWidth(config.strokeWidth);
      return { key, source, target, tube: { width, inner } };
    }),
  );
  return Node.Handle.occupiedOf(held);
};

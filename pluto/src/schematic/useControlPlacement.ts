// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, xy } from "@synnaxlabs/x";
import { useReactFlowStoreApi } from "@xyflow/react";
import type { RefObject } from "react";

import { type Body, usePlacement } from "@/schematic/control/usePlacement";
import { Edge } from "@/schematic/edge";
import type { Keepout } from "@/schematic/keepout";
import { Node } from "@/schematic/node";
import { rect } from "@/schematic/rect";
import { Diagram } from "@/vis/diagram";

/**
 * useControlPlacement keeps the control icons clear of what the diagram draws. An item
 * of edits changes only when a person edits the diagram.
 */
export const useControlPlacement = (
  lines: Edge.Lines.Store,
  keepouts: Keepout.Store,
  configsRef: RefObject<ReadonlyMap<string, unknown>>,
  editsRef: RefObject<readonly unknown[]>,
): void => {
  const { nodesStore } = useReactFlowStoreApi();
  usePlacement({
    read: () => {
      const bodies: Body[] = [];
      for (const node of nodesStore.getState().nodeLookup.values()) {
        const config = configsRef.current.get(node.id) as Node.Config | undefined;
        if (config == null) continue;
        const origin = node.internals.positionAbsolute;
        const parts = keepouts.get().get(node.id) ?? [];
        bodies.push({
          key: node.id,
          origin,
          box: box.construct(xy.ZERO, box.dims(Diagram.internalNodeBox(node))),
          through: Node.routingOf(config) === "through",
          readout: keepouts.readouts().get(node.id),
          side: Node.iconSideOf(config),
          icon: keepouts.icons().get(node.id),
          texts: parts.filter((p) => !p.drawing).map((p) => p.box),
          drawing: parts.find((p) => p.drawing)?.box,
        });
      }
      const drawn = lines.get();
      return {
        bodies,
        drawing: [...editsRef.current, keepouts.refits()],
        lines: {
          texts: drawn.flatMap(({ labels }) => labels.map(Edge.Lines.areaOf)),
          shapes: drawn.flatMap(({ points, width }) => rect.ofLine(points, width)),
        },
      };
    },
    subscribe: (onChange) => {
      const destructors = [
        lines.subscribeCommit(onChange),
        keepouts.subscribeItems(onChange),
      ];
      return () => {
        for (const u of destructors) u();
      };
    },
  });
};

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { location } from "@synnaxlabs/x";
import { useNodeId, useReactFlowStoreApi } from "@xyflow/react";
import {
  type PropsWithChildren,
  type ReactElement,
  useLayoutEffect,
  useRef,
} from "react";

import { OccupiedContext, useOccupied } from "@/schematic/node/common/handle/occupied";

export interface BoundaryProps extends PropsWithChildren<{}> {
  orientation: location.Outer;
  refreshDeps?: unknown;
}

export const Boundary = ({
  orientation,
  refreshDeps,
  children,
}: BoundaryProps): ReactElement | null => {
  // Outside a React Flow node, as in a symbol preview, the handles have no node.
  const nodeID = useNodeId();
  if (nodeID == null) return null;
  return (
    <Refresh nodeID={nodeID} orientation={orientation} refreshDeps={refreshDeps}>
      {children}
    </Refresh>
  );
};

interface RefreshProps extends BoundaryProps {
  nodeID: string;
}

const Refresh = ({
  nodeID,
  orientation,
  refreshDeps,
  children,
}: RefreshProps): ReactElement => {
  useRefresh(nodeID, refreshDeps, orientation);
  const occupied = useOccupied(nodeID);
  return <OccupiedContext value={occupied}>{children}</OccupiedContext>;
};

// React Flow measures on resize. A port can move inside a fixed frame, and waiting
// for its next animation frame leaves pipes one move behind the pointer.
export const useRefresh = (
  nodeKey: string,
  layout: unknown,
  orientation?: location.Outer,
): void => {
  const { optionsStore } = useReactFlowStoreApi();
  const previous = useRef({ layout, orientation });
  useLayoutEffect(() => {
    if (
      Object.is(previous.current.layout, layout) &&
      previous.current.orientation === orientation
    )
      return;
    previous.current = { layout, orientation };
    const { domNode, updateNodeInternals } = optionsStore.getState();
    const nodeElement = domNode?.querySelector<HTMLDivElement>(
      `.react-flow__node[data-id="${nodeKey}"]`,
    );
    if (nodeElement == null) return;
    updateNodeInternals(
      new Map([[nodeKey, { id: nodeKey, nodeElement, force: true }]]),
      {
        triggerFitView: false,
      },
    );
  }, [layout, orientation, nodeKey, optionsStore]);
};

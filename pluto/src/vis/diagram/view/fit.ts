// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, type xy } from "@synnaxlabs/x";
import {
  getViewportForBounds,
  useNodesInitialized,
  useReactFlow,
  useReactFlowStoreApi,
} from "@xyflow/react";
import { useEffect, useRef } from "react";

import type { diagram } from "@/vis/diagram/aether";
import { selectNodesScreenBounds } from "@/vis/diagram/util";

export interface FitOptions extends diagram.FitViewOptions {
  /** Fits the selected nodes and edges, or every node when nothing is selected. */
  selected?: boolean;
}

/**
 * Returns a replacement for React Flow's fitView that fits the viewport around
 * everything the nodes render, not just their measured boxes, so content placed
 * outside a node (a label) stays in view. Options follow React Flow's fitView.
 */
export const useFit = (): ((options?: FitOptions) => void) => {
  const { optionsStore, viewportStore } = useReactFlowStoreApi();
  const { screenToFlowPosition, setViewport } = useReactFlow();
  return (options?: FitOptions) => {
    const { domNode, minZoom, maxZoom } = optionsStore.getState();
    const { width, height } = viewportStore.getState();
    if (domNode == null) return;
    const screen =
      (options?.selected === true ? selectNodesScreenBounds(domNode, true) : null) ??
      selectNodesScreenBounds(domNode);
    if (screen == null) return;
    const toFlow = (p: xy.XY) => screenToFlowPosition(p, { snapToGrid: false });
    const min = toFlow(box.topLeft(screen));
    const max = toFlow(box.bottomRight(screen));
    const bounds = {
      x: min.x,
      y: min.y,
      width: max.x - min.x,
      height: max.y - min.y,
    };
    const viewport = getViewportForBounds(
      bounds,
      width,
      height,
      options?.minZoom ?? minZoom,
      options?.maxZoom ?? maxZoom,
      options?.padding ?? "4.5%",
    );
    void setViewport(viewport, options);
  };
};

/**
 * Fits the view once per mount while enabled, deferred until React Flow has measured
 * the nodes, so a diagram that mounts empty still fits when its first nodes arrive.
 * Disabling resets the fit, so the next enable fits again.
 */
export const useInitialFit = (
  enabled: boolean,
  options?: diagram.FitViewOptions,
): void => {
  const fitView = useFit();
  const nodesInitialized = useNodesInitialized();
  const done = useRef(false);
  useEffect(() => {
    if (!enabled) {
      done.current = false;
      return;
    }
    if (done.current || !nodesInitialized) return;
    done.current = true;
    fitView(options);
  }, [enabled, nodesInitialized, fitView, options]);
};

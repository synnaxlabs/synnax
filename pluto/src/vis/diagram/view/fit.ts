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
  /** Fits only the selected nodes and edges. */
  selected?: boolean;
}

// An inset that covers a whole axis leaves no room to fit into, so the fit ignores it.
const axisInset = (size: number, start = 0, end = 0): [number, number] =>
  size - start - end > 0 ? [start, end] : [0, 0];

/**
 * Returns a replacement for React Flow's fitView that fits the viewport around
 * everything the nodes render, not just their measured boxes, so content placed
 * outside a node (a label) stays in view. Options follow React Flow's fitView, and the
 * fit stays inside the zoom range of the diagram. The function returns false when there
 * is nothing to fit.
 */
export const useFit = (): ((options?: FitOptions) => boolean) => {
  const { optionsStore, viewportStore } = useReactFlowStoreApi();
  const { screenToFlowPosition, setViewport } = useReactFlow();
  return (options?: FitOptions) => {
    const { domNode, minZoom, maxZoom } = optionsStore.getState();
    const { width, height } = viewportStore.getState();
    const inset = options?.inset ?? {};
    const [left, right] = axisInset(width, inset.left, inset.right);
    const [top, bottom] = axisInset(height, inset.top, inset.bottom);
    if (domNode == null) return false;
    const screen = selectNodesScreenBounds(domNode, options?.selected);
    if (screen == null) return false;
    const toFlow = (p: xy.XY) => screenToFlowPosition(p, { snapToGrid: false });
    const min = toFlow(box.topLeft(screen));
    const max = toFlow(box.bottomRight(screen));
    const bounds = {
      x: min.x,
      y: min.y,
      width: max.x - min.x,
      height: max.y - min.y,
    };
    // React Flow limits the zoom of a gesture to its range, but not of setViewport.
    const viewport = getViewportForBounds(
      bounds,
      width - left - right,
      height - top - bottom,
      Math.max(options?.minZoom ?? minZoom, minZoom),
      Math.min(options?.maxZoom ?? maxZoom, maxZoom),
      options?.padding ?? "4.5%",
    );
    void setViewport(
      { ...viewport, x: viewport.x + left, y: viewport.y + top },
      options,
    );
    return true;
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

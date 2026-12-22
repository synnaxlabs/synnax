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
import { useFittedContext } from "@/vis/diagram/view/FitProvider";

export interface FitOptions extends diagram.FitViewOptions {
  /** Fits only the selected nodes and edges. */
  selected?: boolean;
}

/**
 * @returns a function that tells whether the diagram changed size since the last fit of
 * all its contents and still shows the view of that fit, so nobody has panned or zoomed.
 */
export const useIsFitStale = (): (() => boolean) => {
  const fittedRef = useFittedContext();
  const { viewportStore } = useReactFlowStoreApi();
  return () => {
    if (fittedRef?.current == null) return false;
    const { current } = fittedRef;
    const {
      width,
      height,
      transform: [x, y, zoom],
    } = viewportStore.getState();
    if (x !== current.x || y !== current.y || zoom !== current.zoom) return false;
    return width !== current.width || height !== current.height;
  };
};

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
  const fittedRef = useFittedContext();
  return (options?: FitOptions) => {
    const { domNode, minZoom, maxZoom } = optionsStore.getState();
    const { width, height } = viewportStore.getState();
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
      width,
      height,
      Math.max(options?.minZoom ?? minZoom, minZoom),
      Math.min(options?.maxZoom ?? maxZoom, maxZoom),
      options?.padding ?? "4.5%",
    );
    if (fittedRef != null && options?.selected !== true)
      fittedRef.current = { ...viewport, width, height };
    void setViewport(viewport, options);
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

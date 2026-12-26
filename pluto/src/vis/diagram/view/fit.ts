// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, type dimensions, xy } from "@synnaxlabs/x";
import {
  getViewportForBounds,
  useNodesInitialized,
  useReactFlow,
  useReactFlowStoreApi,
  type Viewport,
} from "@xyflow/react";
import { useEffect, useRef } from "react";

import type { diagram } from "@/vis/diagram/aether";
import { selectNodesScreenBounds } from "@/vis/diagram/util";
import { useFittedContext } from "@/vis/diagram/view/FitProvider";

export interface FitOptions extends diagram.FitViewOptions {
  /** Fits only the selected nodes and edges. */
  selected?: boolean;
}

const isAt = (fitted: Viewport, { x, y, zoom }: Viewport): boolean =>
  fitted.x === x && fitted.y === y && fitted.zoom === zoom;

/** @returns a function that tells whether a view is the one where the last fit of all
 * the contents of the diagram ends. */
export const useIsFitted = (): ((viewport: Viewport) => boolean) => {
  const fittedRef = useFittedContext();
  return (viewport) => fittedRef?.current != null && isAt(fittedRef.current, viewport);
};

/**
 * @returns a function that tells whether the diagram changed size since the last fit of
 * all its contents and still shows the view of that fit, with no pan or zoom since.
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
    if (!isAt(current, { x, y, zoom })) return false;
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

// The space, in screen pixels, that a revealed selection keeps to the edge.
const CLEARANCE = 24;

// How long the pan to a hidden selection takes, in milliseconds.
const REVEAL_DURATION = 150;

// The shortest pan along one axis that shows the end of an item again after the size
// shrinks over it. The contents keep their distance to the top left corner, so a resize
// hides nothing past the left or top edge.
const panOf = (end: number, before: number, size: number): number =>
  size < before && end > size ? size - CLEARANCE - end : 0;

/**
 * @returns a function to call after every change of the diagram's size. While enabled,
 * when the change hides an item of the selection, it pans the least distance that shows
 * the selection again, at the same zoom. A selection too large for the diagram stays
 * where it is.
 */
export const useReveal = (enabled: boolean): (() => void) => {
  const { optionsStore, viewportStore } = useReactFlowStoreApi();
  const { setViewport } = useReactFlow();
  const fittedRef = useFittedContext();
  const sizeRef = useRef<dimensions.Dimensions | null>(null);
  // The view that a running pan goes to.
  const panRef = useRef<Viewport | null>(null);
  return () => {
    const { domNode } = optionsStore.getState();
    if (domNode == null) return;
    const {
      width,
      height,
      transform: [x, y, zoom],
    } = viewportStore.getState();
    const before = sizeRef.current ?? fittedRef?.current;
    sizeRef.current = { width, height };
    if (!enabled || before == null) return;
    const screen = selectNodesScreenBounds(domNode, true);
    if (screen == null) return;
    // A resize during a pan starts from the view that the pan goes to.
    const from = panRef.current ?? { x, y, zoom };
    const origin = xy.translate(
      box.topLeft(domNode.getBoundingClientRect()),
      xy.sub({ x, y }, from),
    );
    const min = xy.sub(box.topLeft(screen), origin);
    const max = xy.sub(box.bottomRight(screen), origin);
    const shown =
      max.x > 0 && max.y > 0 && min.x < before.width && min.y < before.height;
    const fits =
      max.x - min.x <= width - 2 * CLEARANCE && max.y - min.y <= height - 2 * CLEARANCE;
    if (!shown || !fits) return;
    const by = {
      x: panOf(max.x, before.width, width),
      y: panOf(max.y, before.height, height),
    };
    if (xy.equals(by, xy.ZERO)) return;
    const to = { x: from.x + by.x, y: from.y + by.y, zoom };
    // The person did not move the view, so a fit still holds and is out of date.
    const fitted = fittedRef?.current;
    if (fittedRef != null && fitted != null && isAt(fitted, { ...from, zoom }))
      fittedRef.current = { ...to, width: 0, height: 0 };
    panRef.current = to;
    // The smooth default zooms out and in again on the way.
    const options = { duration: REVEAL_DURATION, interpolate: "linear" } as const;
    void setViewport(to, options).then(() => {
      if (panRef.current === to) panRef.current = null;
    });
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

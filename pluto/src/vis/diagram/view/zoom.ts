// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Triggers } from "@synnaxlabs/lyra/triggers";
import { useReactFlow } from "@xyflow/react";
import { useRef } from "react";

import { diagram } from "@/vis/diagram/aether";
import { useFit } from "@/vis/diagram/view/fit";

// The zoom levels that zooming in and out steps through, as a browser does.
const ZOOM_STOPS = [
  0.25, 0.33, 0.5, 0.67, 0.75, 0.8, 0.9, 1, 1.1, 1.25, 1.5, 1.75, 2, 2.5, 3, 4,
];

// The most that zoom to selection zooms in.
const SELECTION_MAX_ZOOM = 2;

const DURATION = 200;

// A zoom within this ratio of a stop counts as on the stop.
const STOP_TOLERANCE = 0.01;

// The next zoom stop past zoom in the direction of sign, or undefined when no stop is
// left.
const stepZoom = (zoom: number, sign: 1 | -1): number | undefined =>
  sign > 0
    ? ZOOM_STOPS.find((s) => s > zoom * (1 + STOP_TOLERANCE))
    : ZOOM_STOPS.findLast((s) => s < zoom * (1 - STOP_TOLERANCE));

export type ZoomCommand = "in" | "out" | "fit" | "selection" | "actual";

/**
 * The keys of each zoom command. Menus show the first. As in a browser, Shift with = or
 * - zooms too, so Control and + zooms in.
 */
export const ZOOM_TRIGGERS: Record<ZoomCommand, Triggers.Trigger[]> = {
  in: [
    ["Control", "Equal"],
    ["Control", "Shift", "Equal"],
  ],
  out: [
    ["Control", "Minus"],
    ["Control", "Shift", "Minus"],
  ],
  fit: [["Shift", "1"]],
  selection: [["Shift", "2"]],
  actual: [["Shift", "0"]],
};

/**
 * @returns a function that zooms the diagram. In and out step through the zoom stops,
 * from the stop a running step goes to. Fit fits with fitViewOptions, selection fits
 * the selection up to 200% or does a fit when nothing is selected, and actual goes to
 * 100%.
 */
export const useZoom = (
  fitViewOptions: diagram.FitViewOptions = diagram.FIT_VIEW_OPTIONS,
): ((command: ZoomCommand) => void) => {
  const fit = useFit();
  const { getZoom, zoomTo } = useReactFlow();
  // The stop a running step goes to. The step ends when it gets there or when another
  // change to the view stops it.
  const target = useRef<{ zoom: number } | null>(null);
  const step = (sign: 1 | -1): void => {
    const next = stepZoom(target.current?.zoom ?? getZoom(), sign);
    if (next == null) return;
    const running = { zoom: next };
    target.current = running;
    void zoomTo(next, { duration: DURATION }).then(() => {
      if (target.current === running) target.current = null;
    });
  };
  return (command) => {
    const options = { ...fitViewOptions, duration: DURATION };
    switch (command) {
      case "in":
        return step(1);
      case "out":
        return step(-1);
      case "fit":
        return void fit(options);
      case "selection":
        if (!fit({ ...options, maxZoom: SELECTION_MAX_ZOOM, selected: true }))
          fit(options);
        return;
      case "actual":
        return void zoomTo(1, { duration: DURATION });
    }
  };
};

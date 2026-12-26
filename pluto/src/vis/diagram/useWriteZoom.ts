// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useDebouncedCallback } from "@synnaxlabs/lyra/hooks";
import { TimeSpan } from "@synnaxlabs/x";
import { type RefObject, useRef } from "react";

import { CSS } from "@/css";

/**
 * Marks an element that gets each step of a zoom, with everything inside it. Use it on
 * what a person can see and that keeps its size on screen.
 */
export const LIVE_ZOOM_CLASS = CSS.BE("diagram", "live-zoom");

const ZOOM = CSS.variable("diagram-zoom");
const HANDLE_SCALE = CSS.variable("diagram-handle-scale");

// The handles of a node show while the pointer is on it.
const LIVE = `.${LIVE_ZOOM_CLASS}, .react-flow__node:hover`;

// Longer than the time between two steps of a wheel.
const SETTLE = TimeSpan.milliseconds(100);

// Handles keep their size on screen up to 100% and grow with the square root of the
// zoom above it, so they stay easy to see and hit when zoomed in.
const handleScale = (zoom: number): number =>
  zoom <= 1 ? 1 / zoom : 1 / Math.sqrt(zoom);

const write = ({ style }: HTMLElement, zoom: number): void => {
  style.setProperty(ZOOM, `${zoom}`);
  style.setProperty(HANDLE_SCALE, `${handleScale(zoom)}`);
};

const clear = ({ style }: HTMLElement): void => {
  style.removeProperty(ZOOM);
  style.removeProperty(HANDLE_SCALE);
};

/**
 * @returns a function that gives the zoom to the CSS of the diagram. A write to the
 * root makes the browser compute the style of every item again, so during a zoom only
 * the live elements get each step. The root gets the last one, at once when `last` says
 * that no step follows.
 */
export const useWriteZoom = (
  rootRef: RefObject<HTMLElement | null>,
): ((zoom: number, last: boolean) => void) => {
  const written = useRef<{ root: HTMLElement; zoom: number } | null>(null);
  const live = useRef(new Set<HTMLElement>());
  const settle = useDebouncedCallback(
    (root: HTMLElement, zoom: number) => {
      write(root, zoom);
      live.current.forEach(clear);
      live.current.clear();
    },
    SETTLE,
    [],
  );
  return (zoom, last) => {
    const root = rootRef.current;
    if (root == null) return;
    const prev = written.current;
    if (prev?.root === root && prev.zoom === zoom) return;
    written.current = { root, zoom };
    // A new root has no value yet.
    if (prev?.root !== root || root.matches(LIVE)) write(root, zoom);
    root.querySelectorAll<HTMLElement>(LIVE).forEach((el) => {
      write(el, zoom);
      live.current.add(el);
    });
    settle(root, zoom);
    if (last) settle.flush();
  };
};

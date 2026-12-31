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
import { type RefObject, useState } from "react";

import { CSS } from "@/css";

/**
 * Marks an element whose CSS reads the zoom, or holds the elements whose CSS does. No
 * other element of the diagram has the zoom.
 */
export const ZOOM_CLASS = CSS.BE("diagram", "zoom");

/**
 * Marks one that gets each step of a zoom. Use it on what a person can see and that
 * keeps its size on screen. On the root, each marked element gets each step.
 */
export const LIVE_ZOOM_CLASS = CSS.BE("diagram", "live-zoom");

const ZOOM = CSS.variable("diagram-zoom");
const HANDLE_SCALE = CSS.variable("diagram-handle-scale");

const MARKED = `.${ZOOM_CLASS}, .${LIVE_ZOOM_CLASS}`;
// The handles of a node show while the pointer is on it.
const LIVE = `.${LIVE_ZOOM_CLASS}, .react-flow__node:hover .${ZOOM_CLASS}`;

// Longer than the time between two steps of a wheel.
const SETTLE = TimeSpan.milliseconds(100);

// Handles keep their size on screen up to 100% and grow with the square root of the
// zoom above it, so they stay easy to see and hit when zoomed in.
const handleScale = (zoom: number): number =>
  zoom <= 1 ? 1 / zoom : 1 / Math.sqrt(zoom);

/** Writer gives the zoom to the marked elements inside the root of a diagram. */
class Writer {
  private root: HTMLElement | null = null;
  private zoom = 1;
  // An element that mounts after a write has no value yet.
  private readonly mounts = new MutationObserver((records) =>
    records.forEach(({ addedNodes }) =>
      addedNodes.forEach((node) => {
        if (!(node instanceof Element)) return;
        if (node.matches(MARKED)) this.write(node);
        this.writeInside(node, MARKED);
      }),
    ),
  );

  /** step takes the zoom of one step, and returns whether it changed. */
  step(root: HTMLElement, zoom: number): boolean {
    const mounted = this.root !== root;
    if (!mounted && this.zoom === zoom) return false;
    this.root = root;
    this.zoom = zoom;
    if (mounted) {
      this.mounts.disconnect();
      this.mounts.observe(root, { childList: true, subtree: true });
    }
    const all = mounted || root.classList.contains(LIVE_ZOOM_CLASS);
    this.writeInside(root, all ? MARKED : LIVE);
    return true;
  }

  get magnified(): boolean {
    return this.zoom > 1;
  }

  /** settle gives the last step to the elements that are not live. */
  settle(): void {
    if (this.root != null) this.writeInside(this.root, MARKED);
  }

  private writeInside(parent: Element, selector: string): void {
    parent.querySelectorAll(selector).forEach((el) => this.write(el));
  }

  private write(el: Element): void {
    if (!(el instanceof HTMLElement || el instanceof SVGElement)) return;
    const zoom = `${this.zoom}`;
    if (el.style.getPropertyValue(ZOOM) === zoom) return;
    el.style.setProperty(ZOOM, zoom);
    el.style.setProperty(HANDLE_SCALE, `${handleScale(this.zoom)}`);
  }
}

export interface UseWriteZoomReturn {
  /** magnified is true once a zoom ends above 100%. */
  magnified: boolean;
  /**
   * writeZoom gives the zoom to the CSS of the diagram. A write to the root makes the
   * browser compute the style of every item again, so each marked element gets its own.
   * During a zoom only the live ones get each step. The rest get the last one, at once
   * when `last` says that no step follows.
   */
  writeZoom: (zoom: number, last: boolean) => void;
}

export const useWriteZoom = (
  rootRef: RefObject<HTMLElement | null>,
): UseWriteZoomReturn => {
  const [writer] = useState(() => new Writer());
  const [magnified, setMagnified] = useState(false);
  const settle = useDebouncedCallback(
    () => {
      writer.settle();
      setMagnified(writer.magnified);
    },
    SETTLE,
    [writer],
  );
  const writeZoom = (zoom: number, last: boolean): void => {
    const root = rootRef.current;
    if (root == null || !writer.step(root, zoom)) return;
    settle();
    if (last) settle.flush();
  };
  return { magnified, writeZoom };
};

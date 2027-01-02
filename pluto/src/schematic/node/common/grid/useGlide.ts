// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { prefersReducedMotion } from "@synnaxlabs/lyra/util";
import { xy } from "@synnaxlabs/x";
import { useEffect, useRef, useState } from "react";

/** Offsets is how far each item draws from its place, by the key of the item. */
export type Offsets = ReadonlyMap<string, xy.XY>;

const NONE: Offsets = new Map();
const DURATION_MS = 150;

const between = (from: Offsets, to: Offsets, at: number): Offsets => {
  const eased = 1 - (1 - at) ** 3;
  const next = new Map<string, xy.XY>();
  for (const key of new Set([...from.keys(), ...to.keys()]))
    next.set(key, xy.lerp(from.get(key) ?? xy.ZERO, to.get(key) ?? xy.ZERO, eased));
  return next;
};

export interface UseGlideReturn {
  offsets: Offsets;
  /** glideTo moves the items to the offsets from where they draw now. */
  glideTo: (to: Offsets) => void;
  /** glideHome moves the items from the offsets to their places. */
  glideHome: (from: Offsets, onRest: () => void) => void;
  /** reset draws the items in their places at once. */
  reset: () => void;
}

/**
 * useGlide moves items a little on each frame. The canvas draws the number of a readout
 * in the box that it measures, so it cannot follow a CSS transition.
 */
export const useGlide = (): UseGlideReturn => {
  const [offsets, setOffsets] = useState(NONE);
  const current = useRef(NONE);
  const frame = useRef(0);
  useEffect(() => () => cancelAnimationFrame(frame.current), []);

  const draw = (next: Offsets): void => {
    current.current = next;
    setOffsets(next);
  };
  const glide = (from: Offsets, to: Offsets, onRest?: () => void): void => {
    cancelAnimationFrame(frame.current);
    const start = performance.now();
    const step = (now: number): void => {
      const passed = Math.max(0, now - start) / DURATION_MS;
      const at = prefersReducedMotion() ? 1 : Math.min(1, passed);
      draw(between(from, to, at));
      if (at < 1) frame.current = requestAnimationFrame(step);
      else onRest?.();
    };
    draw(from);
    frame.current = requestAnimationFrame(step);
  };
  return {
    offsets,
    glideTo: (to) => glide(current.current, to),
    glideHome: (from, onRest) => glide(from, NONE, onRest),
    reset: () => {
      cancelAnimationFrame(frame.current);
      draw(NONE);
    },
  };
};

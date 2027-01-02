// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useMemoDeepEqual } from "@synnaxlabs/lyra/memo";
import { prefersReducedMotion } from "@synnaxlabs/lyra/util";
import type { xy } from "@synnaxlabs/x";
import { useEffect, useRef, useState } from "react";

/** Points by the key of what is there. */
export type Points = Record<string, xy.XY>;

/** A spring with no bounce: its pull, in 1/s², and its brake, in 1/s. */
const STIFFNESS = 42;
const DAMPING = 13;
/** A page that slept gets its next frame late, and a long step would overshoot. */
const MAX_STEP = 0.032;
const STILL = 0.05;

/** Gives frames, each with its time in milliseconds. */
export interface Frames {
  /** Asks for the next frame, and returns what cancels it. */
  request: (draw: (time: number) => void) => () => void;
}

const BROWSER_FRAMES: Frames = {
  request: (draw) => {
    const frame = requestAnimationFrame(draw);
    return () => cancelAnimationFrame(frame);
  },
};

/**
 * Moves points to where they belong, so that an eye can follow a Core when the picture
 * changes. A new point starts where it belongs.
 * @param frames - The only clock of the glide. Defaults to the frames of the browser.
 */
export const useGlide = (target: Points, frames: Frames = BROWSER_FRAMES): Points => {
  const goal = useMemoDeepEqual(target);
  const [shown, setShown] = useState(goal);
  const current = useRef(goal);
  const speeds = useRef<Points>({});
  useEffect(() => {
    const isInstant = prefersReducedMotion();
    let cancel = (): void => {};
    // The first frame only starts the time. It can begin before this effect, so no
    // other clock can tell how long ago the change was.
    let last: number | null = null;
    const move = (now: number): void => {
      const dt = last == null ? 0 : Math.min(MAX_STEP, (now - last) / 1000);
      last = now;
      let isMoving = false;
      const next: Points = {};
      const nextSpeeds: Points = {};
      for (const [key, to] of Object.entries(goal)) {
        const at = current.current[key] ?? to;
        const speed = speeds.current[key] ?? { x: 0, y: 0 };
        const step = (axis: "x" | "y"): number =>
          speed[axis] * (1 - DAMPING * dt) + (to[axis] - at[axis]) * STIFFNESS * dt;
        const moved = { x: step("x"), y: step("y") };
        const isDone =
          Math.hypot(to.x - at.x, to.y - at.y) < STILL &&
          Math.hypot(moved.x, moved.y) < STILL;
        if (isInstant || isDone) {
          next[key] = to;
          continue;
        }
        isMoving = true;
        nextSpeeds[key] = moved;
        next[key] = { x: at.x + moved.x * dt, y: at.y + moved.y * dt };
      }
      current.current = next;
      speeds.current = nextSpeeds;
      setShown(next);
      if (isMoving) cancel = frames.request(move);
    };
    cancel = frames.request(move);
    return () => cancel();
  }, [goal, frames]);
  return shown;
};

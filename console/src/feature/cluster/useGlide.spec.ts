// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { act, renderHook } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { type Frames, type Points, useGlide } from "@/feature/cluster/useGlide";

const at = (x: number): Points => ({ a: { x, y: 0 } });

/** Shows a point at 0 that glides to 200, with frames that the spec draws. */
const startGlide = () => {
  let time = 0;
  let next: ((time: number) => void) | null = null;
  const frames: Frames = {
    request: (draw) => {
      next = draw;
      return () => (next = null);
    },
  };
  const { result, rerender } = renderHook(({ target }) => useGlide(target, frames), {
    initialProps: { target: at(0) },
  });
  const place = (): number => result.current.a.x;
  /** Draws the next frame, if any, and returns how far the point moved in it. */
  const draw = (after = 16): number => {
    const from = place();
    time += after;
    const move = next;
    next = null;
    act(() => move?.(time));
    return place() - from;
  };
  /** Draws until no frame is asked for, and returns each step. */
  const drawAll = (): number[] => {
    const steps: number[] = [];
    while (next != null && steps.length < 1000) steps.push(draw());
    return steps;
  };
  drawAll();
  rerender({ target: at(200) });
  return { place, draw, drawAll, moveTo: (x: number) => rerender({ target: at(x) }) };
};

describe("useGlide", () => {
  it("should move a point through the places between, without a jump", () => {
    const { place, drawAll } = startGlide();
    const steps = drawAll();
    expect(place()).toBe(200);
    expect(Math.max(...steps)).toBeLessThan(10);
    expect(Math.min(...steps)).toBeGreaterThanOrEqual(0);
  });

  it("should not jump when its first frame began before the change", () => {
    const { place, draw, drawAll } = startGlide();
    expect(draw(-500)).toBe(0);
    expect(Math.max(...drawAll())).toBeLessThan(10);
    expect(place()).toBe(200);
  });

  it("should go on calmly after the page slept, and end at the right place", () => {
    const { place, draw, drawAll } = startGlide();
    for (let i = 0; i < 10; i++) draw();
    expect(place()).toBeLessThan(150);
    const late = draw(60_000);
    expect(late).toBeGreaterThan(0);
    expect(late).toBeLessThan(20);
    const steps = drawAll();
    expect(Math.max(...steps)).toBeLessThan(10);
    expect(Math.min(...steps)).toBeGreaterThanOrEqual(0);
    expect(place()).toBe(200);
  });

  it("should turn to a new place on its way", () => {
    const { place, draw, drawAll, moveTo } = startGlide();
    for (let i = 0; i < 10; i++) draw();
    const before = place();
    moveTo(0);
    expect(place()).toBe(before);
    const steps = drawAll();
    expect(Math.min(...steps)).toBeGreaterThan(-10);
    expect(place()).toBe(0);
  });
});

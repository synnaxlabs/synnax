// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { fireEvent, render } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { SignalField } from "@/components/customers/SignalField";
import { recordCanvas } from "@/testutil";

const COLORS = ["255, 0, 0", "0, 255, 0", "0, 0, 255", "255, 255, 255"];
const WIDTH = 1200;
const HEIGHT = 400;

interface Setup {
  stacked?: boolean;
  reducedMotion?: boolean;
}

// Lays out the canvas, since jsdom has no layout, and takes over the animation frames
// and the visibility of the canvas.
const setup = ({ stacked = false, reducedMotion = false }: Setup = {}) => {
  vi.spyOn(HTMLElement.prototype, "offsetWidth", "get").mockReturnValue(WIDTH);
  vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockReturnValue(HEIGHT);
  vi.stubGlobal("matchMedia", (query: string) => ({
    matches: query.includes("reduced-motion") ? reducedMotion : stacked,
  }));
  let frame: FrameRequestCallback | undefined;
  vi.stubGlobal("requestAnimationFrame", (callback: FrameRequestCallback) => {
    frame = callback;
    return 1;
  });
  vi.stubGlobal("cancelAnimationFrame", () => {
    frame = undefined;
  });
  let notify: IntersectionObserverCallback;
  vi.stubGlobal(
    "IntersectionObserver",
    class {
      constructor(callback: IntersectionObserverCallback) {
        notify = callback;
      }
      observe(): void {}
      disconnect(): void {}
    },
  );
  const record = recordCanvas();
  let clock = 0;
  const runFrame = (ms: number) => {
    clock = ms;
    record.strokes.length = 0;
    const callback = frame;
    frame = undefined;
    callback?.(ms);
    return record.strokes;
  };
  const { container, unmount } = render(
    <div className="customers-field">
      <SignalField colors={COLORS} />
    </div>,
  );
  return {
    record,
    unmount,
    field: container.firstElementChild!,
    show: (intersectionRatio: number): void =>
      notify(
        [
          { isIntersecting: intersectionRatio > 0, intersectionRatio },
        ] as IntersectionObserverEntry[],
        {} as IntersectionObserver,
      ),
    running: () => frame != null,
    // Runs one frame at the given time and returns the traces that it drew.
    runFrame,
    // Runs a frame every 50 ms until the given time and returns the last traces.
    step: (ms: number) => {
      while (clock + 50 < ms) runFrame(clock + 50);
      return runFrame(ms);
    },
  };
};

const span = (points: Array<[number, number]>): number =>
  Math.max(...points.map(([x]) => x));

// The highest point drawn in a column, as a distance from the top of the canvas.
const top = (
  strokes: Array<{ points: Array<[number, number]> }>,
  column: number,
): number =>
  Math.min(
    ...strokes.flatMap(({ points }) =>
      points
        .filter(([x]) => Math.floor((x / WIDTH) * COLORS.length) === column)
        .map(([, y]) => y),
    ),
  );

describe("SignalField", () => {
  beforeEach(() => {
    vi.stubGlobal("devicePixelRatio", 1);
  });
  afterEach(() => {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("should wait until enough of the ribbon is on screen", () => {
    const { show, running } = setup();
    expect(running()).toBe(false);
    show(0.1);
    expect(running()).toBe(false);
    show(0.4);
    expect(running()).toBe(true);
  });

  it("should draw the traces from left to right", () => {
    const { show, step } = setup();
    show(1);
    step(0);
    const early = Math.max(...step(200).map(({ points }) => span(points)));
    const late = Math.max(...step(5000).map(({ points }) => span(points)));
    expect(early).toBeGreaterThan(0);
    expect(early).toBeLessThan(WIDTH);
    expect(late).toBe(WIDTH);
  });

  it("should give each peak its color", () => {
    const { record } = setup();
    const colors = record.stops.map(([, color]) => color);
    for (const color of COLORS) expect(colors).toContain(`rgb(${color})`);
  });

  it("should stop while the ribbon is off screen and resume when it returns", () => {
    const { show, step, running } = setup();
    show(1);
    step(0);
    show(0);
    expect(running()).toBe(false);
    show(0.1);
    expect(running()).toBe(true);
  });

  it("should continue the draw-in where a pause stopped it", () => {
    const { show, step, runFrame } = setup();
    show(1);
    step(0);
    const before = Math.max(...step(200).map(({ points }) => span(points)));
    show(0);
    show(1);
    const after = Math.max(...runFrame(60_000).map(({ points }) => span(points)));
    expect(after).toBeGreaterThan(before);
    expect(after).toBeLessThan(WIDTH);
  });

  it("should raise the peak under the pointer and lower the rest", () => {
    const { show, step, field } = setup();
    show(1);
    step(0);
    const before = step(5000).slice();
    const [active, other] = [top(before, 1), top(before, 2)];
    fireEvent.pointerMove(field, { clientX: WIDTH * 0.375 });
    for (let i = 0; i < 60; i++) step(5000);
    const after = step(5000);
    expect(top(after, 1)).toBeLessThan(active);
    expect(top(after, 1)).toBeGreaterThanOrEqual(0);
    expect(top(after, 2)).toBeGreaterThan(other);
  });

  it("should ignore the pointer when the logos stack", () => {
    const { show, step, field } = setup({ stacked: true });
    show(1);
    step(0);
    const before = step(5000).slice();
    fireEvent.pointerMove(field, { clientX: WIDTH * 0.375 });
    for (let i = 0; i < 60; i++) step(5000);
    expect(step(5000)).toEqual(before);
  });

  it("should draw one full still frame when the visitor prefers reduced motion", () => {
    const observed: ResizeObserverCallback[] = [];
    vi.stubGlobal(
      "ResizeObserver",
      class {
        constructor(callback: ResizeObserverCallback) {
          observed.push(callback);
        }
        observe(): void {}
        disconnect(): void {}
      },
    );
    const { record, running } = setup({ reducedMotion: true });
    observed[0]([], {} as ResizeObserver);
    expect(running()).toBe(false);
    expect(span(record.strokes[0].points)).toBe(WIDTH);
  });

  it("should stop once removed", () => {
    const { show, unmount, running } = setup();
    show(1);
    unmount();
    expect(running()).toBe(false);
  });
});

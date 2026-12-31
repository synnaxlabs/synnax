// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeRange, TimeStamp } from "@synnaxlabs/x";
import { act, renderHook, type RenderHookResult } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { SavedData } from "@/platform/saved-data";

const between = (start: number, end: number): TimeRange =>
  new TimeRange(TimeStamp.seconds(start), TimeStamp.seconds(end));

const STORED = between(1000, 2000);
// The channel is live, so there is more data at each read.
const MORE = between(1000, 2100);
// The range is in progress, so it ends after the last sample.
const RANGE = between(1900, 2050);

interface Props {
  stored?: TimeRange;
  focus?: TimeRange;
}

const useTimeline = ({ stored = STORED, focus }: Props): SavedData.TimelineState =>
  SavedData.useTimeline({ channels: [], stored, focus, ranges: [], pieces: [] });

const renderTimeline = (
  initialProps: Props,
): RenderHookResult<SavedData.TimelineState, Props> =>
  renderHook(useTimeline, { initialProps });

const finishZoom = async (): Promise<void> =>
  await act(async () => {
    await vi.advanceTimersByTimeAsync(1000);
  });

const ALL_VIEW = SavedData.viewFor(STORED);
const RANGE_VIEW = SavedData.viewFor(STORED, RANGE);

describe("useTimeline", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    vi.restoreAllMocks();
    vi.useRealTimers();
  });

  it("should zoom to a new focus, and back when it goes away", async () => {
    const { result, rerender } = renderTimeline({});
    expect(result.current.layout.view).toEqual(ALL_VIEW);
    rerender({ focus: RANGE });
    await finishZoom();
    expect(result.current.layout.view).toEqual(RANGE_VIEW);
    rerender({});
    await finishZoom();
    expect(result.current.layout.view).toEqual(ALL_VIEW);
  });

  describe("when there is more data", () => {
    it("should show it when the view shows all the data", async () => {
      const { result, rerender } = renderTimeline({});
      rerender({ stored: MORE });
      await finishZoom();
      expect(result.current.layout.view).toEqual(SavedData.viewFor(MORE));
    });

    it("should stay at the focus", async () => {
      const { result, rerender } = renderTimeline({ focus: RANGE });
      rerender({ focus: RANGE, stored: MORE });
      await finishZoom();
      expect(result.current.layout.view).toEqual(RANGE_VIEW);
    });

    it("should stay at the view that a drag holds", async () => {
      const { result, rerender } = renderTimeline({ focus: RANGE });
      act(() => {
        result.current.hold();
        rerender({});
      });
      rerender({ stored: MORE });
      await finishZoom();
      expect(result.current.layout.view).toEqual(RANGE_VIEW);
    });

    it("should show it only on the release of a press", async () => {
      const { result, rerender } = renderTimeline({});
      act(() => result.current.grab());
      rerender({ stored: MORE });
      await finishZoom();
      expect(result.current.layout.view).toEqual(ALL_VIEW);
      act(() => result.current.release());
      await finishZoom();
      expect(result.current.layout.view).toEqual(SavedData.viewFor(MORE));
    });

    it("should stay at the view that the user zoomed to", async () => {
      const { result, rerender } = renderTimeline({});
      const view = SavedData.viewOf(between(1200, 1300));
      act(() => result.current.zoomTo(view));
      await finishZoom();
      rerender({ stored: MORE });
      await finishZoom();
      expect(result.current.layout.view).toEqual(view);
    });
  });

  it("should start a zoom from the view when the first frame began before it", async () => {
    let draw: FrameRequestCallback | undefined;
    vi.spyOn(window, "requestAnimationFrame").mockImplementation((callback) => {
      draw = callback;
      return 1;
    });
    const { result, rerender } = renderTimeline({ stored: between(1000, 1010) });
    const { view } = result.current.layout;
    const years = between(1000, 100_000_000);
    rerender({ stored: years });
    // A busy page draws a frame late, with the time when the frame began.
    act(() => draw?.(performance.now() - 100));
    expect(result.current.layout.view).toEqual(view);
    act(() => draw?.(performance.now() + 1000));
    expect(result.current.layout.view).toEqual(SavedData.viewFor(years));
  });

  it("should show all the data when none is left in the view", async () => {
    const { result, rerender } = renderTimeline({ focus: RANGE });
    const other = between(0, 500);
    rerender({ focus: RANGE, stored: other });
    await finishZoom();
    expect(result.current.layout.view).toEqual(SavedData.viewFor(other));
  });

  it("should keep what it drew when the pointer moves", () => {
    const { result } = renderTimeline({});
    const { layout, ranges, drawn, bars } = result.current;
    act(() => result.current.setPointer({ x: 10, y: 10 }));
    expect(result.current.pointer).toEqual({ x: 10, y: 10 });
    expect(result.current.layout).toBe(layout);
    expect(result.current.ranges).toBe(ranges);
    expect(result.current.drawn).toBe(drawn);
    expect(result.current.bars).toBe(bars);
  });
});

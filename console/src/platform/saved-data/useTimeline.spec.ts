// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { act, renderHook } from "@testing-library/react";
import { useLayoutEffect, useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { SavedData } from "@/platform/saved-data";

const ALL: SavedData.View = { start: 0, end: 1000 };
const RANGE: SavedData.View = { start: 100, end: 200 };

const useTimeline = (home?: SavedData.View): SavedData.TimelineState =>
  SavedData.useTimeline({ channels: [], all: ALL, home, ranges: [], pieces: [] });

const finishZoom = async (): Promise<void> =>
  await act(async () => await vi.advanceTimersByTimeAsync(1000));

describe("useTimeline", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it("should zoom to a new home", async () => {
    const { result, rerender } = renderHook(({ home }) => useTimeline(home), {
      initialProps: { home: ALL },
    });
    rerender({ home: RANGE });
    await finishZoom();
    expect(result.current.layout.view).toEqual(RANGE);
    rerender({ home: ALL });
    await finishZoom();
    expect(result.current.layout.view).toEqual(ALL);
  });

  it("should hold the view when a drag starts before the effects of a render", async () => {
    const { result, rerender } = renderHook(
      ({ drags }) => {
        const [home, setHome] = useState<SavedData.View | undefined>(RANGE);
        const timeline = useTimeline(home);
        // A layout effect comes after the render and before its other effects, as an
        // event of the pointer can.
        useLayoutEffect(() => {
          if (!drags) return;
          timeline.hold();
          setHome(undefined);
        }, [drags]);
        return timeline;
      },
      { initialProps: { drags: false } },
    );
    rerender({ drags: true });
    await finishZoom();
    expect(result.current.layout.view).toEqual(RANGE);
  });
});

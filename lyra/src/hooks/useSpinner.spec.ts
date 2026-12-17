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

import { useSpinner } from "@/hooks";

const advance = (ms: number): void =>
  act(() => {
    vi.advanceTimersByTime(ms);
  });

describe("useSpinner", () => {
  beforeEach(() => {
    vi.useFakeTimers({ now: new Date(2026, 0, 1, 12) });
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("should show no spinner for a load shorter than the delay", () => {
    const { result, rerender } = renderHook(({ loading }) => useSpinner(loading), {
      initialProps: { loading: true },
    });
    advance(149);
    expect(result.current).toBe(false);
    rerender({ loading: false });
    advance(1000);
    expect(result.current).toBe(false);
  });

  it("should show no spinner when the delay passes before the effects of a load end", () => {
    const { result, rerender } = renderHook(
      ({ loading }) => {
        const shown = useSpinner(loading);
        // The delay passes after the commit that ends the load, before its passive
        // effects run.
        useLayoutEffect(() => {
          if (!loading) vi.advanceTimersByTime(1);
        }, [loading]);
        return shown;
      },
      { initialProps: { loading: true } },
    );
    advance(149);
    rerender({ loading: false });
    expect(result.current).toBe(false);
  });

  it("should show no spinner when the delay passes before the render that ends a load", () => {
    let setLoading: (loading: boolean) => void = () => {};
    const { result } = renderHook(() => {
      const [loading, set] = useState(true);
      setLoading = set;
      return useSpinner(loading);
    });
    advance(149);
    act(() => {
      setLoading(false);
      vi.advanceTimersByTime(1);
    });
    expect(result.current).toBe(false);
    advance(1000);
    expect(result.current).toBe(false);
  });

  it("should show the spinner once a load passes the delay", () => {
    const { result } = renderHook(() => useSpinner(true));
    advance(149);
    expect(result.current).toBe(false);
    advance(1);
    expect(result.current).toBe(true);
  });

  it("should keep the spinner for the shortest time after the load ends", () => {
    const { result, rerender } = renderHook(({ loading }) => useSpinner(loading), {
      initialProps: { loading: true },
    });
    advance(150);
    advance(50);
    rerender({ loading: false });
    expect(result.current).toBe(true);
    advance(249);
    expect(result.current).toBe(true);
    advance(1);
    expect(result.current).toBe(false);
  });

  it("should hide the spinner at once when it showed for the shortest time", () => {
    const { result, rerender } = renderHook(({ loading }) => useSpinner(loading), {
      initialProps: { loading: true },
    });
    advance(150);
    advance(300);
    rerender({ loading: false });
    advance(0);
    expect(result.current).toBe(false);
  });

  it("should keep the spinner when a new load starts while it holds", () => {
    const { result, rerender } = renderHook(({ loading }) => useSpinner(loading), {
      initialProps: { loading: true },
    });
    advance(150);
    rerender({ loading: false });
    advance(100);
    rerender({ loading: true });
    advance(1000);
    expect(result.current).toBe(true);
  });
});

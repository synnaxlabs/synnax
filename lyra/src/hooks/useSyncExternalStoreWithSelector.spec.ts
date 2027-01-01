// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { act, renderHook } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { useSyncExternalStoreWithSelector } from "@/hooks";

interface State {
  count: number;
  items: number[];
}

const createStore = (initial: State) => {
  let state = initial;
  const listeners = new Set<() => void>();
  return {
    subscribe: (listener: () => void) => {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    getSnapshot: () => state,
    set: (next: State) => {
      state = next;
      for (const l of listeners) l();
    },
  };
};

const itemsEqual = (a: number[], b: number[]): boolean =>
  a.length === b.length && a.every((v, i) => v === b[i]);

describe("useSyncExternalStoreWithSelector", () => {
  it("should return the selection of the current snapshot", () => {
    const store = createStore({ count: 1, items: [] });
    const { result } = renderHook(() =>
      useSyncExternalStoreWithSelector(
        store.subscribe,
        store.getSnapshot,
        (s) => s.count * 2,
      ),
    );
    expect(result.current).toBe(2);
    act(() => store.set({ count: 4, items: [] }));
    expect(result.current).toBe(8);
  });

  it("should keep the previous selection when isEqual accepts the next one", () => {
    const store = createStore({ count: 0, items: [1, 2] });
    let renders = 0;
    const { result } = renderHook(() => {
      renders++;
      return useSyncExternalStoreWithSelector(
        store.subscribe,
        store.getSnapshot,
        (s) => [...s.items],
        itemsEqual,
      );
    });
    const first = result.current;
    const rendersBefore = renders;
    act(() => store.set({ count: 1, items: [1, 2] }));
    expect(result.current).toBe(first);
    expect(renders).toBe(rendersBefore);
    act(() => store.set({ count: 2, items: [1, 2, 3] }));
    expect(result.current).toEqual([1, 2, 3]);
    expect(result.current).not.toBe(first);
  });

  it("should keep the committed selection across renders with new callbacks", () => {
    const store = createStore({ count: 0, items: [5] });
    const { result, rerender } = renderHook(() =>
      useSyncExternalStoreWithSelector(
        (l) => store.subscribe(l),
        () => store.getSnapshot(),
        (s) => [...s.items],
        itemsEqual,
      ),
    );
    const first = result.current;
    rerender();
    expect(result.current).toBe(first);
  });

  it("should run the selector once per snapshot", () => {
    const store = createStore({ count: 3, items: [] });
    const selector = vi.fn((s: State) => s.count);
    const { rerender } = renderHook(() =>
      useSyncExternalStoreWithSelector(store.subscribe, store.getSnapshot, selector),
    );
    rerender();
    expect(selector).toHaveBeenCalledTimes(1);
    act(() => store.set({ count: 4, items: [] }));
    expect(selector).toHaveBeenCalledTimes(2);
  });

  it("should return a new selection without isEqual", () => {
    const store = createStore({ count: 0, items: [1] });
    const { result } = renderHook(() =>
      useSyncExternalStoreWithSelector(store.subscribe, store.getSnapshot, (s) => [
        ...s.items,
      ]),
    );
    const first = result.current;
    act(() => store.set({ count: 1, items: [1] }));
    expect(result.current).toEqual(first);
    expect(result.current).not.toBe(first);
  });
});

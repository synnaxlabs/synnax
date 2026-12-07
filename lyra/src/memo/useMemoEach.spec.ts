// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { renderHook } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { useMemoEach } from "@/memo";

interface Item {
  key: string;
  n: number;
}

const keyOf = (item: Item): string => item.key;
const areEqual = (a: Item, b: Item): boolean => a.n === b.n;

const setup = (initial: Item[]) => {
  const create = vi.fn((item: Item) => ({ doubled: item.n * 2 }));
  const hook = renderHook(({ items }) => useMemoEach(items, keyOf, areEqual, create), {
    initialProps: { items: initial },
  });
  return { ...hook, create };
};

describe("useMemoEach", () => {
  it("should make a value for each item", () => {
    const { result } = setup([
      { key: "a", n: 1 },
      { key: "b", n: 2 },
    ]);
    expect(result.current).toEqual([{ doubled: 2 }, { doubled: 4 }]);
  });

  it("should keep the value of an item that stays equal", () => {
    const { result, rerender, create } = setup([
      { key: "a", n: 1 },
      { key: "b", n: 2 },
    ]);
    const [a] = result.current;
    rerender({
      items: [
        { key: "a", n: 1 },
        { key: "b", n: 3 },
      ],
    });
    expect(result.current[0]).toBe(a);
    expect(result.current[1]).toEqual({ doubled: 6 });
    expect(create).toHaveBeenCalledTimes(3);
  });

  it("should keep the list while every value stays the same", () => {
    const { result, rerender } = setup([{ key: "a", n: 1 }]);
    const first = result.current;
    rerender({ items: [{ key: "a", n: 1 }] });
    expect(result.current).toBe(first);
  });

  it("should match items by key when they change order", () => {
    const { result, rerender } = setup([
      { key: "a", n: 1 },
      { key: "b", n: 2 },
    ]);
    const [a, b] = result.current;
    rerender({
      items: [
        { key: "b", n: 2 },
        { key: "a", n: 1 },
      ],
    });
    expect(result.current[0]).toBe(b);
    expect(result.current[1]).toBe(a);
  });

  it("should make the value again for a key that leaves and comes back", () => {
    const { result, rerender } = setup([{ key: "a", n: 1 }]);
    const [a] = result.current;
    rerender({ items: [] });
    rerender({ items: [{ key: "a", n: 1 }] });
    expect(result.current[0]).not.toBe(a);
    expect(result.current[0]).toEqual(a);
  });
});

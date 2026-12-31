// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, xy } from "@synnaxlabs/x";
import { act, renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import type { RowLayout } from "@/table/layout";
import { MARGIN } from "@/table/surface";
import { useLate, type UseLateArgs } from "@/table/waves";
import type { Lane } from "@/table/window";

const SIZE = 10;

const rowsOf = (count: number, prefix = "a"): RowLayout[] =>
  Array.from({ length: count }, (_, y) => ({
    key: `r${y}`,
    size: SIZE,
    cells: Array.from({ length: 10 }, (_, x) => `${prefix}${x}-${y}`),
  }));

const lanesFrom = (from: number, count: number): Lane[] => [
  { kind: "gap", index: 0, size: from * SIZE },
  ...Array.from({ length: count }, (_, i): Lane => ({
    kind: "shown",
    index: from + i,
    size: SIZE,
  })),
];

// All ten columns, and the rows of a view with its margin above and below.
const argsOf = (
  rows: RowLayout[],
  [from, count]: [number, number],
  props: Partial<UseLateArgs> = {},
): UseLateArgs => ({
  rows,
  lanes: { x: lanesFrom(0, 10), y: lanesFrom(from, count) },
  zone: box.construct(xy.construct(-MARGIN, from * SIZE), {
    width: 100 + 2 * MARGIN,
    height: count * SIZE,
  }),
  isMeasured: true,
  kept: new Map(),
  pinned: [],
  ...props,
});

const ROWS = rowsOf(200);
const COUNT = 40;

const render = (initialProps: UseLateArgs) => {
  const { result, rerender } = renderHook(useLate, { initialProps });
  const keys = (): string[] => [...result.current.values()].flatMap((row) => [...row]);
  return { result, rerender, keys };
};

const nextFrame = (): void =>
  act(() => {
    vi.advanceTimersToNextFrame();
  });

describe("useLate", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    return () => vi.useRealTimers();
  });

  it("should draw the first view of a table whole", () => {
    expect(render(argsOf(ROWS, [0, COUNT])).keys()).toEqual([]);
  });

  it("should draw the first view whole once the size of the view is known", () => {
    const { rerender, keys } = render(argsOf(ROWS, [0, 2], { isMeasured: false }));
    rerender(argsOf(ROWS, [0, COUNT]));
    expect(keys()).toEqual([]);
  });

  it("should give one wave of new cells their content in each frame", () => {
    const { rerender, keys } = render(argsOf(ROWS, [0, COUNT]));
    rerender(argsOf(rowsOf(200, "b"), [0, COUNT]));
    const counts = [keys().length];
    while (keys().length > 0) {
      nextFrame();
      counts.push(keys().length);
    }
    expect(counts).toEqual([350, 300, 250, 200, 150, 100, 50, 0]);
  });

  it("should begin with the cells in view, from the top", () => {
    const { rerender, keys } = render(argsOf(ROWS, [0, COUNT]));
    rerender(argsOf(rowsOf(200, "b"), [0, COUNT]));
    const first = MARGIN / SIZE;
    const late = new Set(keys());
    const drawn = Array.from({ length: 5 }, (_, i) => `b0-${first + i}`);
    expect(drawn.filter((key) => late.has(key))).toEqual([]);
    expect(late.has(`b0-${first + 5}`)).toBe(true);
    expect(late.has("b0-0")).toBe(true);
  });

  it("should fill the cells that a short scroll can show before the others", () => {
    const { rerender, keys } = render(argsOf(ROWS, [0, COUNT]));
    rerender(argsOf(rowsOf(200, "b"), [0, COUNT]));
    // The view holds 8 rows, and a step of the zone 8 more on each side.
    for (let i = 0; i < 4; i++) nextFrame();
    const late = new Set(keys());
    expect(["b9-8", "b9-31"].filter((key) => late.has(key))).toEqual([]);
    expect(["b0-1", "b0-32"].filter((key) => !late.has(key))).toEqual([]);
  });

  it("should give no more than one wave in a frame, however often it renders", () => {
    const { rerender, keys } = render(argsOf(ROWS, [0, COUNT]));
    const next = rowsOf(200, "b");
    for (let i = 0; i < 5; i++) rerender(argsOf(next, [0, COUNT]));
    expect(keys()).toHaveLength(350);
  });

  it("should keep every cell that has its content through a scroll", () => {
    const { rerender, keys } = render(argsOf(ROWS, [0, COUNT]));
    const next = rowsOf(200, "b");
    const all = next.flatMap(({ cells }) => cells);
    const shownIn = (from: number): string[] => {
      const late = new Set(keys());
      return all.slice(from * 10, (from + COUNT) * 10).filter((k) => !late.has(k));
    };
    rerender(argsOf(next, [0, COUNT]));
    let drawn = shownIn(0);
    for (const from of [3, 9, 4, 20, 18]) {
      rerender(argsOf(next, [from, COUNT]));
      const late = new Set(keys());
      expect(drawn.filter((key) => late.has(key))).toEqual([]);
      drawn = shownIn(from);
      nextFrame();
    }
  });

  it("should hold back no cell that stays on the page or that a person uses", () => {
    const { rerender, keys } = render(argsOf(ROWS, [0, COUNT]));
    const kept = new Map([[0, new Set([3])]]);
    const props = { kept, pinned: [{ x: 4, y: 1 }] };
    rerender(argsOf(rowsOf(200, "b"), [0, COUNT], props));
    expect(keys()).toHaveLength(348);
    expect(keys()).not.toContain("b3-0");
    expect(keys()).not.toContain("b4-1");
  });

  it("should put frozen rows among the ones in view", () => {
    const { rerender, keys } = render(argsOf(ROWS, [0, COUNT]));
    rerender(argsOf(rowsOf(200, "b"), [0, COUNT], { tops: [0] }));
    expect(keys()).not.toContain("b0-0");
  });

  it("should keep the cells of a small table that an edit makes large", () => {
    const small = rowsOf(30);
    const { rerender, keys } = render(argsOf(small, [0, 30], { lanes: null }));
    const large = small.map((row, y) => ({ ...row, cells: [...row.cells, `n${y}`] }));
    const lanes = { x: lanesFrom(0, 11), y: lanesFrom(0, 30) };
    rerender(argsOf([...large, ...rowsOf(100, "b")], [0, 30], { lanes }));
    expect(keys()).toEqual([]);
    const all = { x: lanesFrom(0, 10), y: lanesFrom(0, COUNT) };
    rerender(argsOf([...small, ...rowsOf(100, "c")], [0, COUNT], { lanes: all }));
    expect(keys().every((key) => key.startsWith("c"))).toBe(true);
    expect(keys()).toHaveLength(80);
  });

  it("should draw a table whole again after it was hidden", () => {
    const { rerender, keys } = render(argsOf(ROWS, [0, COUNT]));
    rerender(argsOf(ROWS, [0, 2], { isMeasured: false }));
    rerender(argsOf(ROWS, [0, COUNT]));
    expect(keys()).toEqual([]);
  });
});

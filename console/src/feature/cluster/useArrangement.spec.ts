// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { renderHook } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { type Edge, stretch } from "@/feature/cluster/layout";
import { useArrangement } from "@/feature/cluster/useArrangement";

const createEdges = (): Edge[] => [
  { a: 0, b: 1 },
  { a: 0, b: 2 },
];

describe("useArrangement", () => {
  // The layout gives a new picture each time, and it is slow with many Cores.
  it("should lay out again only when a link or the shape changes", () => {
    const { result, rerender } = renderHook(
      ({ edges, shape }) => useArrangement(3, edges, shape),
      { initialProps: { edges: createEdges(), shape: 1.5 } },
    );
    const first = result.current;
    rerender({ edges: createEdges(), shape: 1.5 });
    expect(result.current).toBe(first);
    const edges = [...createEdges(), { a: 1, b: 2 }];
    rerender({ edges, shape: 1.5 });
    const second = result.current;
    expect(second).not.toBe(first);
    rerender({ edges, shape: 1 });
    expect(result.current).not.toBe(second);
  });

  it("should only stretch the picture for a new step of a delay", () => {
    const links = createEdges();
    const { result, rerender } = renderHook(
      ({ edges }) => useArrangement(3, edges, 1.5),
      { initialProps: { edges: links } },
    );
    const { room, points } = result.current;
    rerender({ edges: [links[0], { ...links[1], step: 8 }] });
    // The room is made with the picture, so the same one means the same start.
    expect(result.current.room).toBe(room);
    expect(result.current.points).not.toEqual(points);
  });

  it("should give late delays the picture of delays that were there at once", () => {
    const late = createEdges().map((edge, i) => ({ ...edge, step: 4 + 5 * i }));
    const { result, rerender } = renderHook(
      ({ edges }) => useArrangement(3, edges, 1.5),
      { initialProps: { edges: createEdges() } },
    );
    rerender({ edges: late });
    const atOnce = renderHook(() => useArrangement(3, late, 1.5));
    expect(result.current).toEqual(atOnce.result.current);
  });

  it("should start a new step of a delay from the places of now", () => {
    const links = createEdges();
    const step = (b: number): Edge[] => [links[0], { ...links[1], step: b }];
    const { result, rerender } = renderHook(
      ({ edges }) => useArrangement(3, edges, 1.5),
      { initialProps: { edges: step(9) } },
    );
    const before = result.current;
    rerender({ edges: step(8) });
    expect(result.current).toEqual(stretch(before, step(8), false));
  });
});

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

import type { Edge } from "@/feature/cluster/layout";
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
});

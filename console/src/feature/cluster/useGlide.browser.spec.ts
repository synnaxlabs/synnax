// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { type Points, useGlide } from "@/feature/cluster/useGlide";

describe("useGlide", () => {
  it("should move a point through the places between, without a jump", async () => {
    const seen: number[] = [];
    const { rerender, result } = renderHook(
      ({ target }: { target: Points }) => {
        const shown = useGlide(target);
        seen.push(shown.a.x);
        return shown;
      },
      { initialProps: { target: { a: { x: 0, y: 0 } } } },
    );
    await act(async () => rerender({ target: { a: { x: 200, y: 0 } } }));
    await waitFor(() => expect(result.current.a.x).toBe(200));
    const steps = seen.slice(1).map((x, i) => x - seen[i]);
    expect(Math.max(...steps)).toBeLessThan(60);
    expect(Math.min(...steps)).toBeGreaterThanOrEqual(0);
  });
});

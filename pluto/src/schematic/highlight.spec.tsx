// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createRenderCounter } from "@synnaxlabs/lyra/testutil";
import { act, render } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";

import {
  createHighlightStore,
  HighlightContext,
  useHighlighted,
} from "@/schematic/highlight";

const Outline = ({ id }: { id: string }): ReactElement => (
  <span>{String(useHighlighted(id))}</span>
);

describe("highlight", () => {
  it("should render only the outlines that change", () => {
    const store = createHighlightStore();
    const { Counted, counts, reset } = createRenderCounter();
    render(
      <HighlightContext value={store}>
        {["a", "b", "c"].map((k) => (
          <Counted key={k} id={k}>
            <Outline id={k} />
          </Counted>
        ))}
      </HighlightContext>,
    );
    act(() => store.set(["a"]));
    expect(Object.fromEntries(counts)).toEqual({ a: 1 });
    reset();
    act(() => store.set(["b"]));
    expect(Object.fromEntries(counts)).toEqual({ a: 1, b: 1 });
    reset();
    act(() => store.set(["b"]));
    expect(counts.size).toBe(0);
  });
});

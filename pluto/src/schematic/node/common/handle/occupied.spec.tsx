// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createRenderCounter } from "@synnaxlabs/lyra/testutil";
import { render, renderHook } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Handle } from "@/schematic/node/common/handle";

const end = (node: string, param: string) => ({ node, param });
const TUBE = { width: 10 };

describe("Handle.occupiedOf", () => {
  it("should hold each end of a line at its handle", () => {
    const occupied = Handle.occupiedOf([
      { key: "p", source: end("a", "1"), target: end("b", "2"), tube: TUBE },
    ]);
    expect(occupied.get("a")?.get("1")).toEqual({ key: "p", tube: TUBE });
    expect(occupied.get("b")?.get("2")).toEqual({ key: "p", tube: TUBE });
  });

  it("should hold a wire with no tube", () => {
    const occupied = Handle.occupiedOf([
      { key: "w", source: end("a", "1"), target: end("b", "2") },
    ]);
    expect(occupied.get("a")?.get("1")).toEqual({ key: "w" });
  });

  it("should keep the widest line where several hold one handle", () => {
    const wide = { width: 14 };
    const occupied = Handle.occupiedOf([
      { key: "w", source: end("a", "1"), target: end("b", "1") },
      { key: "wide", source: end("a", "1"), target: end("c", "1"), tube: wide },
      { key: "thin", source: end("a", "1"), target: end("d", "1"), tube: TUBE },
    ]);
    expect(occupied.get("a")?.get("1")).toEqual({ key: "wide", tube: wide });
  });
});

describe("Handle.useTubes", () => {
  const Symbol = ({ id }: { id: string }): ReactElement => (
    <span>{JSON.stringify([...Handle.useTubes(id)])}</span>
  );

  it("should render only the symbols that a changed line joins", () => {
    const { Counted, counts, reset } = createRenderCounter();
    const symbols = ["a", "b", "c", "d"].map((k) => (
      <Counted key={k} id={k}>
        <Symbol id={k} />
      </Counted>
    ));
    const draw = (width: number): ReactElement => (
      <Handle.OccupiedProvider
        value={Handle.occupiedOf([
          { key: "p", source: end("a", "1"), target: end("b", "2"), tube: { width } },
          { key: "q", source: end("c", "1"), target: end("d", "2"), tube: TUBE },
        ])}
      >
        {symbols}
      </Handle.OccupiedProvider>
    );
    const { container, rerender } = render(draw(10));
    reset();
    rerender(draw(14));
    expect(Object.fromEntries(counts)).toEqual({ a: 1, b: 1 });
    expect(container.textContent).toBe('[["1",14]][["2",14]][["1",10]][["2",10]]');
  });
});

describe("Handle.useEnds", () => {
  const within =
    (ends?: "welded") =>
    ({ children }: PropsWithChildren): ReactElement => (
      <Handle.EndsProvider value={ends}>{children}</Handle.EndsProvider>
    );

  it("should take a part's own ends first", () => {
    const { result } = renderHook(() => Handle.useEnds("flanged"), {
      wrapper: within("welded"),
    });
    expect(result.current).toBe("flanged");
  });

  it("should take the schematic's ends when the part sets none", () => {
    const { result } = renderHook(() => Handle.useEnds(undefined), {
      wrapper: within("welded"),
    });
    expect(result.current).toBe("welded");
  });

  it("should draw plain ends when neither sets any", () => {
    const { result } = renderHook(() => Handle.useEnds(undefined), {
      wrapper: within(),
    });
    expect(result.current).toBe("plain");
  });
});

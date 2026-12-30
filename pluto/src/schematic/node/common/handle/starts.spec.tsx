// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { render } from "@testing-library/react";
import { type ReactElement, useRef } from "react";
import { describe, expect, it, vi } from "vitest";

import { Handle } from "@/schematic/node/common/handle";
import { Reported } from "@/schematic/reported";

const STARTS = new Map([["1", { x: 4, y: 20 }]]);

const Tank = (): ReactElement => {
  const ref = useRef<HTMLDivElement>(null);
  Handle.useReportStarts(ref, STARTS);
  return <div ref={ref} data-testid="drawing" />;
};

describe("Handle.useReportStarts", () => {
  it("should measure from the node, once, when a reader asks", () => {
    const store = Reported.createStore<Handle.Starts>();
    const { container, getByTestId } = render(
      <Handle.StartsProvider value={store}>
        <div className="react-flow__node" data-id="tank">
          <Tank />
        </div>
      </Handle.StartsProvider>,
    );
    const drawing = getByTestId("drawing");
    const node = container.querySelector<HTMLElement>(".react-flow__node")!;
    // The diagram draws at twice its size.
    Object.defineProperty(node, "offsetWidth", { value: 50 });
    vi.spyOn(node, "getBoundingClientRect").mockReturnValue(
      new DOMRect(100, 100, 100, 100),
    );
    const read = vi
      .spyOn(drawing, "getBoundingClientRect")
      .mockReturnValue(new DOMRect(110, 104, 80, 80));
    const starts = store.get().get("tank")!;
    expect(read).not.toHaveBeenCalled();
    expect(starts().get("1")).toEqual({ x: 9, y: 22 });
    expect(starts().get("1")).toEqual({ x: 9, y: 22 });
    expect(read).toHaveBeenCalledOnce();
  });
});

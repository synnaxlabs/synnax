// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, location, type sticky } from "@synnaxlabs/x";
import { render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Legend } from "@/vis/legend";

const POSITION: sticky.XY = {
  x: 24,
  y: 24,
  root: location.TOP_LEFT,
  units: { x: "px", y: "px" },
};

const renderIn = (parentWidth: number, minLeft?: string): (() => number) => {
  render(
    <div style={{ position: "fixed", inset: 0, width: parentWidth }}>
      <Legend.Container value={POSITION} minLeft={minLeft}>
        <div style={{ width: 200, flexShrink: 0 }}>Press sequence</div>
      </Legend.Container>
    </div>,
  );
  const legend = screen.getByText("Press sequence").parentElement;
  if (legend == null) throw new Error("the name is in no legend");
  return () => box.left(box.construct(legend));
};

describe("Legend.Container", () => {
  it("should draw at its position without a least distance", () => {
    const left = renderIn(1000);
    expect(left()).toBe(24);
  });

  it("should draw no nearer to the left edge than the least distance", () => {
    const left = renderIn(1000, "300px");
    expect(left()).toBe(300);
  });

  it("should stay in view when it does not fit beside the least distance", async () => {
    const left = renderIn(400, "300px");
    const width = box.width(
      box.construct(screen.getByText("Press sequence").parentElement as HTMLElement),
    );
    await waitFor(() => expect(left()).toBeCloseTo(400 - width, 0));
  });
});

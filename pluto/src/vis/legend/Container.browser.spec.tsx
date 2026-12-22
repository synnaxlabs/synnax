// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, type dimensions, location, type sticky } from "@synnaxlabs/x";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import type { CSSProperties } from "react";
import { describe, expect, it } from "vitest";

import { Legend } from "@/vis/legend";

const POSITION: sticky.XY = {
  x: 24,
  y: 24,
  root: location.TOP_LEFT,
  units: { x: "px", y: "px" },
};

// The name can shrink, as the names of the legend entries do.
const NAME: CSSProperties = { minWidth: 0, overflow: "hidden", whiteSpace: "nowrap" };

const renderIn = (
  parent: dimensions.Dimensions,
  min?: Legend.MinDistances,
): (() => box.Box) => {
  render(
    <div style={{ position: "fixed", left: 0, top: 0, ...parent }}>
      <Legend.Container value={POSITION} min={min}>
        <div style={NAME}>Press sequence with a long name</div>
      </Legend.Container>
    </div>,
  );
  const legend = screen.getByText(/Press sequence/).parentElement;
  if (legend == null) throw new Error("the name is in no legend");
  return () => box.construct(legend);
};

const MIN: Legend.MinDistances = { left: "300px", top: "60px" };

describe("Legend.Container", () => {
  it("should draw at its position without least distances", () => {
    const legend = renderIn({ width: 1000, height: 500 });
    expect(box.topLeft(legend())).toEqual({ x: 24, y: 24 });
  });

  it("should draw no nearer to an edge than its least distance", () => {
    const legend = renderIn({ width: 1000, height: 500 }, MIN);
    expect(box.topLeft(legend())).toEqual({ x: 300, y: 60 });
  });

  it("should move into view at its full width when it does not fit past the distance", async () => {
    const full = box.width(renderIn({ width: 1000, height: 500 })());
    cleanup();
    const parent = { width: Math.round(full) + 100, height: 500 };
    const legend = renderIn(parent, MIN);
    await waitFor(() => expect(box.right(legend())).toBeCloseTo(parent.width, 0));
    expect(box.width(legend())).toBeCloseTo(full, 0);
  });

  it("should stay in view in a parent narrower than the legend", async () => {
    const parent = { width: 120, height: 500 };
    const legend = renderIn(parent, MIN);
    await waitFor(() => expect(box.left(legend())).toBeCloseTo(24, 0));
    expect(box.right(legend())).toBeLessThanOrEqual(parent.width + 0.5);
  });
});

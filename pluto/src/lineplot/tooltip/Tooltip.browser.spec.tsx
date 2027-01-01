// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, location, type sticky } from "@synnaxlabs/x";
import { waitFor } from "@testing-library/react";
import { assert, describe, expect, it } from "vitest";

import { LinePlot } from "@/lineplot";
import { lineplot } from "@/lineplot/aether";
import { tooltip } from "@/lineplot/tooltip/aether";
import { render } from "@/testutil";
import { Canvas } from "@/vis/canvas";
import { canvas } from "@/vis/canvas/aether";
import { Legend } from "@/vis/legend";
import type { render as visRender } from "@/vis/render";

const LEGEND_POSITION: sticky.XY = {
  x: 0,
  y: 0,
  root: location.TOP_LEFT,
  units: { x: "px", y: "px" },
};
const ENTRIES = ["a", "b", "c"].map((key) => ({ key, label: key, color: "#00ff00" }));

describe("Tooltip", () => {
  it("should draw its list over the legend, and its line and dots under it", async () => {
    const { container } = render(
      <Canvas.Canvas style={{ width: 400, height: 300 }}>
        <LinePlot.Frame aetherKey="plot" style={{ width: 400, height: 300 }}>
          <Legend.Simple data={ENTRIES} position={LEGEND_POSITION} />
          <LinePlot.Viewport />
        </LinePlot.Frame>
      </Canvas.Canvas>,
      { registry: { ...canvas.REGISTRY, ...lineplot.REGISTRY } },
    );
    // The selector of the canvas that a pass draws on.
    const canvasOf = ({ canvas }: visRender.Pass): string => `.pluto-canvas--${canvas}`;
    const [marks, legend, cards] = await waitFor(() =>
      [canvasOf(tooltip.MARKS), ".pluto-legend", canvasOf(tooltip.CARDS)].map((s) => {
        const el = container.querySelector<HTMLElement>(s);
        assert(el != null);
        return el;
      }),
    );
    // A canvas takes no pointer events, so a point finds it only with them on.
    [marks, cards].forEach((el) => (el.style.pointerEvents = "auto"));
    const { x, y } = box.center(box.construct(legend));
    const stack = document.elementsFromPoint(x, y);
    const depth = (el: Element): number => stack.findIndex((e) => el.contains(e));
    expect(depth(cards)).toBe(0);
    expect(depth(legend)).toBeGreaterThan(depth(cards));
    expect(depth(marks)).toBeGreaterThan(depth(legend));
  });
});

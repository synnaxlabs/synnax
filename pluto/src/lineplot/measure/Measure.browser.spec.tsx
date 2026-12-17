// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { act, waitFor } from "@testing-library/react";
import { type ReactElement, useState } from "react";
import { afterEach, assert, beforeEach, describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";

import { aether } from "@/aether/aether";
import { LinePlot } from "@/lineplot";
import { lineplot } from "@/lineplot/aether";
import { Measure } from "@/lineplot/measure";
import { measure } from "@/lineplot/measure/aether";
import { render } from "@/testutil";

// The harness measures canvas pixels from the body, so a body margin moves the canvas
// away from the window's top left.
const OFFSET = { x: 100, y: 50 };
const FRAME_STYLE = { width: 400, height: 300 } as const;
const POINT = { x: 60, y: 40 };

const findMeasure = (node: aether.Component): measure.Measure | null => {
  if (node instanceof measure.Measure) return node;
  if (!(node instanceof aether.Composite)) return null;
  for (const child of node.children) {
    const found = findMeasure(child);
    if (found != null) return found;
  }
  return null;
};

const Harness = (): ReactElement => {
  const [mode, setMode] = useState<measure.Mode>("one");
  return <Measure.Measure mode={mode} onModeChange={setMode} />;
};

describe("Measure", () => {
  beforeEach(() => {
    document.body.style.margin = `${OFFSET.y}px 0 0 ${OFFSET.x}px`;
  });
  afterEach(() => {
    document.body.style.margin = "";
  });

  it("should place a point under the pointer when the canvas is away from the window's top left", async () => {
    const { container, root } = render(
      <LinePlot.Frame aetherKey="plot" style={FRAME_STYLE}>
        <LinePlot.Viewport>
          <Harness />
        </LinePlot.Viewport>
      </LinePlot.Frame>,
      { render: true, registry: lineplot.REGISTRY },
    );
    const viewport = container.querySelector(".pluto-line-plot__viewport");
    assert(viewport instanceof HTMLElement);
    let worker: measure.Measure | null = null;
    await waitFor(() => {
      worker = findMeasure(root);
      expect(worker).not.toBeNull();
    });
    const canvas = document.body.getBoundingClientRect();
    expect({ x: canvas.left, y: canvas.top }).toEqual(OFFSET);
    await act(async () => {
      await userEvent.click(viewport, { position: POINT });
    });
    const target = viewport.getBoundingClientRect();
    await waitFor(() => {
      const one = worker?.state.one;
      assert(one != null);
      expect(one.x).toBeCloseTo(target.left - canvas.left + POINT.x, 0);
      expect(one.y).toBeCloseTo(target.top - canvas.top + POINT.y, 0);
    });
  });
});

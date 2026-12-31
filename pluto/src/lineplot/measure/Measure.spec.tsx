// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { mockBoundingClientRect } from "@synnaxlabs/lyra/testutil";
import type { xy } from "@synnaxlabs/x";
import { fireEvent, waitFor } from "@testing-library/react";
import { type ReactElement, useState } from "react";
import { assert, describe, expect, it } from "vitest";

import { LinePlot } from "@/lineplot";
import { lineplot } from "@/lineplot/aether";
import { Measure } from "@/lineplot/measure";
import { measure } from "@/lineplot/measure/aether";
import { aetherTest, render } from "@/testutil";

const Harness = (): ReactElement => {
  const [mode, setMode] = useState<measure.Mode>("one");
  return <Measure.Measure mode={mode} onModeChange={setMode} />;
};

const click = (el: Element, { x, y }: xy.XY): void => {
  const init = { pointerId: 1, isPrimary: true, button: 0, clientX: x, clientY: y };
  fireEvent.pointerDown(el, init);
  fireEvent.pointerUp(el, init);
};

describe("Measure", () => {
  it("should keep the first point when a click moves the measure to the second", async () => {
    const { container, root } = render(
      <LinePlot.Frame aetherKey="plot">
        <LinePlot.Viewport>
          <Harness />
        </LinePlot.Viewport>
      </LinePlot.Frame>,
      { render: true, registry: lineplot.REGISTRY },
    );
    const viewport = container.querySelector(".pluto-line-plot__viewport");
    assert(viewport != null);
    viewport.getBoundingClientRect = mockBoundingClientRect(0, 0, 200, 100);
    let worker: measure.Measure | null = null;
    await waitFor(() => {
      worker = aetherTest.find(root, measure.Measure);
      expect(worker).not.toBeNull();
    });
    click(viewport, { x: 50, y: 40 });
    await waitFor(() =>
      expect(worker?.state).toMatchObject({ mode: "two", one: { x: 50, y: 40 } }),
    );
    click(viewport, { x: 120, y: 60 });
    await waitFor(() =>
      expect(worker?.state).toMatchObject({
        mode: "two",
        one: { x: 50, y: 40 },
        two: { x: 120, y: 60 },
      }),
    );
  });
});

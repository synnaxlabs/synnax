// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { fireEvent, waitFor } from "@testing-library/react";
import { Profiler } from "react";
import { assert, describe, expect, it, vi } from "vitest";

import { LinePlot } from "@/lineplot";
import { lineplot } from "@/lineplot/aether";
import { Tooltip } from "@/lineplot/tooltip";
import { tooltip } from "@/lineplot/tooltip/aether";
import { render } from "@/testutil";

const TOOLTIP_PATH = [
  "alamos",
  "status",
  "synnax",
  "theming",
  "series",
  "telem",
  "staleness",
  "render",
  "plot",
  "tooltip",
];

describe("Tooltip", () => {
  it("should not re-render when the cursor moves", async () => {
    let renders = 0;
    const { container, root, providers } = render(
      <LinePlot.Frame aetherKey="plot">
        <LinePlot.Viewport>
          <Profiler id="tooltip" onRender={() => renders++}>
            <Tooltip.Tooltip aetherKey="tooltip" />
          </Profiler>
        </LinePlot.Viewport>
      </LinePlot.Frame>,
      { render: true, registry: lineplot.REGISTRY },
    );
    await waitFor(() => expect(root.findChildAtPath(TOOLTIP_PATH)).not.toBeNull());
    const viewport = container.querySelector(".pluto-line-plot__viewport");
    assert(viewport != null && providers.render != null);
    const { pointer } = providers.render;
    const baseline = renders;
    fireEvent.pointerMove(viewport, { clientX: 10, clientY: 20 });
    await waitFor(() => expect(pointer.value.position).toEqual({ x: 10, y: 20 }));
    expect(pointer.value.target?.at(-1)).toBe("plot");
    expect(renders).toBe(baseline);
  });

  it("should report the hovered line, and no line once the cursor leaves", async () => {
    const onHoveredChange = vi.fn();
    const { container, root, providers, recorder } = render(
      <LinePlot.Frame aetherKey="plot">
        <LinePlot.Viewport>
          <Tooltip.Tooltip aetherKey="tooltip" onHoveredChange={onHoveredChange} />
        </LinePlot.Viewport>
      </LinePlot.Frame>,
      { render: true, registry: lineplot.REGISTRY },
    );
    const leaf = await waitFor(() => {
      const found = root.findChildAtPath(TOOLTIP_PATH);
      assert(found instanceof tooltip.Tooltip);
      return found;
    });
    const viewport = container.querySelector(".pluto-line-plot__viewport");
    assert(viewport != null && providers.render != null && recorder != null);
    const { pointer } = providers.render;
    fireEvent.pointerMove(viewport, { clientX: 10, clientY: 20 });
    await waitFor(() => expect(pointer.value.position).not.toBeNull());
    const hovered = { key: "a", x: 1 };
    leaf.setState((p) => ({ ...p, hovered }));
    await waitFor(() => expect(onHoveredChange).toHaveBeenLastCalledWith(hovered));
    fireEvent.pointerLeave(viewport);
    await waitFor(() => expect(pointer.value.position).toBeNull());
    recorder.renderLast(lineplot.LinePlot.TYPE);
    await waitFor(() => expect(onHoveredChange).toHaveBeenLastCalledWith(null));
    expect(leaf.state.hovered).toBeNull();
  });
});

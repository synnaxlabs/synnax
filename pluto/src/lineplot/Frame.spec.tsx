// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box } from "@synnaxlabs/x";
import { act, render, waitFor } from "@testing-library/react";
import { afterEach, assert, describe, expect, it, vi } from "vitest";

import type { aether } from "@/aether/aether";
import { LinePlot } from "@/lineplot";
import { lineplot } from "@/lineplot/aether";
import { range } from "@/lineplot/range/aether";
import { aetherTest, createAsyncSynnaxWrapper, stubResizeObserver } from "@/testutil";
import { canvasTest } from "@/vis/render/testutil";

describe("LinePlot.Frame", () => {
  it("should put the outermost right axis in the last column", async () => {
    const wrapper = await createAsyncSynnaxWrapper({
      client: null,
      additionalRegistry: { ...lineplot.REGISTRY, ...range.REGISTRY },
      renderContext: canvasTest.record(),
    });
    const { container } = render(
      <LinePlot.Frame>
        <LinePlot.YAxis aetherKey="outer" axisKey="y1" location="right" />
        <LinePlot.YAxis aetherKey="inner" axisKey="y2" location="right" />
      </LinePlot.Frame>,
      { wrapper },
    );
    await waitFor(() => {
      const frame = container.querySelector<HTMLElement>(".pluto-line-plot");
      const columns = frame?.style.gridTemplateColumns ?? "";
      const names = [...columns.matchAll(/axis-start-([^\]\s]+)/g)].map(
        ([, name]) => name,
      );
      expect(names).toHaveLength(2);
      expect(names[1]).toContain("outer");
    });
  });

  describe("resize", () => {
    const resizes = stubResizeObserver();
    afterEach(() => vi.restoreAllMocks());

    // mountSized mounts a frame with a title and a left y axis, and sizes it 400 by
    // 300.
    const mountSized = async () => {
      const roots: aether.Root[] = [];
      const wrapper = await createAsyncSynnaxWrapper({
        client: null,
        additionalRegistry: { ...lineplot.REGISTRY, ...range.REGISTRY },
        renderContext: canvasTest.record(),
        onRoot: (r) => roots.push(r),
      });
      const { container } = render(
        <LinePlot.Frame aetherKey="plot">
          <LinePlot.Title value="Pressure" />
          <LinePlot.YAxis aetherKey="y1" axisKey="y1" location="left" />
        </LinePlot.Frame>,
        { wrapper },
      );
      const frame = container.querySelector<HTMLElement>(".pluto-line-plot");
      assert(frame != null);
      vi.spyOn(frame, "getBoundingClientRect").mockReturnValue(
        DOMRect.fromRect({ x: 0, y: 0, width: 400, height: 300 }),
      );
      act(() => {
        for (const r of resizes) r();
      });
      const plot = await waitFor(() => {
        const found = roots
          .flatMap(aetherTest.flatten)
          .find((c) => c instanceof lineplot.LinePlot);
        assert(found instanceof lineplot.LinePlot);
        expect(box.width(found.state.container)).toBe(400);
        return found;
      });
      return { frame, plot };
    };

    it("should send the plot the frame less the title", async () => {
      const { plot } = await mountSized();
      const { container } = plot.state;
      expect(box.top(container)).toBeGreaterThan(0);
      expect(box.bottom(container)).toBe(300);
      expect(box.left(container)).toBe(0);
      expect(box.right(container)).toBe(400);
    });

    it("should size the grid from the tracks that the plot sets", async () => {
      const { frame, plot } = await mountSized();
      const title = box.top(plot.state.container);
      const key = `${lineplot.YAxis.TYPE}-y1`;
      act(() =>
        plot.setState((p) => ({
          ...p,
          tracks: {
            [key]: { key, loc: "left", order: 1, size: 61, ticks: 40, label: 21 },
          },
        })),
      );
      await waitFor(() => {
        expect(frame.style.getPropertyValue("--pluto-line-plot-left")).toBe("61px");
        expect(frame.style.gridTemplateColumns).toContain("61px");
      });
      expect(frame.style.getPropertyValue("--pluto-line-plot-top")).toBe(`${title}px`);
      expect(box.left(plot.state.container)).toBe(0);
    });

    it("should size the plot when it shows after a resize while hidden", async () => {
      const roots: aether.Root[] = [];
      const wrapper = await createAsyncSynnaxWrapper({
        client: null,
        additionalRegistry: { ...lineplot.REGISTRY, ...range.REGISTRY },
        renderContext: canvasTest.record(),
        onRoot: (r) => roots.push(r),
      });
      const { container, rerender } = render(
        <LinePlot.Frame aetherKey="plot" visible={false} />,
        { wrapper },
      );
      const frame = container.querySelector(".pluto-line-plot");
      assert(frame != null);
      vi.spyOn(frame, "getBoundingClientRect").mockReturnValue(
        DOMRect.fromRect({ x: 0, y: 0, width: 400, height: 300 }),
      );
      act(() => {
        for (const r of resizes) r();
      });
      rerender(<LinePlot.Frame aetherKey="plot" visible />);
      await waitFor(() => {
        const plot = roots
          .flatMap(aetherTest.flatten)
          .find((c) => c instanceof lineplot.LinePlot);
        assert(plot instanceof lineplot.LinePlot);
        expect(box.width(plot.state.container)).toBe(400);
      });
    });

    it("should size the plot when visible is not given", async () => {
      const roots: aether.Root[] = [];
      const wrapper = await createAsyncSynnaxWrapper({
        client: null,
        additionalRegistry: { ...lineplot.REGISTRY, ...range.REGISTRY },
        renderContext: canvasTest.record(),
        onRoot: (r) => roots.push(r),
      });
      const { container } = render(<LinePlot.Frame aetherKey="plot" />, { wrapper });
      const frame = container.querySelector(".pluto-line-plot");
      assert(frame != null);
      vi.spyOn(frame, "getBoundingClientRect").mockReturnValue(
        DOMRect.fromRect({ x: 0, y: 0, width: 400, height: 300 }),
      );
      act(() => {
        for (const r of resizes) r();
      });
      await waitFor(() => {
        const plot = roots
          .flatMap(aetherTest.flatten)
          .find((c) => c instanceof lineplot.LinePlot);
        assert(plot instanceof lineplot.LinePlot);
        expect(box.width(plot.state.container)).toBe(400);
      });
    });
  });
});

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
import { afterEach, assert, beforeEach, describe, expect, it, vi } from "vitest";

import { aether } from "@/aether/aether";
import { LinePlot } from "@/lineplot";
import { lineplot } from "@/lineplot/aether";
import { range } from "@/lineplot/range/aether";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { canvasTest } from "@/vis/render/testutil";

// all lists c and every component under it.
const all = (c: aether.Component): aether.Component[] => [
  c,
  ...(c instanceof aether.Composite ? c.children.flatMap(all) : []),
];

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
    const resizes: (() => void)[] = [];
    const BaseResizeObserver = globalThis.ResizeObserver;

    beforeEach(() => {
      vi.stubGlobal(
        "ResizeObserver",
        class {
          constructor(cb: () => void) {
            resizes.push(cb);
          }

          observe(): void {}
          disconnect(): void {}
        },
      );
    });

    afterEach(() => {
      resizes.length = 0;
      vi.stubGlobal("ResizeObserver", BaseResizeObserver);
      vi.restoreAllMocks();
    });

    it("should size the plot when visible is not given", async () => {
      const roots: aether.Root[] = [];
      const wrapper = await createAsyncSynnaxWrapper({
        client: null,
        additionalRegistry: { ...lineplot.REGISTRY, ...range.REGISTRY },
        renderContext: canvasTest.record(),
        onRoot: (r) => roots.push(r),
      });
      const { container } = render(
        <>
          <div className="pluto-canvas--lower2d" />
          <LinePlot.Frame aetherKey="plot" />
        </>,
        { wrapper },
      );
      const frame = container.querySelector(".pluto-line-plot");
      assert(frame != null);
      vi.spyOn(frame, "getBoundingClientRect").mockReturnValue(
        DOMRect.fromRect({ x: 0, y: 0, width: 400, height: 300 }),
      );
      act(() => resizes.forEach((r) => r()));
      await waitFor(() => {
        const plot = roots.flatMap(all).find((c) => c instanceof lineplot.LinePlot);
        assert(plot instanceof lineplot.LinePlot);
        expect(box.width(plot.state.container)).toBe(400);
      });
    });
  });
});

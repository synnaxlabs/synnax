// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { mustAt } from "@synnaxlabs/x/testutil";
import { render } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Resize } from "@/resize";
import { drag } from "@/resize/testutil";
import { mockBoundingClientRect } from "@/testutil";

const PARENT_SIZE = 1000;

const renderSplit = (
  props: Omit<Resize.SplitProps, "children">,
): ReturnType<typeof render> =>
  render(
    <Resize.Split {...props}>
      <p>First</p>
      <p>Last</p>
    </Resize.Split>,
  );

const panesOf = (c: ReturnType<typeof render>): HTMLElement[] =>
  Array.from(c.container.querySelectorAll<HTMLElement>(".lyra-resize"));

const lastSize = (onResize: ReturnType<typeof vi.fn>): number =>
  onResize.mock.lastCall?.[0] as number;

describe("Resize.Split", () => {
  beforeEach(() => {
    vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(
      mockBoundingClientRect(0, 0, PARENT_SIZE, PARENT_SIZE),
    );
  });
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("should render both panes", () => {
    const c = renderSplit({});
    expect(c.getByText("First")).toBeTruthy();
    expect(c.getByText("Last")).toBeTruthy();
  });

  it("should keep the second child in the second pane when the first is empty", () => {
    const c = render(
      <Resize.Split>
        {null}
        <p>Last</p>
      </Resize.Split>,
    );
    const panes = panesOf(c);
    const first = mustAt(panes, 0);
    const last = mustAt(panes, 1);
    expect(first.textContent).toBe("");
    expect(last.textContent).toBe("Last");
  });

  it("should render a handle only between the panes", () => {
    const c = renderSplit({});
    expect(c.container.querySelectorAll(".lyra-resize__handle")).toHaveLength(1);
  });

  it("should grow the first pane when the handle is dragged forward", async () => {
    const onResize = vi.fn();
    const c = renderSplit({ size: 0.5, onResize });
    await drag(c, { x: 500, y: 0 }, { x: 600, y: 0 });
    expect(lastSize(onResize)).toBeCloseTo(0.6);
  });

  it("should shrink the first pane when the handle is dragged backward", async () => {
    const onResize = vi.fn();
    const c = renderSplit({ size: 0.5, onResize });
    await drag(c, { x: 500, y: 0 }, { x: 350, y: 0 });
    expect(lastSize(onResize)).toBeCloseTo(0.35);
  });

  it("should clamp the first pane to the minimum size", async () => {
    const onResize = vi.fn();
    const c = renderSplit({ size: 0.5, minSize: 100, onResize });
    await drag(c, { x: 500, y: 0 }, { x: -10000, y: 0 });
    expect(lastSize(onResize)).toBeCloseTo(100 / PARENT_SIZE);
  });

  it("should clamp so the second pane keeps the minimum size", async () => {
    const onResize = vi.fn();
    const c = renderSplit({ size: 0.5, minSize: 100, onResize });
    await drag(c, { x: 500, y: 0 }, { x: 10000, y: 0 });
    expect(lastSize(onResize)).toBeCloseTo(1 - 100 / PARENT_SIZE);
  });

  it("should commit the final ratio once on drag end", async () => {
    const onResizeEnd = vi.fn();
    const c = renderSplit({ size: 0.5, onResizeEnd });
    await drag(c, { x: 500, y: 0 }, { x: 600, y: 0 });
    expect(onResizeEnd).toHaveBeenCalledTimes(1);
    expect(lastSize(onResizeEnd)).toBeCloseTo(0.6);
  });

  it("should not report a resize on mount", () => {
    const onResize = vi.fn();
    const onResizeEnd = vi.fn();
    renderSplit({ size: 0.5, onResize, onResizeEnd });
    expect(onResize).not.toHaveBeenCalled();
    expect(onResizeEnd).not.toHaveBeenCalled();
  });

  it("should offset an even split so re-render observers fire", () => {
    const c = renderSplit({ size: 0.5 });
    const panes = panesOf(c);
    const first = mustAt(panes, 0);
    const last = mustAt(panes, 1);
    expect(first.style.width).not.toEqual(last.style.width);
  });
});

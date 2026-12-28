// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { sleep, TimeSpan } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import {
  type Node,
  ReactFlow,
  type ReactFlowProps,
  ReactFlowProvider,
  useNodesInitialized,
  useReactFlow,
  useUpdateNodeInternals,
} from "@xyflow/react";
import type { PropsWithChildren, ReactElement } from "react";
import { afterAll, beforeAll, describe, expect, it, vi } from "vitest";

import { View } from "@/vis/diagram/view";

const CONTAINER = { width: 1000, height: 500 };

const Custom = (): ReactElement => (
  <div>
    <span data-testid="label">label</span>
  </div>
);
const NODE_TYPES = { custom: Custom };
const NODES: Node[] = [
  { id: "a", type: "custom", position: { x: 100, y: 100 }, data: {} },
];

const domRect = (x: number, y: number, width: number, height: number): DOMRect =>
  ({
    x,
    y,
    width,
    height,
    left: x,
    top: y,
    right: x + width,
    bottom: y + height,
  }) as DOMRect;

const rect = (
  el: Element,
  x: number,
  y: number,
  width: number,
  height: number,
): void => {
  el.getBoundingClientRect = () => domRect(x, y, width, height);
};

const createWrapper = (props: ReactFlowProps = {}) => {
  const Wrapper = ({ children }: PropsWithChildren): ReactElement => (
    <ReactFlowProvider>
      <ReactFlow defaultNodes={NODES} nodeTypes={NODE_TYPES} {...props} />
      {children}
    </ReactFlowProvider>
  );
  return Wrapper;
};

const renderFitView = (props?: ReactFlowProps) =>
  renderHook(() => ({ fitView: View.useFit(), flow: useReactFlow() }), {
    wrapper: createWrapper(props),
  });

// The node renders at flow (100, 100) as a 50x50 box and its label hangs 80px to the
// left of it, so the union spans (20, 100) to (150, 150) and centers at (85, 125).
const layoutNode = (): void => {
  const node = document.querySelector('[data-id="a"]');
  if (node == null) throw new Error("node not rendered");
  rect(node, 100, 100, 50, 50);
  rect(node.querySelector('[data-testid="label"]')!, 20, 110, 70, 20);
};

describe("View.useFit", () => {
  // jsdom lays nothing out; React Flow sizes its container from these.
  beforeAll(() => {
    vi.spyOn(HTMLElement.prototype, "offsetWidth", "get").mockReturnValue(
      CONTAINER.width,
    );
    vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockReturnValue(
      CONTAINER.height,
    );
  });
  afterAll(() => vi.restoreAllMocks());

  it("centers the union of a node and its label in the container", () => {
    const { result } = renderFitView();
    layoutNode();
    act(() => void result.current.fitView());
    expect(result.current.flow.getViewport()).toEqual({ x: 415, y: 125, zoom: 1 });
  });

  it("measures the nodes through the current viewport", () => {
    const { result } = renderFitView();
    act(() => void result.current.flow.setViewport({ x: 40, y: 10, zoom: 2 }));
    // The same flow-space layout as above, seen at double zoom and panned.
    const node = document.querySelector('[data-id="a"]')!;
    rect(node, 240, 210, 100, 100);
    rect(node.querySelector('[data-testid="label"]')!, 80, 230, 140, 40);
    act(() => void result.current.fitView());
    expect(result.current.flow.getViewport()).toEqual({ x: 415, y: 125, zoom: 1 });
  });

  describe("selected", () => {
    const TWO: Node[] = [
      { id: "a", type: "custom", position: { x: 100, y: 100 }, data: {} },
      {
        id: "b",
        type: "custom",
        position: { x: 400, y: 100 },
        data: {},
        selected: true,
      },
    ];

    const layout = (): void => {
      for (const [id, x] of [
        ["a", 100],
        ["b", 400],
      ] as const) {
        const node = document.querySelector(`[data-id="${id}"]`);
        if (node == null) throw new Error(`node ${id} not rendered`);
        rect(node, x, 100, 50, 50);
        rect(node.querySelector('[data-testid="label"]')!, x, 100, 50, 50);
      }
    };

    it("fits only the selected nodes", () => {
      const { result } = renderFitView({ defaultNodes: TWO });
      layout();
      let fitted: boolean | undefined;
      act(() => {
        fitted = result.current.fitView({ selected: true });
      });
      expect(fitted).toBe(true);
      expect(result.current.flow.getViewport()).toEqual({ x: 75, y: 125, zoom: 1 });
    });

    it("fits nothing and reports it when nothing is selected", () => {
      const { result } = renderFitView({
        defaultNodes: TWO.map((n) => ({ ...n, selected: false })),
      });
      layout();
      let fitted: boolean | undefined;
      act(() => {
        fitted = result.current.fitView({ selected: true });
      });
      expect(fitted).toBe(false);
      expect(result.current.flow.getViewport()).toEqual({ x: 0, y: 0, zoom: 1 });
    });
  });

  // The node and its label span 130x50 in a 1000x500 container, so a fit with no limit
  // would zoom past 7.
  it.each([
    { bound: "100%", options: {}, size: 1, zoom: 1 },
    { bound: "the most zoom it gets", options: { maxZoom: 2 }, size: 1, zoom: 2 },
    { bound: "the least zoom of a diagram", options: {}, size: 200, zoom: 0.25 },
  ])("keeps the fit inside $bound", ({ options, size, zoom }) => {
    const { result } = renderFitView();
    const node = document.querySelector('[data-id="a"]');
    if (node == null) throw new Error("node not rendered");
    rect(node, 100, 100, 130 * size, 50 * size);
    rect(node.querySelector('[data-testid="label"]')!, 100, 100, 130 * size, 50 * size);
    act(() => void result.current.fitView(options));
    expect(result.current.flow.getViewport().zoom).toBe(zoom);
  });

  describe("top inset", () => {
    const INSET = 48;

    const renderInset = () => {
      const Flow = createWrapper();
      return renderHook(() => ({ fitView: View.useFit(), flow: useReactFlow() }), {
        wrapper: ({ children }: PropsWithChildren): ReactElement => (
          <View.FitProvider topInset={INSET}>
            <Flow>{children}</Flow>
          </View.FitProvider>
        ),
      });
    };

    it("ends a fit of tall contents below the inset", () => {
      const { result } = renderInset();
      const node = document.querySelector('[data-id="a"]')!;
      rect(node, 0, 0, 100, 1000);
      rect(node.querySelector('[data-testid="label"]')!, 0, 0, 100, 1000);
      act(() => void result.current.fitView());
      const { y, zoom } = result.current.flow.getViewport();
      expect(y).toBeGreaterThanOrEqual(INSET);
      expect(y + 1000 * zoom).toBeLessThanOrEqual(CONTAINER.height);
    });

    it("keeps small contents in the center", () => {
      const { result } = renderInset();
      layoutNode();
      act(() => void result.current.fitView());
      expect(result.current.flow.getViewport()).toEqual({ x: 415, y: 125, zoom: 1 });
    });
  });

  it("leaves the viewport alone when no node is rendered", () => {
    const { result } = renderFitView({ defaultNodes: [] });
    let fitted: boolean | undefined;
    act(() => {
      fitted = result.current.fitView();
    });
    expect(fitted).toBe(false);
    expect(result.current.flow.getViewport()).toEqual({ x: 0, y: 0, zoom: 1 });
  });
});

const FITTED = { x: 415, y: 125, zoom: 1 };

describe("View.useInitialFit", () => {
  // The fit fires on measurement, so rects must resolve before rendering. React
  // Flow's measurement also needs DOMMatrixReadOnly, which jsdom lacks.
  beforeAll(() => {
    vi.stubGlobal(
      "DOMMatrixReadOnly",
      class {
        m22: number;
        constructor(transform?: string) {
          this.m22 = Number(transform?.match(/scale\(([\d.]+)\)/)?.[1] ?? 1);
        }
      },
    );
    vi.spyOn(HTMLElement.prototype, "offsetWidth", "get").mockReturnValue(
      CONTAINER.width,
    );
    vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockReturnValue(
      CONTAINER.height,
    );
    vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(function (
      this: Element,
    ) {
      if (this.matches('[data-id="a"]')) return domRect(100, 100, 50, 50);
      if (this.matches('[data-testid="label"]')) return domRect(20, 110, 70, 20);
      return domRect(0, 0, 0, 0);
    });
  });
  afterAll(() => vi.restoreAllMocks());

  // jsdom fires no ResizeObserver, so each test measures the node through React
  // Flow's public useUpdateNodeInternals to make the nodes initialize.
  const renderInitialFit = (enabled: boolean) =>
    renderHook(
      (props: { enabled: boolean }) => {
        View.useInitialFit(props.enabled);
        return {
          flow: useReactFlow(),
          measure: useUpdateNodeInternals(),
          initialized: useNodesInitialized(),
        };
      },
      { wrapper: createWrapper(), initialProps: { enabled } },
    );

  it("fits once the nodes initialize", async () => {
    const { result } = renderInitialFit(true);
    act(() => result.current.measure("a"));
    await waitFor(() => expect(result.current.initialized).toBe(true));
    await waitFor(() => expect(result.current.flow.getViewport()).toEqual(FITTED));
  });

  it("does not fit again while it stays enabled", async () => {
    const { result, rerender } = renderInitialFit(true);
    act(() => result.current.measure("a"));
    await waitFor(() => expect(result.current.flow.getViewport()).toEqual(FITTED));
    act(() => void result.current.flow.setViewport({ x: 0, y: 0, zoom: 1 }));
    rerender({ enabled: true });
    expect(result.current.flow.getViewport()).toEqual({ x: 0, y: 0, zoom: 1 });
  });

  it("fits again after a disable and re-enable cycle", async () => {
    const { result, rerender } = renderInitialFit(true);
    act(() => result.current.measure("a"));
    await waitFor(() => expect(result.current.flow.getViewport()).toEqual(FITTED));
    act(() => void result.current.flow.setViewport({ x: 0, y: 0, zoom: 1 }));
    rerender({ enabled: false });
    rerender({ enabled: true });
    await waitFor(() => expect(result.current.flow.getViewport()).toEqual(FITTED));
  });

  it("does not fit while disabled", async () => {
    const { result } = renderInitialFit(false);
    act(() => result.current.measure("a"));
    await act(() => sleep.sleep(TimeSpan.milliseconds(100)));
    expect(result.current.flow.getViewport()).toEqual({ x: 0, y: 0, zoom: 1 });
  });
});

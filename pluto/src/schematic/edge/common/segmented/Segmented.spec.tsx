// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { scheduler } from "@synnaxlabs/x";
import { act, fireEvent, render } from "@testing-library/react";
import { type Node, ReactFlowProvider, useReactFlowStoreApi } from "@xyflow/react";
import { useLayoutEffect } from "react";
import { describe, expect, it, vi } from "vitest";

import { Lines } from "@/schematic/edge/common/lines";
import { Segmented } from "@/schematic/edge/common/segmented";
import { diagram } from "@/vis/diagram/aether";

const { CORNER_ATTRIBUTE: CORNER, PART_ATTRIBUTE: PART } = Segmented;

const SIZE = { width: 40, height: 40 };

const NODES: Node[] = [
  { id: "a", position: { x: 0, y: 0 }, measured: SIZE, data: {} },
  { id: "b", position: { x: 400, y: 0 }, measured: SIZE, data: {} },
];

const LINE: Lines.Line = {
  key: "edge",
  points: [
    { x: 38, y: 20 },
    { x: 200, y: 20 },
    { x: 200, y: 60 },
    { x: 402, y: 60 },
  ],
  bridges: [],
  gaps: [],
  variant: "pipe",
  strokeWidth: 2,
  width: 10,
  tubular: true,
  labels: [],
};

const spec = Segmented.createSpec("pipe", "Pipe", "tube", Lines.tubeWidth);

/** LabelHost gives the edge's HTML layer a place to render, as a flow does. */
const LabelHost = (): null => {
  const { optionsStore } = useReactFlowStoreApi();
  useLayoutEffect(() => {
    const domNode = document.createElement("div");
    domNode.appendChild(document.createElement("div")).className =
      "react-flow__edgelabel-renderer";
    document.body.appendChild(domNode);
    optionsStore.setState({ domNode });
    return () => domNode.remove();
  }, [optionsStore]);
  return null;
};

const renderEdge = (
  selected = false,
  onChange = vi.fn(),
  config = spec.defaultConfig(),
) => {
  const lines = Lines.createStore();
  const { container } = render(
    <ReactFlowProvider defaultNodes={NODES}>
      <LabelHost />
      <Lines.Context value={lines}>
        <svg>
          <spec.Edge
            edgeKey="edge"
            source={diagram.createEndpoint(40, 20, "right")}
            target={diagram.createEndpoint(400, 60, "left")}
            sourceNode="a"
            targetNode="b"
            selected={selected}
            config={config}
            onChange={onChange}
          />
        </svg>
      </Lines.Context>
    </ReactFlowProvider>,
  );
  return { container, lines };
};

describe("Segmented", () => {
  it("should draw nothing before its line is laid out", () => {
    expect(renderEdge().container.querySelector("path")).toBeNull();
  });

  it("should select along the laid out line", () => {
    const { container, lines } = renderEdge();
    act(() => lines.commit([LINE]));
    const band = container.querySelector(".react-flow__edge-interaction");
    expect(band?.getAttribute("d")).toContain("M38,20");
    expect(Number(band?.getAttribute("stroke-width"))).toBeGreaterThan(LINE.width);
  });

  it("should draw its line only as a band past each side of the laid out line", () => {
    const { container, lines } = renderEdge();
    act(() => lines.commit([LINE]));
    const path = container.querySelector<SVGPathElement>(".react-flow__edge-path");
    expect(path?.classList).toContain("pluto-diagram-edge__band");
    expect(parseFloat(path?.style.strokeWidth ?? "")).toBeGreaterThan(LINE.width);
  });

  it("should show a handle on each run when selected", () => {
    const { container, lines } = renderEdge(true);
    act(() => lines.commit([LINE]));
    expect(container.querySelectorAll(`[${PART}]`)).toHaveLength(3);
  });

  it("should show a handle on each corner when selected", () => {
    const { container, lines } = renderEdge(true);
    act(() => lines.commit([LINE]));
    const corners = container.querySelectorAll(`[${CORNER}]`);
    expect([...corners].map((c) => c.getAttribute(CORNER))).toEqual(["1", "2"]);
  });

  it("should join a corner dropped on the corner beside it", async () => {
    const onChange = vi.fn();
    const { container, lines } = renderEdge(true, onChange);
    const at = (x: number, y: number) => ({ x, y });
    act(() =>
      lines.commit([
        {
          ...LINE,
          points: [
            at(38, 20),
            at(100, 20),
            at(140, 60),
            at(140, 100),
            at(180, 140),
            at(402, 140),
          ],
        },
      ]),
    );
    const corner = container.querySelector(`[${CORNER}="3"]`);
    expect(corner).not.toBeNull();
    const pointer = { pointerId: 1, button: 0, isPrimary: true };
    fireEvent.pointerDown(corner as Element, { ...pointer, clientX: 0, clientY: 0 });
    fireEvent.pointerMove(window, { ...pointer, clientX: 0, clientY: -37 });
    await scheduler.nextFrame();
    fireEvent.pointerUp(window, { ...pointer, clientX: 0, clientY: -37 });
    expect(onChange).toHaveBeenCalledWith({
      bends: [at(100, 20), at(220, 140)],
      segments: [],
    });
  });

  it("should edit its label in place on a double click", async () => {
    const onChange = vi.fn();
    const label = { text: "LOX", level: "small" as const, positions: [] };
    const { container, lines } = renderEdge(false, onChange, {
      ...spec.defaultConfig(),
      label,
    });
    const copy: Lines.Label = {
      text: "LOX",
      size: 10,
      at: { x: 100, y: 10 },
      angle: 0,
      along: 0.3,
      below: false,
      index: 0,
      group: "edge",
      copies: 1,
    };
    act(() => lines.commit([{ ...LINE, labels: [copy] }]));
    fireEvent.doubleClick(container.querySelector(`[${Segmented.LABEL_ATTRIBUTE}]`)!);
    await act(async () => await scheduler.nextFrame());
    const field = document.querySelector<HTMLElement>("[contenteditable='true']");
    expect(field?.textContent).toBe("LOX");
    field!.innerText = "LOX fill";
    fireEvent.keyDown(field!, { key: "Enter" });
    expect(onChange).toHaveBeenCalledWith({ label: { ...label, text: "LOX fill" } });
    await act(async () => await scheduler.nextFrame());
    expect(document.querySelector("[contenteditable='true']")).toBeNull();
  });

  it("should move a label copy dragged across its line to the other side", async () => {
    const onChange = vi.fn();
    const label = {
      text: "LOX",
      level: "small" as const,
      positions: [{ along: 0.3, below: false }],
    };
    const { container, lines } = renderEdge(false, onChange, {
      ...spec.defaultConfig(),
      label,
    });
    const copy: Lines.Label = {
      text: "LOX",
      size: 10,
      at: { x: 100, y: 10 },
      angle: 0,
      along: 0.3,
      below: false,
      index: 0,
      group: "edge",
      copies: 1,
    };
    act(() => lines.commit([{ ...LINE, labels: [copy] }]));
    const grip = container.querySelector(`[${Segmented.LABEL_ATTRIBUTE}]`)!;
    const pointer = { pointerId: 1, button: 0, isPrimary: true };
    fireEvent.pointerDown(grip, { ...pointer, clientX: 100, clientY: 10 });
    fireEvent.pointerMove(window, { ...pointer, clientX: 100, clientY: 30 });
    await scheduler.nextFrame();
    fireEvent.pointerUp(window, { ...pointer, clientX: 100, clientY: 30 });
    expect(onChange).toHaveBeenCalledWith({
      label: { ...label, positions: [{ along: expect.closeTo(0.3), below: true }] },
    });
  });

  it("should cut a corner to 45° on a double click", () => {
    const onChange = vi.fn();
    const { container, lines } = renderEdge(true, onChange);
    act(() => lines.commit([LINE]));
    const corner = container.querySelector(`[${CORNER}="1"]`);
    expect(corner).not.toBeNull();
    fireEvent.doubleClick(corner as Element);
    expect(onChange).toHaveBeenCalledWith({
      bends: [
        { x: 180, y: 20 },
        { x: 200, y: 40 },
        { x: 200, y: 60 },
      ],
      segments: [],
    });
  });
});

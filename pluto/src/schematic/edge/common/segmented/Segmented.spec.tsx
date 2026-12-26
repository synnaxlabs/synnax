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
import {
  type Edge,
  type Node,
  ReactFlowProvider,
  useReactFlowStoreApi,
} from "@xyflow/react";
import { type RefObject, useLayoutEffect } from "react";
import { describe, expect, it, vi } from "vitest";

import { Lines } from "@/schematic/edge/common/lines";
import { Segmented } from "@/schematic/edge/common/segmented";
import { REGISTRY } from "@/schematic/edge/registry";
import { diagram } from "@/vis/diagram/aether";

const {
  CORNER_ATTRIBUTE: CORNER,
  END_ATTRIBUTE: END,
  PART_ATTRIBUTE: PART,
} = Segmented;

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
  draw: "tube",
  strokeWidth: 2,
  width: 10,
  labels: [],
};

const EDGES: Edge[] = [{ id: "edge", source: "a", target: "b" }];

/** laid returns a layout that holds only the lines and the given parts. */
const laid = (lines: Lines.Line[], parts?: Partial<Lines.Layout>): Lines.Layout => ({
  lines,
  bodies: new Map(),
  meets: new Map(),
  unrouted: new Set(),
  ...parts,
});

const { pipe: spec } = REGISTRY;

type Flow = ReturnType<typeof useReactFlowStoreApi>;

/** Probe hands the flow's stores to a spec. */
const Probe = ({ flow }: { flow: RefObject<Flow | null> }): null => {
  const store = useReactFlowStoreApi();
  useLayoutEffect(() => {
    flow.current = store;
  }, [flow, store]);
  return null;
};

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
  highlighted = false,
  { name = "", onNameChange = vi.fn() } = {},
) => {
  const lines = Lines.createStore();
  const flow: RefObject<Flow | null> = { current: null };
  const { container } = render(
    <ReactFlowProvider defaultNodes={NODES} defaultEdges={EDGES}>
      <LabelHost />
      <Probe flow={flow} />
      <Lines.Context value={lines}>
        <svg>
          <spec.Edge
            edgeKey="edge"
            source={diagram.createEndpoint(40, 20, "right")}
            target={diagram.createEndpoint(400, 60, "left")}
            sourceNode="a"
            targetNode="b"
            selected={selected}
            highlighted={highlighted}
            name={name}
            onNameChange={onNameChange}
            config={config}
            onChange={onChange}
          />
        </svg>
      </Lines.Context>
    </ReactFlowProvider>,
  );
  const isSelected = (): boolean | undefined =>
    flow.current?.edgesStore.getState().edges.find((e) => e.id === "edge")?.selected;
  return { container, lines, isSelected };
};

const POINTER = { pointerId: 1, button: 0, isPrimary: true };

/** drag presses at from, moves to, and lets go there. */
const drag = async (
  el: Element,
  from: { x: number; y: number },
  to: { x: number; y: number },
  init: Partial<PointerEventInit> = {},
): Promise<void> => {
  fireEvent.pointerDown(el, { ...POINTER, ...init, clientX: from.x, clientY: from.y });
  fireEvent.pointerMove(window, { ...POINTER, clientX: to.x, clientY: to.y });
  await act(async () => await scheduler.nextFrame());
  fireEvent.pointerUp(window, { ...POINTER, clientX: to.x, clientY: to.y });
};

const LOX_COPY: Lines.Label = {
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

describe("Segmented", () => {
  it("should draw nothing before its line is laid out", () => {
    expect(renderEdge().container.querySelector("path")).toBeNull();
  });

  it("should select along the laid out line", () => {
    const { container, lines } = renderEdge();
    act(() => lines.commit(laid([LINE])));
    const band = container.querySelector(".react-flow__edge-interaction");
    expect(band?.getAttribute("d")).toContain("M38,20");
    expect(Number(band?.getAttribute("stroke-width"))).toBeGreaterThan(LINE.width);
  });

  it("should draw its line only as a band past each side of the laid out line", () => {
    const { container, lines } = renderEdge();
    act(() => lines.commit(laid([LINE])));
    const path = container.querySelector<SVGPathElement>(".react-flow__edge-path");
    expect(path?.classList).toContain("pluto-diagram-edge__band");
    expect(parseFloat(path?.style.strokeWidth ?? "")).toBeGreaterThan(LINE.width);
  });

  it("should show a handle on each run when selected", () => {
    const { container, lines } = renderEdge(true);
    act(() => lines.commit(laid([LINE])));
    expect(container.querySelectorAll(`[${PART}]`)).toHaveLength(3);
  });

  it("should show a handle on each corner when selected", () => {
    const { container, lines } = renderEdge(true);
    act(() => lines.commit(laid([LINE])));
    const corners = container.querySelectorAll(`[${CORNER}]`);
    expect([...corners].map((c) => c.getAttribute(CORNER))).toEqual(["1", "2"]);
  });

  it("should join a corner dropped on the corner beside it", async () => {
    const onChange = vi.fn();
    const { container, lines } = renderEdge(true, onChange);
    const at = (x: number, y: number) => ({ x, y });
    act(() =>
      lines.commit(
        laid([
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
      ),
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
    const label = {
      text: "LOX",
      hidden: false,
      level: "small" as const,
      positions: [],
    };
    const { container, lines } = renderEdge(false, onChange, {
      ...spec.defaultConfig(),
      label,
    });
    act(() => lines.commit(laid([{ ...LINE, labels: [LOX_COPY] }])));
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

  it("should rename the line when its label draws its name", async () => {
    const onChange = vi.fn();
    const onNameChange = vi.fn();
    const { container, lines } = renderEdge(
      false,
      onChange,
      spec.defaultConfig(),
      false,
      { name: "LOX", onNameChange },
    );
    act(() => lines.commit(laid([{ ...LINE, labels: [LOX_COPY] }])));
    fireEvent.doubleClick(container.querySelector(`[${Segmented.LABEL_ATTRIBUTE}]`)!);
    await act(async () => await scheduler.nextFrame());
    const field = document.querySelector<HTMLElement>("[contenteditable='true']");
    expect(field?.textContent).toBe("LOX");
    field!.innerText = "LOX fill";
    fireEvent.keyDown(field!, { key: "Enter" });
    expect(onNameChange).toHaveBeenCalledWith("LOX fill");
    expect(onChange).not.toHaveBeenCalled();
    await act(async () => await scheduler.nextFrame());
    expect(document.querySelector("[contenteditable='true']")).toBeNull();
  });

  it("should move a label copy dragged across its line to the other side", async () => {
    const onChange = vi.fn();
    const label = {
      text: "LOX",
      hidden: false,
      level: "small" as const,
      positions: [{ along: 0.3, below: false }],
    };
    const { container, lines } = renderEdge(false, onChange, {
      ...spec.defaultConfig(),
      label,
    });
    act(() => lines.commit(laid([{ ...LINE, labels: [LOX_COPY] }])));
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

  describe("a drag on the body", () => {
    const BODY = ".pluto-diagram-edge__body";

    it("should slide the part under the pointer and select the line on release", async () => {
      const onChange = vi.fn();
      const { container, lines, isSelected } = renderEdge(false, onChange);
      act(() => lines.commit(laid([LINE])));
      await drag(container.querySelector(BODY)!, { x: 198, y: 40 }, { x: 228, y: 40 });
      expect(onChange).toHaveBeenCalledWith({
        bends: [
          { x: 230, y: 20 },
          { x: 230, y: 60 },
        ],
        segments: [],
      });
      expect(isSelected()).toBe(true);
    });

    it("should leave no step too small to see in the line", async () => {
      const onChange = vi.fn();
      const { container, lines } = renderEdge(false, onChange);
      const points = [
        { x: 38, y: 20 },
        { x: 100, y: 20 },
        { x: 100, y: 20.5 },
        { x: 200, y: 20.5 },
        { x: 200, y: 60 },
        { x: 402, y: 60 },
      ];
      act(() => lines.commit(laid([{ ...LINE, points }])));
      await drag(container.querySelector(BODY)!, { x: 198, y: 40 }, { x: 228, y: 40 });
      expect(onChange).toHaveBeenCalledWith({
        bends: [
          { x: 230, y: 20 },
          { x: 230, y: 60 },
        ],
        segments: [],
      });
    });

    it("should leave a press that stays still as a click", async () => {
      const onChange = vi.fn();
      const { container, lines, isSelected } = renderEdge(false, onChange);
      act(() => lines.commit(laid([LINE])));
      await drag(container.querySelector(BODY)!, { x: 198, y: 40 }, { x: 199, y: 41 });
      expect(onChange).not.toHaveBeenCalled();
      expect(isSelected()).toBeFalsy();
    });

    it("should leave an ⌥-drag to the pen, which branches", async () => {
      const onChange = vi.fn();
      const { container, lines } = renderEdge(false, onChange);
      act(() => lines.commit(laid([LINE])));
      await drag(
        container.querySelector(BODY)!,
        { x: 198, y: 40 },
        { x: 228, y: 40 },
        { altKey: true },
      );
      expect(onChange).not.toHaveBeenCalled();
    });
  });

  describe("an end grip", () => {
    const gripOf = (end: string): HTMLElement =>
      document.querySelector<HTMLElement>(`[${END}="${end}"]`)!;

    it("should sit back from a tee, so the tee's grip shows beside it", () => {
      const { lines } = renderEdge(true);
      act(() =>
        lines.commit(laid([LINE], { meets: new Map([["a", { x: 0, y: 0 }]]) })),
      );
      expect(gripOf("source").style).toMatchObject({ left: "54px", top: "20px" });
      expect(gripOf("target").style).toMatchObject({ left: "402px", top: "60px" });
    });

    it("should sit back at most half of a short part", () => {
      const { lines } = renderEdge(true);
      const points = [{ x: 38, y: 20 }, { x: 58, y: 20 }, ...LINE.points.slice(2)];
      act(() =>
        lines.commit(
          laid([{ ...LINE, points }], { meets: new Map([["a", { x: 0, y: 0 }]]) }),
        ),
      );
      expect(gripOf("source").style).toMatchObject({ left: "48px", top: "20px" });
    });
  });

  it("should mark its band while a junction it follows is under the pointer", () => {
    const { container, lines } = renderEdge();
    act(() => lines.commit(laid([LINE])));
    const band = () => container.querySelector(".pluto-diagram-edge__band");
    const FOLLOWS = "pluto-diagram-edge__band--follows";
    act(() => lines.setHot("b"));
    expect(band()?.classList).toContain(FOLLOWS);
    act(() => lines.setHot("c"));
    expect(band()?.classList).not.toContain(FOLLOWS);
  });

  it("should mark its band while the schematic outlines it", () => {
    const HIGHLIGHTED = "pluto-diagram-edge__band--highlighted";
    const band = (highlighted: boolean) => {
      const { container, lines } = renderEdge(
        false,
        vi.fn(),
        spec.defaultConfig(),
        highlighted,
      );
      act(() => lines.commit(laid([LINE])));
      return container.querySelector(".pluto-diagram-edge__band");
    };
    expect(band(true)?.classList).toContain(HIGHLIGHTED);
    expect(band(false)?.classList).not.toContain(HIGHLIGHTED);
  });

  it("should cut a corner to 45° on a double click", () => {
    const onChange = vi.fn();
    const { container, lines } = renderEdge(true, onChange);
    act(() => lines.commit(laid([LINE])));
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

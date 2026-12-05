// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, xy } from "@synnaxlabs/x";
import type { InternalNode, NodeChange as RFNodeChange } from "@xyflow/react";
import { afterEach, describe, expect, it } from "vitest";

import { Diagram } from "@/vis/diagram";

const node = (
  positionAbsolute: xy.XY,
  measured: { width?: number; height?: number },
): InternalNode =>
  ({ measured, internals: { positionAbsolute } }) as unknown as InternalNode;

const handle = (id: string, position: string) => ({
  id,
  position,
  x: 40,
  y: 10,
  width: 8,
  height: 8,
});

const internals = (
  positionAbsolute: xy.XY,
  ...source: ReturnType<typeof handle>[]
) => ({
  positionAbsolute,
  handleBounds: { source, target: [] },
});

describe("internalNodeBox", () => {
  it("builds a flow-coordinate box from the node's absolute position and dimensions", () => {
    const b = Diagram.internalNodeBox(
      node({ x: 500, y: 80 }, { width: 40, height: 30 }),
    );
    expect(box.topLeft(b)).toEqual(xy.construct(500, 80));
    expect(box.width(b)).toEqual(40);
    expect(box.height(b)).toEqual(30);
  });

  it("returns box.ZERO when the node is null", () => {
    expect(Diagram.internalNodeBox(null)).toEqual(box.ZERO);
  });

  it("returns box.ZERO when the node has not been measured yet", () => {
    expect(Diagram.internalNodeBox(node({ x: 500, y: 80 }, {}))).toEqual(box.ZERO);
  });
});

describe("nodeAt", () => {
  const at = (id: string, position: xy.XY, z: number): InternalNode =>
    ({
      id,
      measured: { width: 40, height: 40 },
      internals: { positionAbsolute: position, z },
    }) as unknown as InternalNode;
  const nodes = [at("low", { x: 0, y: 0 }, 1), at("high", { x: 20, y: 20 }, 2)];
  const all = (): boolean => true;

  it("should return the topmost node that holds the point", () => {
    expect(Diagram.nodeAt(nodes, { x: 30, y: 30 }, all)).toEqual("high");
    expect(Diagram.nodeAt(nodes, { x: 10, y: 10 }, all)).toEqual("low");
  });

  it("should skip the nodes that keep rejects", () => {
    expect(Diagram.nodeAt(nodes, { x: 30, y: 30 }, (k) => k !== "high")).toEqual("low");
  });

  it("should return null when no node holds the point", () => {
    expect(Diagram.nodeAt(nodes, { x: 100, y: 100 }, all)).toBeNull();
  });
});

describe("resolveEndpoint", () => {
  it.each([
    { side: "right", expected: { x: 148, y: 64 } },
    { side: "top", expected: { x: 144, y: 60 } },
    { side: "bottom", expected: { x: 144, y: 68 } },
    { side: "left", expected: { x: 140, y: 64 } },
  ])("places the point on the $side edge of the handle", ({ side, expected }) => {
    const geom = internals({ x: 100, y: 50 }, handle("a", side));
    expect(Diagram.resolveEndpoint(geom, "a")).toEqual({
      position: expected,
      orientation: side,
    });
  });

  it("returns null when the named handle is absent", () => {
    const geom = internals({ x: 100, y: 50 }, handle("a", "right"));
    expect(Diagram.resolveEndpoint(geom, "missing")).toBeNull();
  });

  it("uses the first handle when no handle is named", () => {
    const geom = internals(
      { x: 100, y: 50 },
      handle("a", "left"),
      handle("b", "right"),
    );
    expect(Diagram.resolveEndpoint(geom, "")?.orientation).toEqual("left");
  });
});

describe("portsOf", () => {
  it("should return the key, point, and side of each handle", () => {
    const geom = internals(
      { x: 100, y: 50 },
      handle("a", "left"),
      handle("b", "right"),
    );
    expect(Diagram.portsOf(geom)).toEqual([
      { param: "a", position: { x: 140, y: 64 }, orientation: "left" },
      { param: "b", position: { x: 148, y: 64 }, orientation: "right" },
    ]);
  });

  it("should give a handle with no key an empty param", () => {
    const geom = {
      positionAbsolute: { x: 100, y: 50 },
      handleBounds: { source: [{ ...handle("a", "top"), id: null }] },
    };
    expect(Diagram.portsOf(geom)).toEqual([
      { param: "", position: { x: 144, y: 60 }, orientation: "top" },
    ]);
  });

  it("should leave out a handle with no side", () => {
    const geom = internals({ x: 100, y: 50 }, handle("a", "center"));
    expect(Diagram.portsOf(geom)).toEqual([]);
  });
});

describe("snapHandlesOf", () => {
  it("should place each handle with a key from the top left of the node", () => {
    const geom = {
      positionAbsolute: { x: 100, y: 50 },
      handleBounds: {
        source: [handle("a", "right")],
        target: [{ ...handle("b", "left"), id: null }],
      },
    };
    expect(Diagram.snapHandlesOf(geom)).toEqual([
      { id: "a", offset: { x: 48, y: 14 }, side: "right" },
    ]);
  });
});

const dimensionsChange = (
  id: string,
  dimensions: { width: number; height: number } | null,
  resizing = false,
): RFNodeChange =>
  ({ type: "dimensions", id, dimensions, resizing }) as unknown as RFNodeChange;

describe("partitionNodeChanges", () => {
  it("collects finalized dimension changes into sizes", () => {
    const { sizes, passthrough, removed } = Diagram.partitionNodeChanges([
      dimensionsChange("a", { width: 40, height: 30 }),
    ]);
    expect(sizes).toEqual([["a", { width: 40, height: 30 }]]);
    expect(passthrough).toHaveLength(0);
    expect(removed).toHaveLength(0);
  });

  it("ignores dimension changes that are still resizing", () => {
    const { sizes } = Diagram.partitionNodeChanges([
      dimensionsChange("a", { width: 40, height: 30 }, true),
    ]);
    expect(sizes).toHaveLength(0);
  });

  it("ignores dimension changes with a zero width or height", () => {
    const { sizes } = Diagram.partitionNodeChanges([
      dimensionsChange("a", { width: 0, height: 30 }),
      dimensionsChange("b", { width: 40, height: 0 }),
    ]);
    expect(sizes).toHaveLength(0);
  });

  it("ignores dimension changes with null dimensions", () => {
    const { sizes } = Diagram.partitionNodeChanges([dimensionsChange("a", null)]);
    expect(sizes).toHaveLength(0);
  });

  it("collects removals and passes them through", () => {
    const change = { type: "remove", id: "a" } as unknown as RFNodeChange;
    const { removed, passthrough } = Diagram.partitionNodeChanges([change]);
    expect(removed).toEqual(["a"]);
    expect(passthrough).toEqual([change]);
  });

  it("passes non-dimension changes through", () => {
    const change = { type: "position", id: "a" } as unknown as RFNodeChange;
    const { passthrough, sizes, removed } = Diagram.partitionNodeChanges([change]);
    expect(passthrough).toEqual([change]);
    expect(sizes).toHaveLength(0);
    expect(removed).toHaveLength(0);
  });
});

const rect = (
  el: Element,
  x: number,
  y: number,
  width: number,
  height: number,
): void => {
  el.getBoundingClientRect = () =>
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
};

const appendNode = (root: HTMLElement): HTMLDivElement => {
  const node = document.createElement("div");
  node.className = "react-flow__node";
  root.appendChild(node);
  return node;
};

describe("selectNodesScreenBounds", () => {
  it("spans every node and the content rendered outside a node's own box", () => {
    const root = document.createElement("div");
    const a = appendNode(root);
    rect(a, 100, 100, 50, 50);
    const label = a.appendChild(document.createElement("span"));
    rect(label, 20, 110, 70, 20);
    const b = appendNode(root);
    rect(b, 300, 40, 50, 50);
    expect(Diagram.selectNodesScreenBounds(root)).toEqual(
      box.construct({ x: 20, y: 40 }, { x: 350, y: 150 }),
    );
  });

  it("ignores content without area", () => {
    // jsdom lays nothing out, so an unstubbed child reports a zero rect at the origin,
    // like hidden content would.
    const root = document.createElement("div");
    const a = appendNode(root);
    rect(a, 100, 100, 50, 50);
    a.appendChild(document.createElement("span"));
    expect(Diagram.selectNodesScreenBounds(root)).toEqual(
      box.construct({ x: 100, y: 100 }, { x: 150, y: 150 }),
    );
  });

  it("ignores content outside of nodes", () => {
    const root = document.createElement("div");
    const pane = root.appendChild(document.createElement("div"));
    rect(pane, 0, 0, 1000, 1000);
    const a = appendNode(root);
    rect(a, 100, 100, 50, 50);
    expect(Diagram.selectNodesScreenBounds(root)).toEqual(
      box.construct({ x: 100, y: 100 }, { x: 150, y: 150 }),
    );
  });

  it("returns null when no node is rendered", () => {
    expect(Diagram.selectNodesScreenBounds(document.createElement("div"))).toBeNull();
  });

  describe("selected", () => {
    const appendEdge = (root: HTMLElement, selected: boolean): SVGPathElement => {
      const edge = root.appendChild(
        document.createElementNS("http://www.w3.org/2000/svg", "g"),
      );
      edge.classList.add("react-flow__edge");
      if (selected) edge.classList.add("selected");
      return edge.appendChild(
        document.createElementNS("http://www.w3.org/2000/svg", "path"),
      );
    };

    it("spans only the selected nodes and their content", () => {
      const root = document.createElement("div");
      const a = appendNode(root);
      a.classList.add("selected");
      rect(a, 100, 100, 50, 50);
      const label = a.appendChild(document.createElement("span"));
      rect(label, 80, 110, 30, 20);
      rect(appendNode(root), 300, 40, 50, 50);
      expect(Diagram.selectNodesScreenBounds(root, true)).toEqual(
        box.construct({ x: 80, y: 100 }, { x: 150, y: 150 }),
      );
    });

    it("spans the selected edges", () => {
      const root = document.createElement("div");
      rect(appendNode(root), 100, 100, 50, 50);
      rect(appendEdge(root, true), 150, 120, 200, 10);
      rect(appendEdge(root, false), 0, 0, 10, 10);
      expect(Diagram.selectNodesScreenBounds(root, true)).toEqual(
        box.construct({ x: 150, y: 120 }, { x: 350, y: 130 }),
      );
    });

    it("returns null when nothing is selected", () => {
      const root = document.createElement("div");
      rect(appendNode(root), 100, 100, 50, 50);
      expect(Diagram.selectNodesScreenBounds(root, true)).toBeNull();
    });
  });
});

describe("measureNode", () => {
  const drawNode = (key: string): HTMLDivElement => {
    const el = document.body.appendChild(document.createElement("div"));
    el.setAttribute("data-id", key);
    rect(el, 100, 50, 80, 40);
    return el;
  };

  const appendHandle = (
    el: HTMLElement,
    className: string,
    x: number,
    y: number,
    id?: string,
  ): void => {
    const h = el.appendChild(document.createElement("div"));
    h.className = className;
    if (id != null) h.setAttribute("data-handleid", id);
    rect(h, x, y, 8, 8);
  };

  afterEach(() => document.body.replaceChildren());

  it("should scale the drawn box and the handle centers to the diagram", () => {
    const el = drawNode("n1");
    appendHandle(el, "react-flow__handle react-flow__handle-left", 96, 66, "1");
    appendHandle(el, "react-flow__handle react-flow__handle-right", 176, 66, "2");
    const layout = Diagram.measureNode("n1", { x: 10, y: 20 }, 2);
    expect(layout.box).toEqual(
      box.construct({ x: 10, y: 20 }, { width: 40, height: 20 }),
    );
    expect(layout.handles.map((h) => [h.param, h.orientation, h.position])).toEqual([
      ["1", "left", { x: 0, y: 10 }],
      ["2", "right", { x: 40, y: 10 }],
    ]);
  });

  it("should throw when the canvas does not draw the node", () => {
    expect(() => Diagram.measureNode("missing", xy.ZERO, 1)).toThrow(
      "cannot find node with key: missing",
    );
  });

  it("should throw when a handle has no side", () => {
    appendHandle(drawNode("n2"), "react-flow__handle", 0, 0);
    expect(() => Diagram.measureNode("n2", xy.ZERO, 1)).toThrow(
      "cannot find the side of a handle of node n2",
    );
  });
});

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/Schematic.css";
import "@xyflow/react/dist/base.css";

import { Haul } from "@synnaxlabs/lyra/haul";
import { renderThemed } from "@synnaxlabs/lyra/styletest";
import {
  type Node as RFNode,
  type NodeTypes,
  ReactFlow,
  ReactFlowProvider,
} from "@xyflow/react";
import { describe, expect, it, vi } from "vitest";

import { CSS } from "@/css";
import { Node } from "@/schematic/node";
import { createSynnaxWrapper } from "@/testutil";
import { symbolNode } from "@/vis/symbolNode/aether";

const SynnaxWrapper = createSynnaxWrapper({
  client: null,
  additionalRegistry: symbolNode.REGISTRY,
});
const NOOP = (): void => {};

/** viewBox reads the size of a drawing's view box. */
const viewBox = (markup: string): number[] =>
  /viewBox="([^"]+)"/.exec(markup)![1].split(" ").map(Number);

/** renderPart renders a built-in part that a pipe of outer width tube holds. */
const renderPart = async (name: string, tube?: number): Promise<SVGSVGElement> => {
  const Symbol = Node.REGISTRY.symbol.Node;
  const config = Node.createConfig({
    variant: "symbol",
    spec: { type: "builtin", name },
  });
  const nodeTypes: NodeTypes = {
    part: ({ id }) => (
      <Symbol nodeKey={id} selected={false} config={config} onConfigChange={NOOP} />
    ),
  };
  const nodes: RFNode[] = [
    { id: "p", type: "part", position: { x: 100, y: 100 }, data: {} },
  ];
  const occupied = Node.Handle.occupiedOf(
    tube == null
      ? []
      : [
          {
            key: "pipe",
            source: { node: "p", param: "1" },
            target: { node: "x", param: "1" },
            tube: { width: tube, wall: 1.5 },
          },
        ],
  );
  const { container } = await renderThemed(
    <SynnaxWrapper>
      <div style={{ width: 600, height: 600 }}>
        <Haul.Provider>
          <ReactFlowProvider>
            <Node.Handle.OccupiedProvider value={occupied}>
              <ReactFlow
                className={CSS.B("schematic")}
                nodes={nodes}
                nodeTypes={nodeTypes}
                defaultViewport={{ x: 0, y: 0, zoom: 1 }}
              />
            </Node.Handle.OccupiedProvider>
          </ReactFlowProvider>
        </Haul.Provider>
      </div>
    </SynnaxWrapper>,
  );
  return await vi.waitFor(() => {
    const svg = container.querySelector<SVGSVGElement>(`.${CSS.B("symbol")} svg`);
    if (svg == null) throw new Error("no drawing");
    return svg;
  });
};

describe("Flange parts", () => {
  it.each(["flange", "blind_flange"])(
    "should draw the %s for a pipe of width 10 in the symbols toolbar",
    (name) => {
      const spec = Node.BUILTINS.get(name)!;
      // Two rings 2.5 wide with a 1.5 seam, 3 out of each wall of a pipe 10 wide.
      expect(viewBox(spec.drawing.markup)).toEqual([0, 0, 6.5, 16]);
    },
  );

  it("should give a flange a handle at each ring and a blind flange one", () => {
    expect(Node.BUILTINS.get("flange")!.handles.map(({ key }) => key)).toEqual([
      "1",
      "2",
    ]);
    expect(Node.BUILTINS.get("blind_flange")!.handles.map(({ key }) => key)).toEqual([
      "1",
    ]);
  });

  it.each([
    [6, 12],
    [14, 20],
    [20, 26],
  ])("should stand 3 out of the walls of a pipe %i wide", async (tube, height) => {
    const svg = await renderPart("flange", tube);
    expect(svg.viewBox.baseVal.height).toBe(height);
    const { width, height: drawn } = svg.getBoundingClientRect();
    expect(width).toBeCloseTo(6.5, 1);
    expect(drawn).toBeCloseTo(height, 1);
  });

  it("should draw its rings in the symbol's color", async () => {
    const svg = await renderPart("flange", 10);
    const rings = svg.querySelectorAll("rect");
    expect(rings).toHaveLength(2);
    const probe = document.createElementNS("http://www.w3.org/2000/svg", "rect");
    probe.style.fill = "var(--pluto-symbol-display)";
    svg.appendChild(probe);
    const symbolColor = getComputedStyle(probe).fill;
    probe.remove();
    for (const ring of rings) expect(getComputedStyle(ring).fill).toBe(symbolColor);
  });

  it("should keep its ports on the pipe's center line at every width", async () => {
    const portY = async (tube?: number): Promise<number> => {
      const svg = await renderPart("flange", tube);
      const node = svg.closest(".react-flow__node");
      const port = node?.querySelector(".pluto-handle__1");
      if (node == null || port == null) throw new Error("no port");
      const r = port.getBoundingClientRect();
      return r.top + r.height / 2 - node.getBoundingClientRect().top;
    };
    const rest = await portY();
    for (const tube of [6, 14, 20]) expect(await portY(tube)).toBeCloseTo(rest, 0);
  });
});

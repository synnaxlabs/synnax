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
import type { location, xy } from "@synnaxlabs/x";
import {
  type Edge,
  type EdgeProps,
  Handle,
  type Node as RFNode,
  type NodeTypes,
  Position,
  ReactFlow,
  ReactFlowProvider,
} from "@xyflow/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";

import { CSS } from "@/css";
import { Node } from "@/schematic/node";
import { createSynnaxWrapper } from "@/testutil";
import { symbolNode } from "@/vis/symbolNode/aether";

const SCALES = [1, 2];
const TOLERANCE = 0.1;
/** EDGE is how far past a handle's center an edge leaves it: half a handle's width. */
const EDGE = 3;
const NOOP = (): void => {};
const SynnaxWrapper = createSynnaxWrapper({
  client: null,
  additionalRegistry: symbolNode.REGISTRY,
});

const Target = (): ReactElement => (
  <div>
    <Handle id="target" type="target" position={Position.Left} />
  </div>
);

interface RenderProps {
  name: string;
  /** The key of the handle that the edge leaves from. */
  handle: string;
  orientation: location.Outer;
  scale: number;
}

/**
 * Renders the builtin symbol with an edge from the handle.
 * @returns the rendered container and where the edge leaves the symbol.
 */
const renderSymbol = async ({ name, handle, orientation, scale }: RenderProps) => {
  let end: xy.XY | null = null;
  const Recorder = ({ sourceX, sourceY }: EdgeProps): null => {
    end = { x: sourceX, y: sourceY };
    return null;
  };
  const SymbolNode = Node.REGISTRY.symbol.Node;
  const config = Node.createConfig({
    variant: "symbol",
    spec: { type: "builtin", name },
    orientation,
    scale,
  });
  const nodeTypes: NodeTypes = {
    symbol: ({ id }) => (
      <SymbolNode nodeKey={id} selected={false} config={config} onConfigChange={NOOP} />
    ),
    target: Target,
  };
  const nodes: RFNode[] = [
    { id: "symbol", type: "symbol", position: { x: 100, y: 100 }, data: {} },
    { id: "target", type: "target", position: { x: 400, y: 400 }, data: {} },
  ];
  const edges: Edge[] = [
    {
      id: "edge",
      type: "recorder",
      source: "symbol",
      sourceHandle: handle,
      target: "target",
      targetHandle: "target",
    },
  ];
  const { container } = await renderThemed(
    <SynnaxWrapper>
      <div style={{ width: 800, height: 800 }}>
        <Haul.Provider>
          <ReactFlowProvider>
            <ReactFlow
              className={CSS.B("schematic")}
              nodes={nodes}
              edges={edges}
              nodeTypes={nodeTypes}
              edgeTypes={{ recorder: Recorder }}
              defaultViewport={{ x: 0, y: 0, zoom: 1 }}
            />
          </ReactFlowProvider>
        </Haul.Provider>
      </div>
    </SynnaxWrapper>,
  );
  await vi.waitFor(() => expect(end).not.toBeNull());
  const flow = container.querySelector(".react-flow");
  if (flow == null) throw new Error("flow not rendered");
  return { container, end: end!, origin: flow.getBoundingClientRect() };
};

/** HALF is a valve body's half length, from its center to a line port. */
const HALF = 41.5;

/** bodyCenter returns where the center of the valve's body sits on the screen, and how
 * many screen pixels one unit of its drawing takes. */
const bodyCenter = (container: Element, origin: DOMRect) => {
  const g = container.querySelector(
    '.react-flow__node-symbol svg g[transform^="translate"]',
  );
  if (!(g instanceof SVGGElement)) throw new Error("valve not rendered");
  const matrix = g.getScreenCTM();
  if (matrix == null) throw new Error("valve has no screen matrix");
  const p = new DOMPoint(0, 0).matrixTransform(matrix);
  return {
    x: p.x - origin.left,
    y: p.y - origin.top,
    unit: Math.hypot(matrix.a, matrix.b),
  };
};

/** LINE_PORTS are valves and the keys of their ports on the line through the body. */
const LINE_PORTS: Array<[name: string, handle: string]> = [
  ["solenoid_valve", "1"],
  ["solenoid_valve", "2"],
  ["globe_valve_pneumatic", "2"],
  ["spring_loaded_relief_valve", "1"],
  ["electric_regulator_motorized", "6"],
  ["electric_regulator_motorized", "7"],
  ["regulator_manual", "2"],
  ["check_valve", "1"],
];

/** STEM_PORTS are valves and the keys of their ports on top of the stem. */
const STEM_PORTS: Array<[name: string, handle: string]> = [
  ["regulator", "3"],
  ["regulator_manual", "1"],
  ["solenoid_valve", "4"],
  ["butterfly_valve_motor", "4"],
];

describe("Valve symbols", () => {
  describe.each(["left", "right"] as const)("%s", (orientation) => {
    describe.each(LINE_PORTS)("%s handle %s", (name, handle) => {
      it.each(SCALES)(
        "should sit on the line through the body at scale %d",
        async (scale) => {
          const { container, end, origin } = await renderSymbol({
            name,
            handle,
            orientation,
            scale,
          });
          const center = bodyCenter(container, origin);
          expect(Math.abs(end.y - center.y)).toBeLessThan(TOLERANCE);
          expect(
            Math.abs(Math.abs(end.x - center.x) - HALF * center.unit),
          ).toBeLessThan(EDGE);
        },
      );
    });

    describe.each(STEM_PORTS)("%s handle %s", (name, handle) => {
      it.each(SCALES)("should sit on the stem at scale %d", async (scale) => {
        const { container, end, origin } = await renderSymbol({
          name,
          handle,
          orientation,
          scale,
        });
        const center = bodyCenter(container, origin);
        expect(Math.abs(end.x - center.x)).toBeLessThan(TOLERANCE);
        // The right orientation turns the valve upside down.
        expect(Math.sign(center.y - end.y)).toBe(orientation === "left" ? 1 : -1);
      });
    });
  });

  it("should put a check valve's outlet at its seat", async () => {
    const { container, end, origin } = await renderSymbol({
      name: "check_valve",
      handle: "2",
      orientation: "left",
      scale: 1,
    });
    const center = bodyCenter(container, origin);
    expect(Math.abs(end.x - center.x)).toBeLessThan(EDGE);
    expect(Math.abs(end.y - center.y)).toBeLessThan(TOLERANCE);
  });

  describe("on a pipe", () => {
    /** ports returns the centers of a valve's line ports on a pipe of outer width
     * tube, from the top left of its node. */
    const ports = async (name: string, tube: number) => {
      const SymbolNode = Node.REGISTRY.symbol.Node;
      const config = Node.createConfig({
        variant: "symbol",
        spec: { type: "builtin", name },
      });
      const nodeTypes: NodeTypes = {
        symbol: ({ id }) => (
          <SymbolNode
            nodeKey={id}
            selected={false}
            config={config}
            onConfigChange={NOOP}
          />
        ),
      };
      const occupied = Node.Handle.occupiedOf([
        {
          key: "p",
          source: { node: "v", param: "1" },
          target: { node: "x", param: "1" },
          tube: { width: tube, wall: 1.5 },
        },
      ]);
      const { container } = await renderThemed(
        <SynnaxWrapper>
          <div style={{ width: 800, height: 800 }}>
            <Haul.Provider>
              <ReactFlowProvider>
                <Node.Handle.OccupiedProvider value={occupied}>
                  <ReactFlow
                    className={CSS.B("schematic")}
                    nodes={[
                      {
                        id: "v",
                        type: "symbol",
                        position: { x: 100, y: 100 },
                        data: {},
                      },
                    ]}
                    nodeTypes={nodeTypes}
                    defaultViewport={{ x: 0, y: 0, zoom: 1 }}
                  />
                </Node.Handle.OccupiedProvider>
              </ReactFlowProvider>
            </Haul.Provider>
          </div>
        </SynnaxWrapper>,
      );
      const node = await vi.waitUntil(() =>
        container.querySelector<HTMLElement>(".react-flow__node"),
      );
      const center = (key: string): xy.XY => {
        const r = node
          .querySelector(`.${CSS.BE("handle", key)}`)!
          .getBoundingClientRect();
        const n = node.getBoundingClientRect();
        return { x: r.x + r.width / 2 - n.x, y: r.y + r.height / 2 - n.y };
      };
      return { left: center("1"), right: center("2") };
    };

    it.each([6, 10, 20])(
      "should reach 1.75 pipe widths each side of its body on a pipe %i wide",
      async (tube) => {
        const { left, right } = await ports("solenoid_valve", tube);
        expect(right.x - left.x).toBeCloseTo(2 * 1.75 * tube, 0);
      },
    );

    it("should keep its body's center where it was at every width", async () => {
      const at = async (tube: number) => {
        const { left, right } = await ports("solenoid_valve", tube);
        return { x: (left.x + right.x) / 2, y: left.y };
      };
      const rest = await at(10);
      for (const tube of [6, 20]) {
        const p = await at(tube);
        expect(p.x).toBeCloseTo(rest.x, 0);
        expect(p.y).toBeCloseTo(rest.y, 0);
      }
    });
  });
});

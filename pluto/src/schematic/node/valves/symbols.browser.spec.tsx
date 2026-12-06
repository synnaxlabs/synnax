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
  /** name is the name of the builtin symbol. */
  name: string;
  /** handle is the key of the handle that the edge leaves from. */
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

const STEM_X = 44.5;

const renderRegulator = async (orientation: location.Outer, scale: number) => {
  const { container, end, origin } = await renderSymbol({
    name: "regulator",
    handle: "3",
    orientation,
    scale,
  });
  const path = container.querySelector(".react-flow__node-symbol svg path");
  if (!(path instanceof SVGPathElement)) throw new Error("regulator not rendered");
  const matrix = path.getScreenCTM();
  if (matrix == null) throw new Error("regulator has no screen matrix");
  const stem = new DOMPoint(STEM_X, 0).matrixTransform(matrix);
  return { handleX: end.x, stemX: stem.x - origin.left };
};

// Stored edges use handle "2", so it stays at the left of the motor.
const MOTOR_LEFT_HANDLE = "2";
const MOTOR_LEFT: xy.XY = { x: 31, y: 14 };

const renderMotorizedRegulator = async (orientation: location.Outer, scale: number) => {
  const { container, end, origin } = await renderSymbol({
    name: "electric_regulator_motorized",
    handle: MOTOR_LEFT_HANDLE,
    orientation,
    scale,
  });
  const motor = container.querySelector(".react-flow__node-symbol svg circle");
  const handle = container.querySelector(
    ".react-flow__node-symbol .react-flow__handle",
  );
  if (!(motor instanceof SVGCircleElement) || handle == null)
    throw new Error("regulator not rendered");
  const matrix = motor.getScreenCTM();
  if (matrix == null) throw new Error("regulator has no screen matrix");
  const point = new DOMPoint(MOTOR_LEFT.x, MOTOR_LEFT.y).matrixTransform(matrix);
  return {
    end,
    motorLeft: { x: point.x - origin.left, y: point.y - origin.top },
    handle: handle.getBoundingClientRect(),
  };
};

// The pipe enters both ends of the valve body on this line.
const RELIEF_PIPE_Y = 55;

const renderSpringLoadedRelief = async (
  handle: string,
  orientation: location.Outer,
  scale: number,
) => {
  const { container, end, origin } = await renderSymbol({
    name: "spring_loaded_relief_valve",
    handle,
    orientation,
    scale,
  });
  const path = container.querySelector(".react-flow__node-symbol svg path");
  if (!(path instanceof SVGPathElement)) throw new Error("valve not rendered");
  const matrix = path.getScreenCTM();
  if (matrix == null) throw new Error("valve has no screen matrix");
  const pipe = new DOMPoint(0, RELIEF_PIPE_Y).matrixTransform(matrix);
  return { handleY: end.y, pipeY: pipe.y - origin.top };
};

describe("Valve symbols", () => {
  describe("regulator", () => {
    describe.each(["left", "right"] as const)("%s", (orientation) => {
      it.each(SCALES)(
        "should center its top connection point on its stem at scale %d",
        async (scale) => {
          const { handleX, stemX } = await renderRegulator(orientation, scale);
          expect(Math.abs(handleX - stemX)).toBeLessThan(TOLERANCE);
        },
      );
    });
  });

  describe("electric regulator motorized", () => {
    describe.each(["left", "right", "top", "bottom"] as const)("%s", (orientation) => {
      it.each(SCALES)(
        "should attach an edge on handle 2 at the left of its motor at scale %d",
        async (scale) => {
          const { end, motorLeft, handle } = await renderMotorizedRegulator(
            orientation,
            scale,
          );
          expect(Math.abs(end.x - motorLeft.x)).toBeLessThanOrEqual(
            handle.width / 2 + TOLERANCE,
          );
          expect(Math.abs(end.y - motorLeft.y)).toBeLessThanOrEqual(
            handle.height / 2 + TOLERANCE,
          );
        },
      );
    });
  });

  describe("spring loaded relief valve", () => {
    describe.each(["left", "right"] as const)("%s", (orientation) => {
      describe.each(["1", "2"])("handle %s", (handle) => {
        it.each(SCALES)(
          "should sit on the line of the pipe at scale %d",
          async (scale) => {
            const { handleY, pipeY } = await renderSpringLoadedRelief(
              handle,
              orientation,
              scale,
            );
            expect(Math.abs(handleY - pipeY)).toBeLessThan(TOLERANCE);
          },
        );
      });
    });
  });
});

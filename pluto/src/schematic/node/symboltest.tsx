// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { color } from "@synnaxlabs/x";
import { type NodeTypes, ReactFlow, ReactFlowProvider } from "@xyflow/react";
import type { ReactElement } from "react";
import { vi } from "vitest";

import { CSS } from "@/css";
import { Node } from "@/schematic/node";
import { createReadings } from "@/schematic/node/common/custom/testutil";
import { resolveBuiltin } from "@/schematic/node/symbol/resolve";
import { createSynnaxWrapper } from "@/testutil";
import { symbolNode } from "@/vis/symbolNode/aether";

const SynnaxWrapper = createSynnaxWrapper({
  client: null,
  additionalRegistry: symbolNode.REGISTRY,
});

const NOOP = (): void => {};

/**
 * Renders the built-in on a pipe of outer width tube at its handle 1, and returns its
 * node.
 */
export const renderOnPipe = async (
  name: string,
  tube: number,
  scale?: number,
): Promise<HTMLElement> => {
  const SymbolNode = Node.REGISTRY.symbol.Node;
  const config = Node.createConfig({
    variant: "symbol",
    spec: { type: "builtin", name },
    scale,
  });
  const nodeTypes: NodeTypes = {
    symbol: ({ id }) => (
      <SymbolNode
        nodeKey={id}
        selected={false}
        config={config}
        name=""
        onNameChange={NOOP}
        onConfigChange={NOOP}
      />
    ),
  };
  const occupied = Node.Handle.occupiedOf([
    {
      key: "p",
      source: { node: "s", param: "1" },
      target: { node: "x", param: "1" },
      tube: { width: tube },
    },
  ]);
  const { container } = await renderThemed(
    <SynnaxWrapper>
      <div style={{ width: 400, height: 400 }}>
        <ReactFlowProvider>
          <Node.Handle.OccupiedProvider value={occupied}>
            <ReactFlow
              className={CSS.B("schematic")}
              nodes={[
                { id: "s", type: "symbol", position: { x: 100, y: 100 }, data: {} },
              ]}
              nodeTypes={nodeTypes}
              defaultViewport={{ x: 0, y: 0, zoom: 1 }}
            />
          </Node.Handle.OccupiedProvider>
        </ReactFlowProvider>
      </div>
    </SynnaxWrapper>,
  );
  return await vi.waitUntil(() =>
    container.querySelector<HTMLElement>(".react-flow__node"),
  );
};

/** MEDIUM is the node color that {@link draw} draws a built-in in. */
export const MEDIUM = color.construct("#2bc46b");

interface DrawnProps {
  name: string;
  values: Map<string, number>;
  tubes?: Map<string, number>;
  scale?: number;
}

/** Drawn draws the built-in device with each state at its value, as a node does. */
const Drawn = ({ name, values, tubes, scale }: DrawnProps): ReactElement => {
  const { spec, cycle } = resolveBuiltin(name, tubes, scale);
  if (spec == null) throw new Error(`${name} is not a built-in`);
  const readings = createReadings(spec, values);
  const paints = Node.Custom.usePaints(spec, readings, {
    builtin: true,
    nodeColor: MEDIUM,
  });
  return (
    <Node.Custom.MotionProvider>
      <Node.Primitive.Div>
        <Node.Custom.Drawing
          spec={spec}
          cycle={cycle}
          builtin
          paints={paints}
          readings={readings}
        />
      </Node.Primitive.Div>
    </Node.Custom.MotionProvider>
  );
};

/**
 * Draws the built-in with each state at its value, for the pipes tubes at scale, and
 * returns the container.
 */
export const draw = async (
  name: string,
  values: Map<string, number>,
  tubes?: Map<string, number>,
  scale?: number,
): Promise<Element> => {
  const { container } = await renderThemed(
    <SynnaxWrapper>
      <Drawn name={name} values={values} tubes={tubes} scale={scale} />
    </SynnaxWrapper>,
  );
  return container;
};

/** Waits for the first element of container that matches selector. */
export const find = async (container: Element, selector: string): Promise<SVGElement> =>
  await vi.waitUntil(() => container.querySelector<SVGElement>(selector));

/** @returns the values of a built-in whose active state is value. */
export const active = (value: number): Map<string, number> =>
  new Map([["active", value]]);

/** Renders the built-in as a node of a schematic, and returns the node. */
export const asNode = async (
  name: string,
  fields: Partial<schematic.SymbolNodeConfig> = {},
): Promise<HTMLElement> => {
  const SymbolNode = Node.REGISTRY.symbol.Node;
  const config = Node.createConfig({
    variant: "symbol",
    spec: { type: "builtin", name },
    ...fields,
  });
  const nodeTypes: NodeTypes = {
    symbol: ({ id }) => (
      <SymbolNode
        nodeKey={id}
        selected={false}
        config={config}
        name=""
        onNameChange={NOOP}
        onConfigChange={NOOP}
      />
    ),
  };
  const { container } = await renderThemed(
    <SynnaxWrapper>
      <div style={{ width: 600, height: 500 }}>
        <ReactFlowProvider>
          <ReactFlow
            className={CSS.B("schematic")}
            nodes={[
              { id: "s", type: "symbol", position: { x: 200, y: 100 }, data: {} },
            ]}
            nodeTypes={nodeTypes}
            defaultViewport={{ x: 0, y: 0, zoom: 1 }}
          />
        </ReactFlowProvider>
      </div>
    </SynnaxWrapper>,
  );
  return await vi.waitUntil(() =>
    container.querySelector<HTMLElement>(".react-flow__node"),
  );
};

/** @returns the center of el on the page. */
export const center = (el: Element): { x: number; y: number } => {
  const { left, top, width, height } = el.getBoundingClientRect();
  return { x: left + width / 2, y: top + height / 2 };
};

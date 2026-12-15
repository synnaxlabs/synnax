// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { type NodeTypes, ReactFlow, ReactFlowProvider } from "@xyflow/react";
import { vi } from "vitest";

import { CSS } from "@/css";
import { Node } from "@/schematic/node";
import { createSynnaxWrapper } from "@/testutil";
import { symbolNode } from "@/vis/symbolNode/aether";

const SynnaxWrapper = createSynnaxWrapper({
  client: null,
  additionalRegistry: symbolNode.REGISTRY,
});

const NOOP = (): void => {};

/** WALL is the width of a pipe's wall. */
const WALL = 1.5;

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
      <SymbolNode nodeKey={id} selected={false} config={config} onConfigChange={NOOP} />
    ),
  };
  const occupied = Node.Handle.occupiedOf([
    {
      key: "p",
      source: { node: "s", param: "1" },
      target: { node: "x", param: "1" },
      tube: { width: tube, wall: WALL },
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

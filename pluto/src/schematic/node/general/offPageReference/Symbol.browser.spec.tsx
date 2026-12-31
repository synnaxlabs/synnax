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

import { renderThemed } from "@synnaxlabs/lyra/styletest";
import type { location, xy } from "@synnaxlabs/x";
import { type NodeTypes, ReactFlow, ReactFlowProvider } from "@xyflow/react";
import { describe, expect, it, vi } from "vitest";

import { CSS } from "@/css";
import { Node } from "@/schematic/node";
import { OffPageReference } from "@/schematic/node/general/offPageReference";
import { createSynnaxWrapper } from "@/testutil";

const SynnaxWrapper = createSynnaxWrapper({ client: null });
const NOOP = (): void => {};
/** TOLERANCE is how far in px a handle center may sit from the edge it belongs on. */
const TOLERANCE = 2;

/**
 * Renders an off-page reference in a React Flow canvas.
 * @returns the center of each handle and the drawn arrow's box, all on the screen.
 */
const renderReference = async (orientation: location.Outer) => {
  const config = Node.createConfig({ variant: "off_page_reference", orientation });
  const nodeTypes: NodeTypes = {
    ref: ({ id }) => (
      <OffPageReference.spec.Node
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
      <div style={{ width: 800, height: 800 }}>
        <ReactFlowProvider>
          <ReactFlow
            className={CSS.B("schematic")}
            nodes={[{ id: "r", type: "ref", position: { x: 300, y: 300 }, data: {} }]}
            nodeTypes={nodeTypes}
            defaultViewport={{ x: 0, y: 0, zoom: 1 }}
          />
        </ReactFlowProvider>
      </div>
    </SynnaxWrapper>,
  );
  const node = await vi.waitUntil(() =>
    container.querySelector<HTMLElement>(".react-flow__node"),
  );
  const center = (key: string): xy.XY => {
    const r = node.querySelector(`.${CSS.BE("handle", key)}`)!.getBoundingClientRect();
    return { x: r.x + r.width / 2, y: r.y + r.height / 2 };
  };
  const arrow = node.querySelector(".pluto-arrow .wrapper")!.getBoundingClientRect();
  return { tip: center("1"), tail: center("2"), arrow };
};

/** EDGES are where the tip and the tail handles sit for each orientation. */
const EDGES: Array<
  [orientation: location.Outer, tip: location.Outer, tail: location.Outer]
> = [
  ["right", "right", "left"],
  ["left", "left", "right"],
  ["top", "top", "bottom"],
  ["bottom", "bottom", "top"],
];

const expectOnEdge = (point: xy.XY, box: DOMRect, edge: location.Outer): void => {
  const midX = box.left + box.width / 2;
  const midY = box.top + box.height / 2;
  const [x, y] =
    edge === "left"
      ? [box.left, midY]
      : edge === "right"
        ? [box.right, midY]
        : edge === "top"
          ? [midX, box.top]
          : [midX, box.bottom];
  expect(Math.abs(point.x - x), `x on the ${edge} edge`).toBeLessThanOrEqual(TOLERANCE);
  expect(Math.abs(point.y - y), `y on the ${edge} edge`).toBeLessThanOrEqual(TOLERANCE);
};

describe("OffPageReference handles", () => {
  it.each(EDGES)(
    "should put the handles on the edges when the reference points %s",
    async (orientation, tip, tail) => {
      const {
        tip: tipCenter,
        tail: tailCenter,
        arrow,
      } = await renderReference(orientation);
      expectOnEdge(tipCenter, arrow, tip);
      expectOnEdge(tailCenter, arrow, tail);
    },
  );
});

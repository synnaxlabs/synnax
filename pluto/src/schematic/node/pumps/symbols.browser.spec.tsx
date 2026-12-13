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
import type { xy } from "@synnaxlabs/x";
import { type NodeTypes, ReactFlow, ReactFlowProvider } from "@xyflow/react";
import { describe, expect, it, vi } from "vitest";

import { CSS } from "@/css";
import { Node } from "@/schematic/node";
import { createSynnaxWrapper } from "@/testutil";
import { symbolNode } from "@/vis/symbolNode/aether";

const NOOP = (): void => {};
const SynnaxWrapper = createSynnaxWrapper({
  client: null,
  additionalRegistry: symbolNode.REGISTRY,
});
/** WALL is the width of a pipe's wall. */
const WALL = 1.5;
/** TOLERANCE is how far, in pixels, a casing wall may sit from its pipe's wall. */
const TOLERANCE = 0.3;

/** The pumps whose suction stub leaves from a side, and the key of its handle. */
const SUCTIONS: Array<[name: string, handle: string]> = [
  ["pump", "1"],
  ["compressor", "1"],
  ["screw_pump", "1"],
  ["cavity_pump", "1"],
  ["turbo_compressor", "1"],
  ["roller_vane_compressor", "1"],
  ["liquid_ring_compressor", "1"],
  ["diaphragm_pump", "1"],
  ["piston_pump", "1"],
  ["ejection_pump", "1"],
  ["ejection_pump", "4"],
];

/** WIDE are the pumps whose casing holds the widest pipe. */
const WIDE = [
  "pump",
  "screw_pump",
  "turbo_compressor",
  "roller_vane_compressor",
  "liquid_ring_compressor",
];

interface Rendered {
  /** handle returns the center of a handle, from the top left of the flow. */
  handle: (key: string) => xy.XY;
  /** ends are the ends of each casing wall, from the top left of the flow. */
  ends: xy.XY[];
  /** box is the box the drawing keeps, from the top left of the flow. */
  box: DOMRect;
}

/** Renders the built-in pump at scale, with a pipe of outer width tube on each handle
 * of pipes. */
const renderPump = async (
  name: string,
  pipes: Array<[handle: string, tube: number]>,
  scale = 1,
): Promise<Rendered> => {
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
  const occupied = Node.Handle.occupiedOf(
    pipes.map(([handle, tube]) => ({
      key: `p${handle}`,
      source: { node: "p", param: handle },
      target: { node: `x${handle}`, param: "1" },
      tube: { width: tube, wall: WALL },
    })),
  );
  const { container } = await renderThemed(
    <SynnaxWrapper>
      <div style={{ width: 800, height: 800 }}>
        <Haul.Provider>
          <ReactFlowProvider>
            <Node.Handle.OccupiedProvider value={occupied}>
              <ReactFlow
                className={CSS.B("schematic")}
                nodes={[
                  { id: "p", type: "symbol", position: { x: 200, y: 200 }, data: {} },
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
  const walls = await vi.waitUntil(() => {
    const found = node.querySelectorAll<SVGPathElement>(".pluto-pump__wall");
    return found.length > 0 ? Array.from(found) : null;
  });
  const flow = container.querySelector(".react-flow");
  if (flow == null) throw new Error("flow not rendered");
  const origin = flow.getBoundingClientRect();
  const toFlow = (el: SVGGraphicsElement, at: DOMPoint): xy.XY => {
    const matrix = el.getScreenCTM();
    if (matrix == null) throw new Error("wall has no screen matrix");
    const p = at.matrixTransform(matrix);
    return { x: p.x - origin.left, y: p.y - origin.top };
  };
  const ends = walls.flatMap((w) => [
    toFlow(w, w.getPointAtLength(0)),
    toFlow(w, w.getPointAtLength(w.getTotalLength())),
  ]);
  const handle = (key: string): xy.XY => {
    const el = node.querySelector(`.${CSS.BE("handle", key)}`);
    if (el == null) throw new Error(`no handle ${key}`);
    const r = el.getBoundingClientRect();
    return { x: r.x + r.width / 2 - origin.left, y: r.y + r.height / 2 - origin.top };
  };
  const frame = node.querySelector(`.${CSS.BE("custom-drawing", "frame")}`);
  if (frame == null) throw new Error("drawing has no frame");
  const r = frame.getBoundingClientRect();
  return {
    handle,
    ends,
    box: new DOMRect(r.x - origin.left, r.y - origin.top, r.width, r.height),
  };
};

/** expectMeetsAt expects the casing walls that end at the port of handle key to stand
 * where the walls of a pipe of outer width tube do. */
const expectMeetsAt = ({ handle, ends }: Rendered, key: string, tube: number): void => {
  const port = handle(key);
  const across = key === "4" ? "x" : "y";
  const along = key === "4" ? "y" : "x";
  const meeting = ends
    .filter((e) => Math.abs(e[along] - port[along]) < 1)
    .map((e) => e[across] - port[across])
    .sort((a, b) => a - b);
  const half = tube / 2 - WALL / 2;
  expect(meeting).toHaveLength(2);
  expect(Math.abs(meeting[0] + half)).toBeLessThan(TOLERANCE);
  expect(Math.abs(meeting[1] - half)).toBeLessThan(TOLERANCE);
};

/** expectMeets expects a pump with one pipe, on handle key, to meet its walls. */
const expectMeets = async (name: string, key: string, tube: number, scale = 1) =>
  expectMeetsAt(await renderPump(name, [[key, tube]], scale), key, tube);

describe("Pump symbols", () => {
  describe.each(SUCTIONS)("%s handle %s", (name, key) => {
    it.each([
      [6, 1],
      [10, 1],
      [10, 2],
    ])("should meet the walls of a pipe %i wide at scale %i", async (tube, scale) => {
      await expectMeets(name, key, tube, scale);
    });
  });

  it.each(WIDE)("should meet the walls of a pipe 20 wide with %s", async (name) => {
    await expectMeets(name, "1", 20);
  });

  it.each(SUCTIONS.filter(([, key]) => key === "1").map(([name]) => name))(
    "should meet a suction pipe 12 wide and a discharge pipe 8 wide with %s",
    async (name) => {
      const rendered = await renderPump(name, [
        ["1", 12],
        ["2", 8],
      ]);
      expectMeetsAt(rendered, "1", 12);
      expectMeetsAt(rendered, "2", 8);
    },
  );

  it("should meet a motive pipe 12 wide and a suction stub 6 wide", async () => {
    const rendered = await renderPump("ejection_pump", [
      ["1", 12],
      ["4", 6],
    ]);
    expectMeetsAt(rendered, "1", 12);
    expectMeetsAt(rendered, "4", 6);
  });

  it.each([
    ["pump", 64],
    ["turbo_compressor", 66],
    ["screw_pump", 64],
  ])("should keep the box %s had, centered on its suction", async (name, frame) => {
    const { box, handle } = await renderPump(name, [["1", 10]]);
    const size = frame * Node.Primitive.BASE_SCALE;
    expect(box.width).toBeCloseTo(size, 0);
    expect(box.height).toBeCloseTo(size, 0);
    expect(handle("1").y).toBeCloseTo(box.y + box.height / 2, 0);
  });

  it("should raise the discharge of a volute above its suction", async () => {
    const { handle } = await renderPump("pump", [["1", 10]]);
    expect(handle("2").y).toBeLessThan(handle("1").y - 10);
  });
});

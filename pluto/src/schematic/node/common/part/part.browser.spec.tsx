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

/** HANDLES holds the handle keys of each line part. A redrawn part keeps the keys it
 * had, so stored pipes stay on their handles. */
const HANDLES: Record<string, string[]> = {
  bell_nozzle: ["1"],
  bellows: ["1", "2"],
  blind_flange: ["1"],
  burst_disc: ["1"],
  cap: ["1"],
  drain: ["1"],
  filter: ["1", "2"],
  flame_arrestor: ["1", "2"],
  flame_arrestor_detonation: ["1", "2"],
  flame_arrestor_explosion: ["1", "2"],
  flame_arrestor_fire_res: ["1", "2"],
  flame_arrestor_fire_res_detonation: ["1", "2"],
  flange: ["1", "2"],
  flow_straightener: ["1", "2", "3", "4"],
  heater_element: ["3", "4"],
  instrument_tap: ["1", "2"],
  orifice: ["1", "2"],
  orifice_plate: ["1", "2"],
  quick_connect: ["1", "2"],
  sight_glass: ["1", "2"],
  spectacle_blind: ["1", "2"],
  spectacle_blind_closed: ["1", "2"],
  spray_nozzle: ["1"],
  static_mixer: ["1", "2", "3", "4"],
  strainer: ["1", "2"],
  strainer_cone: ["1", "2"],
  thermowell: ["1", "2"],
  union: ["1", "2"],
  vent: ["1", "2"],
};

const PART_NAMES = Object.keys(HANDLES);

describe("Line parts", () => {
  it.each(PART_NAMES)("should keep the handle keys of the %s", (name) => {
    const spec = Node.BUILTINS.get(name);
    expect(spec?.handles.map(({ key }) => key)).toEqual(HANDLES[name]);
  });

  it.each(PART_NAMES)("should run its pipe on under the %s", (name) => {
    const config = Node.createConfig({
      variant: "symbol",
      spec: { type: "builtin", name },
    });
    expect(Node.routingOf(config)).toBe("under");
  });

  it.each(PART_NAMES)("should center the drawing of the %s on its pipe", (name) => {
    const spec = Node.BUILTINS.get(name)!;
    const [, , width, height] = viewBox(spec.drawing.markup);
    expect(spec.drawing.markup).toContain(
      `translate(${Math.round((width / 2) * 100) / 100} ${Math.round((height / 2) * 100) / 100})`,
    );
  });

  it("should leave the other built-ins where they route around", () => {
    const config = Node.createConfig({
      variant: "symbol",
      spec: { type: "builtin", name: "ball_valve" },
    });
    expect(Node.routingOf(config)).toBe("around");
  });

  it.each([
    [6, 14],
    [14, 22],
    [20, 28],
  ])(
    "should stand a flange 3 out of the walls of a pipe %i wide",
    async (tube, height) => {
      const svg = await renderPart("flange", tube);
      // The rings stand 3 out of each wall, and the drawing leaves 1 around them.
      expect(svg.viewBox.baseVal.height).toBe(height);
      expect(svg.getBoundingClientRect().height).toBeCloseTo(height, 1);
    },
  );

  it("should draw a flange's rings in the symbol's color, with a seam of ground", async () => {
    const svg = await renderPart("flange", 10);
    const shapes = [...svg.querySelectorAll("path")];
    expect(shapes).toHaveLength(3);
    const probe = (fill: string): string => {
      const el = document.createElementNS("http://www.w3.org/2000/svg", "rect");
      el.style.fill = fill;
      svg.appendChild(el);
      const out = getComputedStyle(el).fill;
      el.remove();
      return out;
    };
    const [ring, seam, other] = shapes.map((s) => getComputedStyle(s).fill);
    expect(ring).toBe(probe("var(--pluto-symbol-display)"));
    expect(other).toBe(ring);
    expect(seam).toBe(probe("var(--pluto-gray-l0)"));
  });

  it("should draw a wider part on a wider pipe", async () => {
    const thin = await renderPart("filter", 6);
    const thinHeight = thin.viewBox.baseVal.height;
    const wide = await renderPart("filter", 20);
    expect(wide.viewBox.baseVal.height - thinHeight).toBe(14);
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

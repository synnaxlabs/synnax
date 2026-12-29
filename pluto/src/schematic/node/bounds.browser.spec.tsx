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
import type { location } from "@synnaxlabs/x";
import { type NodeTypes, ReactFlow, ReactFlowProvider } from "@xyflow/react";
import { describe, expect, it, vi } from "vitest";

import { CSS } from "@/css";
import { Node } from "@/schematic/node";
import { DEFINITIONS } from "@/schematic/node/builtins";
import { createSynnaxWrapper } from "@/testutil";
import { symbolNode } from "@/vis/symbolNode/aether";

const Wrapper = createSynnaxWrapper({
  client: null,
  additionalRegistry: symbolNode.REGISTRY,
});
const SymbolNode = Node.REGISTRY.symbol.Node;
const createTypes = (side?: location.Outer): NodeTypes => ({
  symbol: ({ id, data }) => (
    <SymbolNode
      nodeKey={id}
      selected
      config={Node.createConfig({
        variant: "symbol",
        spec: { type: "builtin", name: id },
        scale: Number(data.scale),
        ...(side == null
          ? {}
          : {
              label: { text: "Unit 1" },
              places: { items: [{ item: "label", side }] },
              states: [{ key: "active", source: { type: "local", value: 1 } }],
            }),
      })}
      name=""
      onNameChange={() => {}}
      onConfigChange={() => {}}
    />
  ),
});

// The grip stays clear of the moving part at both limits of its travel.
const TRAVEL: Record<string, number> = {
  guard_switch: 14,
  linear_actuator: 18,
  displacement_sensor: 8,
};

const CASES = [...Node.BUILTINS.keys()];
const isPart = (name: string): boolean => DEFINITIONS.get(name)?.linePart === true;
const SIZED = CASES.filter((n) => DEFINITIONS.get(n)?.frame != null || isPart(n));
const PIPE_SIZED = new Set([
  "vent",
  "cap",
  "blind_flange",
  "drain",
  "flange",
  "instrument_tap",
  "union",
  "block_tee",
  "cross_junction",
  "olet_tee",
  "t_junction",
]);

const measure = (node: Element, scale: number, width: number): void => {
  const name = node.getAttribute("data-id")!;
  const bounds = (
    node.querySelector(".pluto-grid__bounds") ?? node
  ).getBoundingClientRect();
  const group = node.querySelector(".pluto-symbol__drawing > g")!;
  const drawing = group.getBoundingClientRect();
  // Pipe joins overlap the adjoining line by one canvas pixel.
  expect
    .soft(
      Math.max(
        bounds.left - drawing.left,
        drawing.right - bounds.right,
        bounds.top - drawing.top,
        drawing.bottom - bounds.bottom,
      ),
      name,
    )
    .toBeLessThan(1.1);
  if (PIPE_SIZED.has(name))
    expect
      .soft(node.querySelector(".react-flow__resize-control.handle"), name)
      .toBeNull();
  else
    for (const x of ["left", "right"] as const)
      for (const y of ["top", "bottom"] as const) {
        const grip = node
          .querySelector(`.react-flow__resize-control.handle.${x}.${y}`)!
          .getBoundingClientRect();
        expect
          .soft(Math.abs(grip.x + grip.width / 2 - bounds[x]), name)
          .toBeLessThan(1.1);
        expect
          .soft(Math.abs(grip.y + grip.height / 2 - bounds[y]), name)
          .toBeLessThan(1.1);
      }
  // An inline fitting can sit entirely on one wall of the pipe it straddles.
  const pipe = (width || 10 * scale) / 2;
  const frame = node.getBoundingClientRect();
  const axis = (frame.top + frame.bottom) / 2;
  let { top, bottom } = drawing;
  if (isPart(name)) {
    top = Math.min(top, axis - pipe);
    bottom = Math.max(bottom, axis + pipe);
  }
  // SVG reports the centerline of the thick strokes around the exchanger bends.
  group.querySelectorAll(".pluto-exchanger__wall").forEach((wall) => {
    const half = parseFloat(getComputedStyle(wall).strokeWidth) / 2;
    const rect = wall.getBoundingClientRect();
    top = Math.min(top, rect.top - half);
    bottom = Math.max(bottom, rect.bottom + half);
  });
  const gaps = {
    left: drawing.left - bounds.left,
    right: bounds.right - drawing.right - (TRAVEL[name] ?? 0) * scale,
    top: top - bounds.top,
    bottom: bounds.bottom - bottom,
  };
  // SVG geometry omits the stroke and the node adds a border. Allow the widest wall
  // plus the margin for a rounded end.
  for (const [side, gap] of Object.entries(gaps))
    expect.soft(gap, `${name} ${side}`).toBeLessThan(1.1 + 4 * scale);
};

const renderSymbols = async (
  names: string[],
  scale: number,
  width: number,
  side?: location.Outer,
) => {
  const occupied = Node.Handle.occupiedOf(
    width === 0
      ? []
      : names.flatMap((node) =>
          ["1", "2"].map((param) => ({
            key: node + param,
            source: { node, param },
            target: { node: `other${node}`, param },
            tube: { width },
          })),
        ),
  );
  const nodes = names.map((id) => ({
    id,
    type: "symbol",
    selected: true,
    position: { x: 300, y: 300 },
    data: { scale },
  }));
  const { container, unmount } = await renderThemed(
    <Wrapper>
      <div style={{ width: 800, height: 800 }}>
        <ReactFlowProvider>
          <Node.Handle.OccupiedProvider value={occupied}>
            <ReactFlow
              className={CSS.B("schematic")}
              nodes={nodes}
              nodeTypes={createTypes(side)}
              defaultViewport={{ x: 0, y: 0, zoom: 1 }}
            />
          </Node.Handle.OccupiedProvider>
        </ReactFlowProvider>
      </div>
    </Wrapper>,
  );
  await vi.waitFor(() =>
    expect(
      container.querySelectorAll(".react-flow__node .pluto-symbol__drawing > g"),
    ).toHaveLength(nodes.length),
  );

  return { container, unmount };
};

describe("Built-in symbol bounds", () => {
  it.each([
    ["horn", "right", ".pluto-control__on"],
    ["flare_stack", "top", ".pluto-stand__fire"],
    ["superconducting_magnet", "bottom", ".pluto-cryogenic__field"],
  ] as const)(
    "should keep the label beyond the active %s effect and the grip on the equipment",
    async (name, side, selector) => {
      const { container, unmount } = await renderSymbols([name], 2, 0, side);
      const node = container.querySelector(".react-flow__node")!;
      const effect = await vi.waitUntil(() => {
        const rect = node.querySelector(selector)?.getBoundingClientRect();
        return rect != null && rect.width > 0 && rect.height > 0 ? rect : null;
      });
      const label = node.querySelector(".pluto-symbol__label")!.getBoundingClientRect();
      const bounds = node.querySelector(".pluto-grid__bounds")!.getBoundingClientRect();
      const corner = side === "top" ? "top.right" : "bottom.right";
      const grip = node
        .querySelector(`.react-flow__resize-control.handle.${corner}`)!
        .getBoundingClientRect();
      const at =
        side === "right" ? grip.left + grip.width / 2 : grip.top + grip.height / 2;
      const gap = {
        right: label.left - effect.right,
        top: effect.top - label.bottom,
        bottom: label.top - effect.bottom,
      }[side];
      expect(label.width).toBeGreaterThan(0);
      expect(label.height).toBeGreaterThan(0);
      expect(gap).toBeGreaterThan(0);
      expect(Math.abs(at - bounds[side])).toBeLessThan(1.1);
      expect((effect[side] - at) * (side === "top" ? -1 : 1)).toBeGreaterThan(0);
      await unmount();
    },
  );

  it.each([0, 6, 10, 14, 20])(
    "should fit the grips to each drawing with pipe width %i",
    async (width) => {
      const names = width === 0 || width === 14 ? CASES : SIZED;
      const scale = width === 14 ? 2 : 1;
      const { container, unmount } = await renderSymbols(names, scale, width);
      container
        .querySelectorAll(".react-flow__node")
        .forEach((node) => measure(node, scale, width));
      await unmount();
    },
    30000,
  );
});

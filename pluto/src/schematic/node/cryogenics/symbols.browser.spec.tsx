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

import { computed, renderThemed, resolve } from "@synnaxlabs/lyra/styletest";
import { color } from "@synnaxlabs/x";
import { type NodeTypes, ReactFlow, ReactFlowProvider } from "@xyflow/react";
import type { ReactElement } from "react";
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
const MEDIUM = color.construct("#2bc46b");
/** WALL is the width of a pipe's wall. */
const WALL = 1.5;

interface DrawnProps {
  name: string;
  values: Map<string, number>;
}

/** Drawn draws the built-in with each state at its value, as a node does. */
const Drawn = ({ name, values }: DrawnProps): ReactElement => {
  const spec = Node.BUILTINS.get(name);
  if (spec == null) throw new Error(`${name} is not a built-in`);
  const paints = Node.Custom.usePaints(spec, values, {
    builtin: true,
    nodeColor: MEDIUM,
  });
  const readings = Object.fromEntries(
    [...values].map(([key, value]) => [key, { value }]),
  );
  return (
    <Node.Custom.MotionProvider>
      <Node.Primitive.Div>
        <Node.Custom.Drawing spec={spec} builtin paints={paints} readings={readings} />
      </Node.Primitive.Div>
    </Node.Custom.MotionProvider>
  );
};

const draw = async (name: string, values: Map<string, number>): Promise<Element> => {
  const { container } = await renderThemed(
    <SynnaxWrapper>
      <Drawn name={name} values={values} />
    </SynnaxWrapper>,
  );
  return container;
};

const find = async (container: Element, selector: string): Promise<SVGElement> =>
  await vi.waitUntil(() => container.querySelector<SVGElement>(selector));

const shown = (el: Element): boolean => computed(el, "display") !== "none";

const active = (value: number): Map<string, number> => new Map([["active", value]]);

describe("Vacuum and cryogenics", () => {
  describe.each([
    ["cryopump", ".pluto-cryogenic__frost"],
    ["ion_pump", ".pluto-cryogenic__glow"],
    ["residual_gas_analyzer", ".pluto-cryogenic__glow"],
    ["superconducting_magnet", ".pluto-cryogenic__field"],
    ["heat_switch", ".pluto-cryogenic__gas"],
  ])("%s", (name, selector) => {
    it("should show its part only while on", async () => {
      const on = await find(await draw(name, active(1)), selector);
      await vi.waitFor(() => expect(shown(on)).toBe(true));
      const off = await find(await draw(name, active(0)), selector);
      await vi.waitFor(() => expect(shown(off)).toBe(false));
    });

    it("should hide its part while no source sets its state", async () => {
      const el = await find(await draw(name, new Map()), selector);
      await vi.waitFor(() => expect(shown(el)).toBe(false));
    });
  });

  describe.each([
    ["leak_detector", ".pluto-cryogenic__rotor"],
    ["cold_head", ".pluto-cryogenic__rotor"],
    ["bake_out_heater", ".pluto-cryogenic__heater"],
    ["temperature_stage", ".pluto-cryogenic__heater"],
    ["superconducting_magnet", ".pluto-cryogenic__heater"],
  ])("%s", (name, selector) => {
    it("should light its part only while on", async () => {
      const rest = resolve("var(--pluto-gray-l9)", "stroke");
      const off = await find(await draw(name, active(0)), selector);
      await vi.waitFor(() => expect(computed(off, "stroke")).toBe(rest));
      const on = await find(await draw(name, active(1)), selector);
      await vi.waitFor(() => expect(computed(on, "stroke")).not.toBe(rest));
    });
  });

  describe.each(["leak_detector", "residual_gas_analyzer"])("%s", (name) => {
    it("should light its display only while on", async () => {
      const quiet = resolve("var(--pluto-gray-l7)", "fill");
      const off = await find(await draw(name, active(0)), ".pluto-cryogenic__lamp");
      await vi.waitFor(() => expect(computed(off, "fill")).toBe(quiet));
      const on = await find(await draw(name, active(1)), ".pluto-cryogenic__lamp");
      await vi.waitFor(() => expect(computed(on, "fill")).not.toBe(quiet));
    });
  });

  describe("vacuum_gauge", () => {
    it.each([
      [0, "inset(0px 100% 0px 0px)"],
      [40, "inset(0px 60% 0px 0px)"],
      [100, "inset(0px 0% 0px 0px)"],
    ])("should light its display up to %d", async (value, clip) => {
      const container = await draw("vacuum_gauge", new Map([["value", value]]));
      const reading = await find(container, ".pluto-cryogenic__reading");
      await vi.waitFor(() => expect(computed(reading, "clip-path")).toBe(clip));
    });
  });

  it("should draw the walls that hold a medium in the node color", async () => {
    const wall = await find(await draw("dewar", new Map()), ".pluto-cryogenic__wall");
    await vi.waitFor(() =>
      expect(computed(wall, "stroke")).toBe(resolve(color.hex(MEDIUM), "stroke")),
    );
  });

  it("should draw a vacuum's wall in the hollow gray, whatever its color", async () => {
    const container = await draw("vacuum_chamber", new Map());
    const walls = await find(container, '[stroke="var(--pluto-gray-l7)"]');
    await vi.waitFor(() =>
      expect(computed(walls, "stroke")).toBe(resolve("var(--pluto-gray-l7)", "stroke")),
    );
  });

  describe("on a pipe", () => {
    /** Renders the bake-out heater on a pipe of outer width tube, and returns its
     * node. */
    const onPipe = async (tube: number): Promise<HTMLElement> => {
      const SymbolNode = Node.REGISTRY.symbol.Node;
      const config = Node.createConfig({
        variant: "symbol",
        spec: { type: "builtin", name: "bake_out_heater" },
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
                    {
                      id: "s",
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
          </div>
        </SynnaxWrapper>,
      );
      return await vi.waitUntil(() =>
        container.querySelector<HTMLElement>(".react-flow__node"),
      );
    };

    it("should wrap its jacket around the width of its pipe", async () => {
      const heights: number[] = [];
      for (const tube of [6, 20]) {
        const node = await onPipe(tube);
        const heater = await vi.waitUntil(() =>
          node.querySelector<SVGGraphicsElement>(".pluto-cryogenic__heater"),
        );
        const jacket = heater.previousElementSibling?.previousElementSibling;
        if (!(jacket instanceof SVGGraphicsElement))
          throw new Error("expected the jacket before the seams and the element");
        heights.push(jacket.getBoundingClientRect().height);
      }
      expect(heights[1] - heights[0]).toBeCloseTo(14, 0);
    });
  });
});

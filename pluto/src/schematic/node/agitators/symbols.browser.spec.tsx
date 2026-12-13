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
const REST = "var(--pluto-gray-l9)";

interface DrawnProps {
  name: string;
  values: Map<string, number>;
}

/** Drawn draws the built-in agitator with each state at its value, as a node does. */
const Drawn = ({ name, values }: DrawnProps): ReactElement => {
  const spec = Node.BUILTINS.get(name);
  if (spec == null) throw new Error(`${name} is not a built-in`);
  const paints = Node.Custom.usePaints(spec, values, {
    builtin: true,
    nodeColor: MEDIUM,
  });
  return (
    <Node.Primitive.Div>
      <Node.Custom.Drawing spec={spec} builtin paints={paints} />
    </Node.Primitive.Div>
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

const active = (value: number): Map<string, number> => new Map([["active", value]]);

/** Renders the built-in as a node of a schematic, and returns the node. */
const asNode = async (name: string): Promise<HTMLElement> => {
  const SymbolNode = Node.REGISTRY.symbol.Node;
  const config = Node.createConfig({
    variant: "symbol",
    spec: { type: "builtin", name },
  });
  const nodeTypes: NodeTypes = {
    symbol: ({ id }) => (
      <SymbolNode nodeKey={id} selected={false} config={config} onConfigChange={NOOP} />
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

const center = (el: Element): { x: number; y: number } => {
  const { left, top, width, height } = el.getBoundingClientRect();
  return { x: left + width / 2, y: top + height / 2 };
};

/** frameOf returns the box that the drawing of a node keeps, once it draws. */
const frameOf = async (node: HTMLElement): Promise<HTMLElement> =>
  await vi.waitUntil(() =>
    node.querySelector<HTMLElement>(".pluto-custom-drawing__frame"),
  );

const handleOf = (node: HTMLElement, key: string): Element => {
  const handle = node.querySelector(`.react-flow__handle[data-handleid="${key}"]`);
  if (handle == null) throw new Error(`expected handle ${key}`);
  return handle;
};

describe("Agitators", () => {
  it.each(["agitator", "helical_agitator", "side_entry_agitator"])(
    "should draw the flange of %s in the node color",
    async (name) => {
      const ring = await find(await draw(name, new Map()), ".pluto--solid");
      await vi.waitFor(() =>
        expect(computed(ring, "fill")).toBe(resolve(color.hex(MEDIUM), "fill")),
      );
    },
  );

  it.each(["agitator", "sawtooth_disperser", "two_impeller_agitator"])(
    "should draw the impeller of %s gray while still and light it while it runs",
    async (name) => {
      const rest = resolve(REST, "fill");
      const still = await find(
        await draw(name, active(0)),
        ".pluto-agitator__impeller",
      );
      await vi.waitFor(() => expect(computed(still, "fill")).toBe(rest));
      const running = await find(
        await draw(name, active(1)),
        ".pluto-agitator__impeller",
      );
      await vi.waitFor(() => expect(computed(running, "fill")).not.toBe(rest));
    },
  );

  it.each(["cross_beam_agitator", "anchor_agitator", "helical_agitator"])(
    "should light the bars of %s while it runs",
    async (name) => {
      const rest = resolve(REST, "stroke");
      const still = await find(await draw(name, active(0)), ".pluto-agitator__arms");
      await vi.waitFor(() => expect(computed(still, "stroke")).toBe(rest));
      const running = await find(await draw(name, active(1)), ".pluto-agitator__arms");
      await vi.waitFor(() => expect(computed(running, "stroke")).not.toBe(rest));
    },
  );

  describe.each([
    ["agitator", 70.4, 68.8],
    ["cross_beam_agitator", 69.6, 69.6],
    ["anchor_agitator", 69.6, 69.6],
  ])("%s as a node", (name, width, height) => {
    it("should keep its box, with its mount at its bottom's middle", async () => {
      const node = await asNode(name);
      const frame = await frameOf(node);
      expect(frame.style.getPropertyValue("--pluto-custom-drawing-frame-width")).toBe(
        `${width}px`,
      );
      expect(frame.style.getPropertyValue("--pluto-custom-drawing-frame-height")).toBe(
        `${height}px`,
      );
      const box = frame.getBoundingClientRect();
      const mount = center(handleOf(node, "4"));
      expect(mount.x).toBeCloseTo(box.left + box.width / 2, 0);
      expect(mount.y).toBeCloseTo(box.bottom, 0);
    });

    it("should hang its shaft and impeller below its box", async () => {
      const node = await asNode(name);
      const box = (await frameOf(node)).getBoundingClientRect();
      const svg = node.querySelector("svg");
      if (svg == null) throw new Error("expected the drawing");
      const drawn = svg.getBoundingClientRect();
      expect(drawn.bottom).toBeGreaterThan(box.bottom + 100);
      expect(drawn.top).toBeGreaterThanOrEqual(box.top - 1);
    });
  });

  it("should keep the rotary mixer's box, centered on its line", async () => {
    const node = await asNode("rotary_mixer");
    const frame = await frameOf(node);
    expect(frame.style.getPropertyValue("--pluto-custom-drawing-frame-width")).toBe(
      "40px",
    );
    expect(frame.style.getPropertyValue("--pluto-custom-drawing-frame-height")).toBe(
      "26.4px",
    );
    const box = frame.getBoundingClientRect();
    const [inlet, outlet] = ["1", "2"].map((k) => center(handleOf(node, k)));
    expect(inlet.y).toBeCloseTo(box.top + box.height / 2, 0);
    expect(outlet.y).toBeCloseTo(inlet.y, 1);
    expect(inlet.x).toBeLessThan(outlet.x);
  });
});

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

interface DrawnProps {
  name: string;
  values: Map<string, number>;
}

/** Drawn draws the built-in device with each state at its value, as a node does. */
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

const SHAPES = "path, circle, ellipse, rect, text";

/** shown returns whether every shape of el shows: el itself, or each shape in it when
 * it is a group, since looks hide shapes and never groups. */
const shown = (el: Element): boolean => {
  const shapes = el.matches(SHAPES) ? [el] : [...el.querySelectorAll(SHAPES)];
  if (shapes.length === 0) throw new Error("expected shapes to show");
  const showing = shapes.map((s) => computed(s, "display") !== "none");
  if (new Set(showing).size > 1) throw new Error("expected the shapes to show as one");
  return showing[0];
};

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
      <div style={{ width: 600, height: 400 }}>
        <ReactFlowProvider>
          <ReactFlow
            className={CSS.B("schematic")}
            nodes={[
              { id: "s", type: "symbol", position: { x: 200, y: 150 }, data: {} },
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

describe("Control", () => {
  it.each(["daq_chassis", "plc", "network_switch"])(
    "should light the lamps of %s only while it runs",
    async (name) => {
      const lit = "path.pluto-control__on";
      const stopped = await find(await draw(name, active(0)), lit);
      await vi.waitFor(() => expect(shown(stopped)).toBe(false));
      const running = await find(await draw(name, active(1)), lit);
      await vi.waitFor(() => expect(shown(running)).toBe(true));
      expect(computed(running, "fill")).toBe(resolve("var(--pluto-success-z)", "fill"));
    },
  );

  it("should set each word at its own size and color over the theme's text", async () => {
    const container = await draw("plc", active(1));
    const words = [...container.querySelectorAll("text")];
    const err = words.find((w) => w.textContent === "ERR");
    if (err == null) throw new Error("expected the ERR legend");
    expect(computed(err, "font-size")).toBe("5.5px");
    expect(computed(err, "fill")).toBe(resolve("var(--pluto-gray-l9)", "fill"));
    expect(computed(err, "font-family")).toBe(
      resolve("var(--pluto-code-font-family)", "font-family"),
    );
  });

  it("should raise the head of a released stop and drop it while pressed", async () => {
    // A part hides once the enumeration of its state loads, so each spec waits on the
    // part that hides.
    const released = await draw("emergency_stop", active(0));
    const lowered = await find(released, ".pluto-control__on");
    await vi.waitFor(() => expect(shown(lowered)).toBe(false));
    const high = await find(released, ".pluto-control__off");
    expect(shown(high)).toBe(true);
    const pressed = await draw("emergency_stop", active(1));
    const raised = await find(pressed, ".pluto-control__off");
    await vi.waitFor(() => expect(shown(raised)).toBe(false));
    const low = await find(pressed, ".pluto-control__on");
    expect(shown(low)).toBe(true);
    expect(low.getBoundingClientRect().top).toBeGreaterThan(
      high.getBoundingClientRect().top,
    );
  });

  it("should light each tier of a stack light by its own state", async () => {
    const container = await draw(
      "stack_light",
      new Map([
        ["red", 0],
        ["amber", 1],
        ["green", 0],
      ]),
    );
    const red = await find(container, ".pluto-control__red");
    await vi.waitFor(() => expect(shown(red)).toBe(false));
    expect(shown(await find(container, ".pluto-control__green"))).toBe(false);
    expect(shown(await find(container, ".pluto-control__amber"))).toBe(true);
  });

  it("should tint a light's glass in the color of its state, and glow while on", async () => {
    const off = await draw("light", active(0));
    const dark = await find(off, ".pluto-control__glow");
    await vi.waitFor(() => expect(shown(dark)).toBe(false));
    const glass = await find(off, ".pluto-control__glass");
    expect(computed(glass, "fill")).toBe(resolve(color.hex(MEDIUM), "fill"));
    const on = await draw("light", active(1));
    const glow = await find(on, ".pluto-control__glow");
    await vi.waitFor(() => expect(shown(glow)).toBe(true));
    expect(computed(glow, "fill")).toBe(resolve(color.hex(MEDIUM), "fill"));
  });

  it("should keep the light's box, with its drawing centered on the box", async () => {
    const node = await asNode("light");
    const frame = await vi.waitUntil(() =>
      node.querySelector<HTMLElement>(".pluto-custom-drawing__frame"),
    );
    expect(frame.style.getPropertyValue("--pluto-custom-drawing-frame-width")).toBe(
      "51.2px",
    );
    expect(frame.style.getPropertyValue("--pluto-custom-drawing-frame-height")).toBe(
      "51.2px",
    );
    const svg = frame.querySelector("svg");
    if (svg == null) throw new Error("expected the drawing in its frame");
    const [drawn, box] = [center(svg), center(frame)];
    expect(drawn.x).toBeCloseTo(box.x, 0);
    expect(drawn.y).toBeCloseTo(box.y, 0);
  });
});

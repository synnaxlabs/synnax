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
/** BEND is the radius of the bends of a Coriolis meter's tube, in units of its
 * drawing. */
const BEND = 6;

interface DrawnProps {
  name: string;
  values: Map<string, number>;
}

/** Drawn draws the built-in meter with each state at its value, as a node does. */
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

/** offsetOf returns how far the motion of a part moves it, in the units of its
 * parent. */
const offsetOf = (el: SVGElement): { x: number; y: number } => {
  const m = (el as SVGGraphicsElement).transform.baseVal.consolidate()?.matrix;
  return { x: m?.e ?? 0, y: m?.f ?? 0 };
};

describe("Flowmeters", () => {
  describe("display", () => {
    it.each([
      ["flowmeter_general", 0, "inset(0px 100% 0px 0px)"],
      ["flowmeter_turbine", 40, "inset(0px 60% 0px 0px)"],
      ["flowmeter_venturi", 100, "inset(0px 0% 0px 0px)"],
    ])(
      "should fill the display of %s from the left to its flow of %d",
      async (name, value, clip) => {
        const container = await draw(name, new Map([["value", value]]));
        const bar = await find(container, ".pluto-meter__reading");
        await vi.waitFor(() => expect(computed(bar, "clip-path")).toBe(clip));
      },
    );

    it("should show only the quiet track while no flow arrives", async () => {
      const bar = await find(
        await draw("flowmeter_coriolis", new Map()),
        ".pluto-meter__reading",
      );
      await vi.waitFor(() =>
        expect(computed(bar, "clip-path")).toBe("inset(0px 100% 0px 0px)"),
      );
    });
  });

  it("should draw its walls and its medium in the node color", async () => {
    const container = await draw("flowmeter_electromagnetic", new Map());
    const wall = await find(container, ".pluto-meter__wall");
    const medium = await find(container, ".pluto--solid");
    await vi.waitFor(() =>
      expect(computed(wall, "stroke")).toBe(resolve(color.hex(MEDIUM), "stroke")),
    );
    expect(computed(medium, "fill")).toBe(resolve(color.hex(MEDIUM), "fill"));
    expect(computed(medium, "fill-opacity")).toBe("0.28");
  });

  describe("flowmeter_float_sensor", () => {
    it.each([
      [0, 0],
      [50, -11],
      [100, -22],
    ])("should raise its float at %d by %d pixels", async (value, rise) => {
      const container = await draw(
        "flowmeter_float_sensor",
        new Map([["value", value]]),
      );
      const float = await find(container, ".pluto-meter__mover");
      await vi.waitFor(() => expect(offsetOf(float).y).toBeCloseTo(rise, 1));
      expect(offsetOf(float).x).toBeCloseTo(0, 6);
    });
  });

  describe("flowmeter_variable_area", () => {
    it.each([
      [0, 0],
      [100, 7],
    ])("should push its cone at %d by %d pixels downstream", async (value, push) => {
      const container = await draw(
        "flowmeter_variable_area",
        new Map([["value", value]]),
      );
      const cone = await find(container, ".pluto-meter__mover");
      await vi.waitFor(() => expect(offsetOf(cone).x).toBeCloseTo(push, 1));
    });
  });

  describe("on a pipe", () => {
    /** Renders the built-in on a pipe of outer width tube, and returns its node. */
    const onPipe = async (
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

    it("should grow with a wider pipe, and keep its box and its axis", async () => {
      const drawn: Array<{ width: number; axis: number; middle: number }> = [];
      for (const tube of [10, 20]) {
        const node = await onPipe("flowmeter_general", tube);
        const frame = await vi.waitUntil(() =>
          node.querySelector<HTMLElement>(".pluto-custom-drawing__frame"),
        );
        expect(frame.style.getPropertyValue("--pluto-custom-drawing-frame-width")).toBe(
          "56.8px",
        );
        expect(
          frame.style.getPropertyValue("--pluto-custom-drawing-frame-height"),
        ).toBe("28.8px");
        const svg = frame.querySelector("svg");
        if (svg == null) throw new Error("expected the drawing in its frame");
        const handle = node.querySelector('.react-flow__handle[data-handleid="1"]');
        if (handle == null) throw new Error("expected handle 1");
        const box = node.getBoundingClientRect();
        const at = handle.getBoundingClientRect();
        drawn.push({
          width: svg.getBoundingClientRect().width,
          axis: at.top + at.height / 2 - box.top,
          middle: box.height / 2,
        });
      }
      expect(drawn[1].width / drawn[0].width).toBeCloseTo(2, 1);
      for (const { axis, middle } of drawn) expect(axis).toBeCloseTo(middle, 0);
    });

    describe.each(
      [6, 10, 20].flatMap((tube) => [0.5, 0.8, 1, 2].map((scale) => [tube, scale])),
    )("a Coriolis meter on a pipe %d wide at scale %d", (tube, scale) => {
      it("should keep its measuring tube within the radius of its bends", async () => {
        const node = await onPipe("flowmeter_coriolis", tube, scale);
        const path = await vi.waitUntil(() =>
          node.querySelector<SVGPathElement>(`path.pluto-meter__wall[d^="M-"]`),
        );
        const ctm = path.getScreenCTM();
        if (ctm == null) throw new Error("expected the tube on the screen");
        const width = parseFloat(computed(path, "stroke-width"));
        expect(width / 2).toBeLessThanOrEqual(BEND * ctm.a + 0.01);
      });
    });
  });
});

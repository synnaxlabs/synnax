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
import { computed, renderThemed } from "@synnaxlabs/lyra/styletest";
import { location, xy } from "@synnaxlabs/x";
import {
  type Edge,
  type EdgeProps,
  Handle,
  type Node as RFNode,
  type NodeTypes,
  Position,
  ReactFlow,
  ReactFlowProvider,
} from "@xyflow/react";
import type { ReactElement } from "react";
import { assert, describe, expect, it, onTestFinished, vi } from "vitest";

import { CSS } from "@/css";
import { Node } from "@/schematic/node";
import { Custom } from "@/schematic/node/common/custom";
import { createReadings } from "@/schematic/node/common/custom/testutil";
import { Valves } from "@/schematic/node/valves";
import { createSynnaxWrapper } from "@/testutil";
import { symbolNode } from "@/vis/symbolNode/aether";

const SCALES = [1, 2];
const TOLERANCE = 0.1;
/** EDGE is how far past a handle's center an edge leaves it: half a handle's width. */
const EDGE = 3;
const NOOP = (): void => {};
const SynnaxWrapper = createSynnaxWrapper({
  client: null,
  additionalRegistry: symbolNode.REGISTRY,
});

const Target = (): ReactElement => (
  <div>
    <Handle id="target" type="target" position={Position.Left} />
  </div>
);

interface RenderProps {
  name: string;
  /** The key of the handle that the edge leaves from. */
  handle: string;
  orientation: location.Outer;
  scale: number;
}

/**
 * Renders the builtin symbol with an edge from the handle.
 * @returns the rendered container and where the edge leaves the symbol.
 */
const renderSymbol = async ({ name, handle, orientation, scale }: RenderProps) => {
  let end: xy.XY | null = null;
  const Recorder = ({ sourceX, sourceY }: EdgeProps): null => {
    end = { x: sourceX, y: sourceY };
    return null;
  };
  const SymbolNode = Node.REGISTRY.symbol.Node;
  const config = Node.createConfig({
    variant: "symbol",
    spec: { type: "builtin", name },
    label: { text: "" },
    orientation,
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
    target: Target,
  };
  const nodes: RFNode[] = [
    { id: "symbol", type: "symbol", position: { x: 100, y: 100 }, data: {} },
    { id: "target", type: "target", position: { x: 400, y: 400 }, data: {} },
  ];
  const edges: Edge[] = [
    {
      id: "edge",
      type: "recorder",
      source: "symbol",
      sourceHandle: handle,
      target: "target",
      targetHandle: "target",
    },
  ];
  const { container } = await renderThemed(
    <SynnaxWrapper>
      <div style={{ width: 800, height: 800 }}>
        <Haul.Provider>
          <ReactFlowProvider>
            <ReactFlow
              className={CSS.B("schematic")}
              nodes={nodes}
              edges={edges}
              nodeTypes={nodeTypes}
              edgeTypes={{ recorder: Recorder }}
              defaultViewport={{ x: 0, y: 0, zoom: 1 }}
            />
          </ReactFlowProvider>
        </Haul.Provider>
      </div>
    </SynnaxWrapper>,
  );
  await vi.waitFor(() => expect(end).not.toBeNull());
  const flow = container.querySelector(".react-flow");
  if (flow == null) throw new Error("flow not rendered");
  return { container, end: end!, origin: flow.getBoundingClientRect() };
};

/** HALF is a valve body's half length, from its center to a line port. */
const HALF = 41.5;

/** bodyCenter returns where the center of the valve's body sits on the screen, and how
 * many screen pixels one unit of its drawing takes. */
const bodyCenter = (container: Element, origin: DOMRect) => {
  const g = container.querySelector(
    '.react-flow__node-symbol svg g[transform^="translate"]',
  );
  if (!(g instanceof SVGGElement)) throw new Error("valve not rendered");
  const matrix = g.getScreenCTM();
  if (matrix == null) throw new Error("valve has no screen matrix");
  const p = new DOMPoint(0, 0).matrixTransform(matrix);
  return {
    x: p.x - origin.left,
    y: p.y - origin.top,
    unit: Math.hypot(matrix.a, matrix.b),
  };
};

/** LINE_PORTS are valves and the keys of their ports on the line through the body. */
const LINE_PORTS: Array<[name: string, handle: string]> = [
  ["solenoid_valve", "1"],
  ["solenoid_valve", "2"],
  ["globe_valve_pneumatic", "2"],
  ["spring_loaded_relief_valve", "1"],
  ["electric_regulator_motorized", "6"],
  ["electric_regulator_motorized", "7"],
  ["regulator_manual", "2"],
  ["check_valve", "1"],
];

/** STEM_PORTS are valves and the keys of their ports on top of the stem. */
const STEM_PORTS: Array<[name: string, handle: string]> = [
  ["globe_valve_piston", "4"],
  ["regulator", "3"],
  ["regulator_manual", "1"],
  ["solenoid_valve", "4"],
  ["butterfly_valve_motor", "4"],
];

describe("Valve symbols", () => {
  describe.each(["left", "right"] as const)("%s", (orientation) => {
    describe.each(LINE_PORTS)("%s handle %s", (name, handle) => {
      it.each(SCALES)(
        "should sit on the line through the body at scale %d",
        async (scale) => {
          const { container, end, origin } = await renderSymbol({
            name,
            handle,
            orientation,
            scale,
          });
          const center = bodyCenter(container, origin);
          expect(Math.abs(end.y - center.y)).toBeLessThan(TOLERANCE);
          expect(
            Math.abs(Math.abs(end.x - center.x) - HALF * center.unit),
          ).toBeLessThan(EDGE);
        },
      );
    });

    describe.each(STEM_PORTS)("%s handle %s", (name, handle) => {
      it.each(SCALES)("should sit on the stem at scale %d", async (scale) => {
        const { container, end, origin } = await renderSymbol({
          name,
          handle,
          orientation,
          scale,
        });
        const center = bodyCenter(container, origin);
        expect(Math.abs(end.x - center.x)).toBeLessThan(TOLERANCE);
        // The right orientation turns the valve upside down.
        expect(Math.sign(center.y - end.y)).toBe(orientation === "left" ? 1 : -1);
      });
    });
  });

  it("should put a check valve's outlet and the tip of its triangle at the seat", async () => {
    const { container, end, origin } = await renderSymbol({
      name: "check_valve",
      handle: "2",
      orientation: "left",
      scale: 1,
    });
    const center = bodyCenter(container, origin);
    expect(Math.abs(end.x - center.x)).toBeLessThan(EDGE);
    expect(Math.abs(end.y - center.y)).toBeLessThan(TOLERANCE);
    const triangle = container.querySelector<SVGPathElement>(
      `.${CSS.BE("valve", "body")}`,
    );
    assert(triangle != null);
    const seat = triangle.nextElementSibling;
    assert(seat instanceof SVGPathElement);
    const half = parseFloat(computed(seat, "stroke-width")) / 2;
    const beyond = new DOMPoint((half * 1.2) / center.unit, 0);
    expect(triangle.isPointInStroke(new DOMPoint(0, 0))).toBe(true);
    expect(seat.isPointInStroke(beyond)).toBe(false);
    expect(triangle.isPointInStroke(beyond)).toBe(false);
  });

  it("should pass a press above the inlet of a vertical check valve through", async () => {
    const { container } = await renderSymbol({
      name: "check_valve",
      handle: "1",
      orientation: "bottom",
      scale: 2,
    });
    const node = container.querySelector(".react-flow__node-symbol");
    const svg = node?.querySelector(`.${CSS.BE("symbol", "drawing")}`);
    const arm = svg?.querySelector(`.${CSS.BE("valve", "body")}`);
    assert(arm != null && svg != null && node != null);
    const box = svg.getBoundingClientRect();
    const body = arm.getBoundingClientRect();
    const hit = (y: number) =>
      document
        .elementFromPoint(body.x + body.width / 2, y)
        ?.closest(".react-flow__node");
    expect(hit(body.top + body.height / 2)).toBe(node);
    expect(hit((body.top + box.top) / 2)).toBeNull();
  });

  describe.each([
    [
      "a thumbnail",
      `.${CSS.B("symbol-thumbnail")}`,
      (config: Node.ConfigOf<"symbol">) => <Node.Thumbnail config={config} />,
    ],
    [
      "a list item",
      "[data-host]",
      (config: Node.ConfigOf<"symbol">) => (
        <div
          data-host
          style={{
            display: "flex",
            alignItems: "center",
            justifyContent: "center",
            width: 60,
            height: 60,
          }}
        >
          <Node.REGISTRY.symbol.Preview {...config} scale={0.75} />
        </div>
      ),
    ],
  ])("in %s", (_, selector, host) => {
    it.each(["valve", "solenoid_valve", "check_valve"])(
      "should draw %s whole at the center of its host",
      async (name) => {
        const config = Node.createConfig({
          variant: "symbol",
          spec: { type: "builtin", name },
        });
        const { container } = await renderThemed(
          <SynnaxWrapper>{host(config)}</SynnaxWrapper>,
        );
        const root = container.querySelector(selector);
        const svg = container.querySelector(`.${CSS.BE("symbol", "drawing")}`);
        if (root == null || svg == null) throw new Error("no drawing");
        const box = root.getBoundingClientRect();
        const drawing = svg.getBoundingClientRect();
        expect(drawing.left).toBeGreaterThanOrEqual(box.left - TOLERANCE);
        expect(drawing.right).toBeLessThanOrEqual(box.right + TOLERANCE);
        expect(drawing.top).toBeGreaterThanOrEqual(box.top - TOLERANCE);
        expect(drawing.bottom).toBeLessThanOrEqual(box.bottom + TOLERANCE);
        const center = (r: DOMRect) => ({
          x: r.left + r.width / 2,
          y: r.top + r.height / 2,
        });
        expect(xy.distance(center(drawing), center(box))).toBeLessThan(TOLERANCE);
      },
    );
  });

  describe("with no source", () => {
    /** parts renders a valve with no source in a color, and returns its body and its
     * actuator once the color draws. */
    const parts = async (name: string) => {
      const config = Node.createConfig({
        variant: "symbol",
        spec: { type: "builtin", name },
        color: { type: "fixed", value: "#ff0000" },
      });
      const { container } = await renderThemed(
        <SynnaxWrapper>
          <ReactFlowProvider>
            <Node.REGISTRY.symbol.Node
              nodeKey="v"
              selected={false}
              config={config}
              name=""
              onNameChange={NOOP}
              onConfigChange={NOOP}
            />
          </ReactFlowProvider>
        </SynnaxWrapper>,
      );
      const body = await vi.waitUntil(() =>
        container.querySelector<SVGElement>(`.${CSS.BE("valve", "body")}`),
      );
      await vi.waitFor(() => expect(body.style.stroke).not.toBe(""));
      const actuator = container.querySelector<SVGElement>(
        `.${CSS.BE("valve", "actuator")}`,
      );
      assert(actuator != null);
      return { body, actuator };
    };

    it.each(["solenoid_valve", "normally_open_solenoid_valve"])(
      "should draw %s in its color with no state fill",
      async (name) => {
        const { body, actuator } = await parts(name);
        for (const part of [body, actuator]) {
          expect(getComputedStyle(part).fill).toBe("none");
          expect(getComputedStyle(part).stroke).toBe("rgb(255, 0, 0)");
        }
      },
    );
  });

  describe("with a label", () => {
    /** drawn renders a built-in symbol with a label on side, and returns the boxes of
     * its node, its drawing, and its label on the screen. */
    const drawn = async (name: string, side: location.Outer, selected = false) => {
      const SymbolNode = Node.REGISTRY.symbol.Node;
      const config = Node.createConfig({
        variant: "symbol",
        spec: { type: "builtin", name },
        label: { text: "XV-101" },
        places: { items: [{ item: "label", side }] },
      });
      const nodeTypes: NodeTypes = {
        symbol: ({ id }) => (
          <SymbolNode
            nodeKey={id}
            selected={selected}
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
            <Haul.Provider>
              <ReactFlowProvider>
                <ReactFlow
                  className={CSS.cls(CSS.B("schematic"), CSS.editable(true))}
                  nodes={[
                    {
                      id: "v",
                      type: "symbol",
                      position: { x: 300, y: 300 },
                      data: {},
                      selected,
                    },
                  ]}
                  nodeTypes={nodeTypes}
                  defaultViewport={{ x: 0, y: 0, zoom: 1 }}
                />
              </ReactFlowProvider>
            </Haul.Provider>
          </div>
        </SynnaxWrapper>,
      );
      const node = await vi.waitUntil(() =>
        container.querySelector<HTMLElement>(".react-flow__node"),
      );
      const svg = await vi.waitUntil(() =>
        node.querySelector<SVGSVGElement>(".pluto-symbol-primitive svg"),
      );
      const label = await vi.waitUntil(() =>
        node.querySelector<HTMLElement>(`.${CSS.BE("symbol", "label")}`),
      );
      const bounds = node.querySelector(`.${CSS.BE("grid", "bounds")}`);
      return {
        node,
        svg,
        box: {
          node: node.getBoundingClientRect(),
          drawing: (bounds ?? svg).getBoundingClientRect(),
          label: label.getBoundingClientRect(),
        },
      };
    };

    /** gap returns how far a label on side sits from the drawing, and how far its
     * center sits off the drawing's center along that side. */
    const gap = async (name: string, side: location.Outer) => {
      const { box } = await drawn(name, side);
      const { drawing: d, label: l } = box;
      const across = {
        top: d.top - l.bottom,
        bottom: l.top - d.bottom,
        left: d.left - l.right,
        right: l.left - d.right,
      }[side];
      const off =
        side === "top" || side === "bottom"
          ? l.left + l.width / 2 - (d.left + d.width / 2)
          : l.top + l.height / 2 - (d.top + d.height / 2);
      return { across, off };
    };

    it.each(["top", "bottom", "left", "right"] as const)(
      "should keep a label on the %s as far from a framed drawing as from one with no frame",
      async (side) => {
        // The ISO check valve draws with no frame.
        const plain = await gap("iso_check_valve", side);
        const framed = await gap("solenoid_valve", side);
        expect(framed.across).toBeCloseTo(plain.across, 0);
        expect(framed.off).toBeCloseTo(0, 0);
      },
    );

    it.each(["solenoid_valve", "check_valve", "ball_valve_proportional"])(
      "should ring and fill just the visible drawing of %s",
      async (name) => {
        const { node, svg, box } = await drawn(name, "top", true);
        expect(box.drawing.width).toBeLessThan(box.node.width - 10);
        expect(getComputedStyle(node).outlineStyle).toBe("none");
        const bounds = node.querySelector(`.${CSS.BE("grid", "bounds")}`);
        assert(bounds != null);
        const shapes = svg.querySelector("g");
        const body = svg.querySelector(`.${CSS.BE("valve", "body")}`);
        assert(shapes != null && body != null);
        const rect = shapes.getBoundingClientRect();
        const half = parseFloat(computed(body, "stroke-width")) / 2;
        for (const side of location.OUTER_LOCATIONS) {
          const sign = side === "left" || side === "top" ? -1 : 1;
          expect(box.drawing[side]).toBeCloseTo(rect[side] + sign * half, 0);
        }
        expect(getComputedStyle(bounds).outlineStyle).toBe("solid");
        expect(getComputedStyle(bounds).boxShadow).not.toBe("none");
        const primitive = svg.closest(".pluto-symbol-primitive");
        assert(primitive != null);
        expect(getComputedStyle(primitive).boxShadow).toBe("none");
      },
    );
  });

  describe("on a pipe", () => {
    interface Placement {
      orientation?: location.Outer;
      scale?: number;
      mirrored?: boolean;
    }

    /** ports returns the centers of a valve's line ports on a pipe of outer width
     * tube, and the end of a regulator's sense line, from the top left of its node. */
    const ports = async (name: string, tube: number, placement: Placement = {}) => {
      const SymbolNode = Node.REGISTRY.symbol.Node;
      const config = Node.createConfig({
        variant: "symbol",
        spec: { type: "builtin", name },
        ...placement,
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
          source: { node: "v", param: "1" },
          target: { node: "x", param: "1" },
          tube: { width: tube },
        },
      ]);
      const { container } = await renderThemed(
        <SynnaxWrapper>
          <div style={{ width: 800, height: 800 }}>
            <Haul.Provider>
              <ReactFlowProvider>
                <Node.Handle.OccupiedProvider value={occupied}>
                  <ReactFlow
                    className={CSS.B("schematic")}
                    nodes={[
                      {
                        id: "v",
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
            </Haul.Provider>
          </div>
        </SynnaxWrapper>,
      );
      const node = await vi.waitUntil(() =>
        container.querySelector<HTMLElement>(".react-flow__node"),
      );
      const center = (key: string): xy.XY => {
        const r = node
          .querySelector(`.${CSS.BE("handle", key)}`)!
          .getBoundingClientRect();
        const n = node.getBoundingClientRect();
        return { x: r.x + r.width / 2 - n.x, y: r.y + r.height / 2 - n.y };
      };
      // The sense line is the one path that ends with a run out and a drop.
      const SENSE = /H(-?[\d.]+)V(-?[\d.]+)$/;
      const sense = [...node.querySelectorAll("path")].find((p) =>
        SENSE.test(p.getAttribute("d") ?? ""),
      );
      let senseEnd: xy.XY | undefined;
      if (sense != null) {
        const [, x, y] = SENSE.exec(sense.getAttribute("d") ?? "")!;
        const p = new DOMPoint(Number(x), Number(y)).matrixTransform(
          sense.getScreenCTM()!,
        );
        const n = node.getBoundingClientRect();
        senseEnd = { x: p.x - n.x, y: p.y - n.y };
      }
      return { left: center("1"), right: center("2"), senseEnd };
    };

    /** WAS is the outer width of the pipe a valve draws at the size it had before it
     * sized to its pipe: a half length of 41.5 at the built-in scale of 0.8. */
    const WAS = (HALF * 0.8) / 1.75;

    it.each([
      ["solenoid_valve", 30],
      ["manual_valve", 26],
    ])(
      "should draw %s at least %i px across on the thinnest pipe",
      async (name, across) => {
        const { left, right } = await ports(name, 6);
        expect(xy.distance(left, right)).toBeCloseTo(across, 0);
      },
    );

    it.each([1, 2])(
      "should drop a regulator's sense line onto the top wall of its pipe at scale %d",
      async (scale) => {
        for (const tube of [6, 10, 20]) {
          const { left, senseEnd } = await ports("regulator", tube, { scale });
          expect(senseEnd?.y).toBeCloseTo(left.y - tube / 2, 0);
        }
      },
    );

    /** LEAST is the least half length of each valve the specs place, in pixels. */
    const LEAST: Record<string, number> = { solenoid_valve: 15, regulator: 13 };

    const PLACEMENTS: Array<[name: string, placement: Placement]> = [
      ["solenoid_valve", {}],
      ["solenoid_valve", { orientation: "top" }],
      ["solenoid_valve", { orientation: "right", scale: 2 }],
      ["solenoid_valve", { orientation: "bottom", scale: 2 }],
      ["regulator", { mirrored: true }],
      ["regulator", { orientation: "top", mirrored: true, scale: 2 }],
    ];

    describe.each(PLACEMENTS)("%s at %o", (name, placement) => {
      const scale = placement.scale ?? 1;

      it("should reach 1.75 pipe widths times its scale each side of its body", async () => {
        for (const tube of [6, 10, 20]) {
          const { left, right } = await ports(name, tube, placement);
          const half = Math.max(1.75 * tube, LEAST[name]);
          expect(xy.distance(left, right)).toBeCloseTo(2 * half * scale, 0);
        }
      });

      it("should keep its body's center and its ports' line where they were", async () => {
        const at = async (tube: number) => {
          const { left, right } = await ports(name, tube, placement);
          return xy.scale(xy.translate(left, right), 0.5);
        };
        const was = await at(WAS);
        for (const tube of [6, 10, 20]) {
          const p = await at(tube);
          expect(p.x).toBeCloseTo(was.x, 1);
          expect(p.y).toBeCloseTo(was.y, 1);
        }
      });
    });
  });
});

interface PistonProps {
  open?: number;
}

/** Piston draws a globe valve with a piston actuator at the state open, or with no
 * state when open is absent. */
const Piston = ({ open }: PistonProps): ReactElement => {
  const spec = Node.BUILTINS.get("globe_valve_piston");
  if (spec == null) throw new Error("expected the piston valve");
  const readings = open == null ? Node.Custom.NO_READINGS : createReadings(spec, open);
  const paints = Node.Custom.usePaints(spec, readings, { builtin: true });
  return (
    <Node.Primitive.Div>
      <Node.Custom.Drawing spec={spec} builtin paints={paints} />
    </Node.Primitive.Div>
  );
};

describe("Piston actuator", () => {
  const head = async (open?: number): Promise<number> => {
    const { container } = await renderThemed(
      <SynnaxWrapper>
        <Piston open={open} />
      </SynnaxWrapper>,
    );
    const [shown, other] = open === 1 ? ["open", "shut"] : ["shut", "open"];
    const hidden = await vi.waitUntil(() =>
      container.querySelector(`.pluto-valve__${other}`),
    );
    await vi.waitFor(() => expect(computed(hidden, "display")).toBe("none"));
    const piston = container.querySelector(`.pluto-valve__${shown}`);
    assert(piston != null);
    expect(computed(piston, "display")).not.toBe("none");
    return piston.getBoundingClientRect().top;
  };

  it("should ride high in its barrel while open and low while shut", async () => {
    expect(await head(1)).toBeLessThan(await head(0));
  });

  it("should show only the shut piston on a valve with no state", async () => {
    // head waits for the open piston to hide and finds the shut piston shown.
    await head();
  });
});

describe("valve outlines", () => {
  it.each(Object.keys(Valves.DEFINITIONS))(
    "should follow the lines of the body of %s",
    async (name) => {
      const { spec } = Valves.DEFINITIONS[name];
      const outline = Custom.outlineOf(spec);
      assert(spec.drawing.type === "svg" && outline != null);
      expect(outline.selectors).toEqual([".pluto-valve__body"]);
      const host = document.createElement("div");
      onTestFinished(() => host.remove());
      host.innerHTML = spec.drawing.markup;
      document.body.append(host);
      const svg = host.querySelector("svg");
      assert(svg != null);
      const edge = document.createElementNS("http://www.w3.org/2000/svg", "path");
      edge.setAttribute("d", outline.path);
      edge.setAttribute("transform", `translate(${outline.at.x} ${outline.at.y})`);
      svg.append(edge);
      for (const el of host.querySelectorAll<SVGElement>("*")) el.style.stroke = "none";
      const body = [...svg.querySelectorAll(".pluto-valve__body")]
        .map((el) => el.getBoundingClientRect())
        .filter(({ width }) => width > 0);
      const at = edge.getBoundingClientRect();
      const expectSide = (actual: number, expected: number): void =>
        expect(Math.abs(actual - expected)).toBeLessThan(0.1);
      expectSide(at.left, Math.min(...body.map(({ left }) => left)));
      expectSide(at.top, Math.min(...body.map(({ top }) => top)));
      expectSide(at.right, Math.max(...body.map(({ right }) => right)));
      expectSide(at.bottom, Math.max(...body.map(({ bottom }) => bottom)));
    },
  );
});

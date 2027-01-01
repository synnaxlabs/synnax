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

import type { schematic } from "@synnaxlabs/client";
import { Haul } from "@synnaxlabs/lyra/haul";
import { renderThemed, resolve } from "@synnaxlabs/lyra/styletest";
import { Theming } from "@synnaxlabs/lyra/theming";
import {
  border,
  type dimensions,
  direction,
  type location,
  type xy,
} from "@synnaxlabs/x";
import {
  type Edge,
  type EdgeProps,
  type EdgeTypes,
  Handle,
  type Node as RFNode,
  type NodeTypes,
  Position,
  ReactFlow,
  ReactFlowProvider,
} from "@xyflow/react";
import type { ReactElement } from "react";
import { beforeAll, describe, expect, it, vi } from "vitest";
import { page } from "vitest/browser";
import { render } from "vitest-browser-react";

import { CSS } from "@/css";
import { Flow } from "@/schematic/flow";
import { Node } from "@/schematic/node";
import { srgb } from "@/schematic/testutil";
import { Tube } from "@/schematic/tube";
import { createSynnaxWrapper } from "@/testutil";
import { symbolNode } from "@/vis/symbolNode/aether";

const ORIENTATIONS: location.Outer[] = ["left", "right", "top", "bottom"];
const SCALES = [1, 2];
const TOLERANCE = 0.1;
const SYMBOL_POSITION = { x: 100, y: 100 };
const NOOP = (): void => {};
const SynnaxWrapper = createSynnaxWrapper({
  client: null,
  additionalRegistry: symbolNode.REGISTRY,
});

const JUNCTIONS = [
  { variant: "t_junction", arms: 3 },
  { variant: "cross_junction", arms: 4 },
  { variant: "olet_tee", arms: 3 },
  { variant: "block_tee", arms: 4 },
];

const createEdgeRecorder = (): {
  ends: Map<string, xy.XY>;
  edgeTypes: EdgeTypes;
} => {
  const ends = new Map<string, xy.XY>();
  const Recorder = ({ id, sourceX, sourceY }: EdgeProps): null => {
    ends.set(id, { x: sourceX, y: sourceY });
    return null;
  };
  return { ends, edgeTypes: { recorder: Recorder } };
};

const Target = (): ReactElement => (
  <div>
    <Handle id="target" type="target" position={Position.Left} />
  </div>
);

interface RenderProps {
  variant: string;
  orientation: location.Outer;
  scale: number;
  arms: number;
}

const renderJunction = async ({ variant, orientation, scale, arms }: RenderProps) => {
  const { ends, edgeTypes } = createEdgeRecorder();
  const config = Node.createConfig({
    variant: "symbol",
    spec: { type: "builtin", name: variant },
    orientation,
    scale,
  });
  const nodeTypes: NodeTypes = {
    symbol: () => <Node.Junction config={config} />,
    target: Target,
  };
  const nodes: RFNode[] = [
    { id: "symbol", type: "symbol", position: SYMBOL_POSITION, data: {} },
    { id: "target", type: "target", position: { x: 400, y: 400 }, data: {} },
  ];
  const edges: Edge[] = Array.from({ length: arms }, (_, i) => ({
    id: String(i + 1),
    type: "recorder",
    source: "symbol",
    sourceHandle: String(i + 1),
    target: "target",
    targetHandle: "target",
  }));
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
              edgeTypes={edgeTypes}
              defaultViewport={{ x: 0, y: 0, zoom: 1 }}
            />
          </ReactFlowProvider>
        </Haul.Provider>
      </div>
    </SynnaxWrapper>,
  );
  await vi.waitFor(() => expect(ends.size).toBe(arms));
  const junction = container.querySelector(`.${CSS.B("junction")}`);
  const flow = container.querySelector(".react-flow");
  if (junction == null || flow == null) throw new Error("junction not rendered");
  const { x, y, width, height } = junction.getBoundingClientRect();
  const { left, top } = flow.getBoundingClientRect();
  expect(width).toBe(Node.JUNCTION_SIZE * scale);
  expect(height).toBe(width);
  return {
    ends,
    center: { x: x - left + width / 2, y: y - top + height / 2 },
  };
};

/** subpaths returns how many subpaths the path elements els draw together. */
const subpaths = (els: NodeListOf<Element>): number =>
  [...els].reduce((n, el) => n + (el.getAttribute("d")?.match(/M/g)?.length ?? 0), 0);

describe("Vessel symbols", () => {
  describe.each(JUNCTIONS)("$variant", ({ variant, arms }) => {
    describe.each(ORIENTATIONS)("%s", (orientation) => {
      it.each(SCALES)(
        "should align each handle with the center of the junction at scale %d",
        async (scale) => {
          const { ends, center } = await renderJunction({
            variant,
            orientation,
            scale,
            arms,
          });
          const axis = direction.construct(orientation);
          for (const [id, end] of ends) {
            const along = id === "1" || id === "2" ? axis : direction.swap(axis);
            const across = direction.swap(along);
            expect(Math.abs(end[across] - center[across]), `handle ${id}`).toBeLessThan(
              TOLERANCE,
            );
            expect(Math.abs(end[along] - center[along])).toBeGreaterThanOrEqual(
              (Node.JUNCTION_SIZE * scale) / 2 - 1,
            );
          }
        },
      );
    });

    it.each([0.75, 1])(
      "should preview the open pipe arms at scale %d",
      async (scale) => {
        const Preview = Node.REGISTRY.symbol.Preview;
        const config = Node.createConfig({
          variant: "symbol",
          spec: { type: "builtin", name: variant },
          scale,
        });
        // A drag preview renders outside the providers of the schematic.
        const { container } = await render(<Preview {...config} />);
        const svg = container.querySelector("svg");
        expect(svg?.getAttribute("width")).toBe(String(Node.JUNCTION_SIZE * scale));
        expect(svg?.getAttribute("height")).toBe(String(Node.JUNCTION_SIZE * scale));
        const bores = container.querySelectorAll(`path.${CSS.BE("lines", "core")}`);
        expect(bores).toHaveLength(arms);
        for (const bore of bores)
          expect(Number(bore.getAttribute("stroke-width"))).toBe(
            Tube.DEFAULT_WIDTH - 2 * Tube.WALL,
          );
      },
    );
  });

  describe("tank", () => {
    const SIZE = { width: 40, height: 80 };
    /** EDGE is one pixel of the height, in percent. */
    const EDGE = 100 / SIZE.height;
    /** HEAD is how far down its corner a nozzle 25% in from the wall sits, as a share
     * of the corner's height, when the corner spans half the width. */
    const HEAD = 1 - Math.sqrt(0.75);

    const renderNode = async (
      input: Node.Input<"tank"> | Node.Input<"box">,
      selected: boolean,
    ): Promise<Element> => {
      const { variant } = input;
      const config = Node.createConfig({ dimensions: SIZE, ...input });
      const Symbol = Node.resolveSpec(variant).Node;
      const nodeTypes: NodeTypes = {
        [variant]: ({ id }) => (
          <Symbol
            nodeKey={id}
            selected={false}
            config={config}
            name=""
            onNameChange={NOOP}
            onConfigChange={NOOP}
          />
        ),
      };
      const nodes: RFNode[] = [
        { id: variant, type: variant, position: SYMBOL_POSITION, data: {}, selected },
      ];
      const { container } = await renderThemed(
        <SynnaxWrapper>
          <div style={{ width: 800, height: 800 }}>
            <Haul.Provider>
              <ReactFlowProvider>
                <ReactFlow
                  className={CSS.B("schematic")}
                  nodes={nodes}
                  nodeTypes={nodeTypes}
                  defaultViewport={{ x: 0, y: 0, zoom: 1 }}
                />
              </ReactFlowProvider>
            </Haul.Provider>
          </div>
        </SynnaxWrapper>,
      );
      await vi.waitFor(() =>
        expect(container.querySelector(`.${CSS.BE("handle", "8")}`)).not.toBeNull(),
      );
      return container;
    };

    const renderTank = async (
      radius: xy.XY,
      input: Omit<Node.Input<"tank">, "variant"> = {},
      selected = false,
    ): Promise<Element> =>
      await renderNode(
        { variant: "tank", borderRadius: border.constructRadius(radius), ...input },
        selected,
      );

    const renderBox = async (
      input: Omit<Node.Input<"box">, "variant"> = {},
      selected = false,
    ): Promise<Element> => await renderNode({ variant: "box", ...input }, selected);

    /** ringOf returns a symbol's wall ring, hit tested on its fill alone, once React
     * Flow has measured the node and shows it to hit testing. */
    const ringOf = async (
      container: Element,
      variant: "tank" | "box" = "tank",
    ): Promise<[HTMLElement, Element]> => {
      const symbol = container.querySelector<HTMLElement>(`.${CSS.B(variant)}`);
      const ring = container.querySelector<SVGPathElement>(
        `.${CSS.BE(variant, "ring")}`,
      );
      const node = container.querySelector(".react-flow__node");
      if (symbol == null || ring == null || node == null) throw new Error("no wall");
      ring.style.pointerEvents = "visibleFill";
      await vi.waitFor(() => expect(getComputedStyle(node).visibility).toBe("visible"));
      return [symbol, ring];
    };

    it("should tint its outline over its fill while selected", async () => {
      const container = await renderTank(
        { x: 50, y: 10 },
        { fillColor: { type: "fixed", value: "#ff0000" }, heads: "cone" },
        true,
      );
      const [tank, ring] = await ringOf(container);
      const body = container.querySelector(`.${CSS.BE("tank", "body")}`);
      const tint = container.querySelector<SVGPathElement>(
        `.${CSS.BE("tank", "tint")}`,
      );
      if (body == null || tint == null) throw new Error("no body or tint");
      // The tank paints its own tint, so the box shadow that tints other symbols stays
      // off, and the tint follows the cone.
      expect(getComputedStyle(tank).boxShadow).toBe("none");
      expect(getComputedStyle(body).fill).toBe("rgb(255, 0, 0)");
      const probe = document.createElement("div");
      probe.style.color = "var(--pluto-primary-z-20)";
      tank.appendChild(probe);
      const tinted = getComputedStyle(probe).color;
      probe.remove();
      expect(getComputedStyle(tint).fill).toBe(tinted);
      tint.style.pointerEvents = "visibleFill";
      const { x, y, width, height } = tank.getBoundingClientRect();
      const inside = document.elementsFromPoint(x + width / 2, y + height / 2);
      expect(inside).toContain(tint);
      expect(inside).not.toContain(ring);
      // Just above the bottom corner, outside the cone but inside the box.
      expect(document.elementsFromPoint(x + 2, y + height - 2)).not.toContain(tint);
    });

    it("should leave its tint empty while not selected", async () => {
      const container = await renderTank({ x: 50, y: 10 });
      await ringOf(container);
      const tint = container.querySelector(`.${CSS.BE("tank", "tint")}`);
      if (tint == null) throw new Error("no tint");
      expect(getComputedStyle(tint).fill).toBe("none");
    });

    it("should tint a selected box within its outline, not with a box shadow", async () => {
      const container = await renderBox({}, true);
      const [box] = await ringOf(container, "box");
      const tint = container.querySelector(`.${CSS.BE("box", "tint")}`);
      if (tint == null) throw new Error("no tint");
      expect(getComputedStyle(box).boxShadow).toBe("none");
      expect(getComputedStyle(tint).fill).toBe(resolve("var(--pluto-primary-z-20)"));
    });

    it("should keep the outer corners of a box round under a wide stroke", async () => {
      const container = await renderBox({ strokeWidth: 10, borderRadius: 3 });
      const [box, ring] = await ringOf(container, "box");
      const { x, y } = box.getBoundingClientRect();
      expect(document.elementsFromPoint(x + 0.4, y + 0.4)).not.toContain(ring);
      expect(document.elementsFromPoint(x + 5, y + 0.5)).toContain(ring);
      expect(document.elementsFromPoint(x + 0.5, y + 5)).toContain(ring);
    });

    const nozzle = (container: Element, id: string): xy.XY => {
      const el = container.querySelector<HTMLElement>(`.${CSS.BE("handle", id)}`);
      if (el == null) throw new Error(`no handle ${id}`);
      return { x: parseFloat(el.style.left), y: parseFloat(el.style.top) };
    };

    it("should give a box one handle in the middle of each side", async () => {
      const container = await renderBox();
      const [x, y] = [100 / SIZE.width, 100 / SIZE.height];
      expect(nozzle(container, "1")).toEqual({ x: 50, y });
      expect(nozzle(container, "4")).toEqual({ x: 50, y: 100 - y });
      expect(nozzle(container, "7")).toEqual({ x, y: 50 });
      expect(nozzle(container, "8")).toEqual({ x: 100 - x, y: 50 });
      expect(container.querySelectorAll(".react-flow__handle")).toHaveLength(4);
    });

    it.each([
      ["on the default head", { x: 50, y: 10 }, 10 * HEAD],
      ["at the wall when the corner ends before the nozzle", { x: 20, y: 10 }, EDGE],
      ["on corners scaled down where they overlap", { x: 80, y: 40 }, 25 * HEAD],
    ])("should sit the corner nozzles %s", async (_, radius, depth) => {
      const container = await renderTank(radius);
      const top = { y: expect.closeTo(depth) };
      const bottom = { y: expect.closeTo(100 - depth) };
      expect(nozzle(container, "2")).toEqual({ x: 25, ...top });
      expect(nozzle(container, "3")).toEqual({ x: 75, ...top });
      expect(nozzle(container, "5")).toEqual({ x: 25, ...bottom });
      expect(nozzle(container, "6")).toEqual({ x: 75, ...bottom });
    });

    it.each([
      // A dished head on a 40 px wide tank is 10 px deep, so 12.5% of its height.
      ["on dished heads", { heads: "dished" }, 12.5 * HEAD, 12.5 * HEAD],
      ["on round heads", { heads: "round" }, 25 * HEAD, 25 * HEAD],
      // The cone runs 18 px down over the 14 px from the wall to its tip, and the
      // nozzle sits 10 px in, 4 px from the cone's start.
      ["on a cone", { heads: "cone" }, 12.5 * HEAD, (18 * (4 / 14) * 100) / 80],
      ["on a sphere", { shape: "sphere" }, 50 * HEAD, 50 * HEAD],
    ] as const)(
      "should sit the corner nozzles %s",
      async (_, outline, topDepth, bottomDepth) => {
        const container = await renderTank({ x: 50, y: 10 }, outline);
        const top = { y: expect.closeTo(topDepth) };
        const bottom = { y: expect.closeTo(100 - bottomDepth) };
        expect(nozzle(container, "2")).toEqual({ x: 25, ...top });
        expect(nozzle(container, "3")).toEqual({ x: 75, ...top });
        expect(nozzle(container, "5")).toEqual({ x: 25, ...bottom });
        expect(nozzle(container, "6")).toEqual({ x: 75, ...bottom });
      },
    );

    it("should sit the corner nozzles on the shell of a tank that lies down", async () => {
      const container = await renderTank(
        { x: 50, y: 10 },
        { shape: "horizontal", heads: "dished", dimensions: { width: 80, height: 40 } },
      );
      const edge = 100 / 40;
      expect(nozzle(container, "2")).toEqual({ x: 25, y: expect.closeTo(edge) });
      expect(nozzle(container, "5")).toEqual({ x: 25, y: expect.closeTo(100 - edge) });
    });

    it("should draw its wall in its symbol color over its whole box", async () => {
      const container = await renderTank({ x: 50, y: 10 });
      const tank = container.querySelector<HTMLElement>(`.${CSS.B("tank")}`);
      const wall = container.querySelector(`.${CSS.BE("tank", "wall")}`);
      const path = wall?.querySelector(`.${CSS.BE("tank", "ring")}`);
      if (tank == null || wall == null || path == null) throw new Error("no tank wall");
      const { x, y, width, height } = tank.getBoundingClientRect();
      expect(wall.getBoundingClientRect()).toMatchObject({ x, y, width, height });
      const probe = document.createElement("div");
      probe.style.color = "var(--pluto-symbol-display)";
      tank.appendChild(probe);
      const symbolColor = getComputedStyle(probe).color;
      probe.remove();
      expect(getComputedStyle(path).fill).toBe(symbolColor);
      expect(getComputedStyle(tank).borderTopWidth).toBe("0px");
    });

    it.each([
      [
        "in a symbol list",
        (config: Node.ConfigOf<"tank">) => (
          <div style={{ position: "relative", width: 300, height: 300 }}>
            <Node.REGISTRY.tank.Preview {...config} />
          </div>
        ),
      ],
      [
        "in a thumbnail",
        (config: Node.ConfigOf<"tank">) => <Node.Thumbnail config={config} />,
      ],
    ])("should size its box to its drawing %s", async (_, host) => {
      const config = Node.createConfig({ variant: "tank", dimensions: SIZE });
      const { container } = await renderThemed(
        <SynnaxWrapper>{host(config)}</SynnaxWrapper>,
      );
      const tank = container.querySelector(`.${CSS.B("tank")}`);
      const drawing = container.querySelector(`.${CSS.BE("tank", "drawing")}`);
      if (tank == null || drawing == null) throw new Error("no tank drawing");
      const { x, y, width, height } = tank.getBoundingClientRect();
      expect(drawing.getBoundingClientRect()).toMatchObject({ x, y, width, height });
    });

    it("should paint a label in its center over its fill", async () => {
      const container = await renderTank(
        { x: 50, y: 10 },
        {
          fillColor: { type: "fixed", value: "#ff0000" },
          label: { text: "Tank" },
          places: { items: [{ item: "label", side: "center" }] },
        },
      );
      const label = container.querySelector<HTMLElement>(
        `.${CSS.BE("symbol", "label")}`,
      );
      const path = container.querySelector<SVGPathElement>(
        `.${CSS.BE("tank", "body")}`,
      );
      if (label == null || path == null) throw new Error("no label or fill");
      // Hit testing follows paint order, so both take the pointer for the probe.
      path.style.pointerEvents = "all";
      label.style.pointerEvents = "auto";
      // React Flow hides a node from hit testing until it measures the node.
      const node = label.closest(".react-flow__node");
      if (node == null) throw new Error("no node");
      await vi.waitFor(() => expect(getComputedStyle(node).visibility).toBe("visible"));
      const { x, y, width, height } = label.getBoundingClientRect();
      const top = document.elementFromPoint(x + width / 2, y + height / 2);
      expect(label.contains(top)).toBe(true);
    });
  });
  describe("openings", () => {
    // Keep the 800 px flow in view when sampling its walls at high zoom.
    beforeAll(async () => await page.viewport(1000, 1000));

    const TUBE = { width: 10 };
    /** FILLET is the radius of the curve from a pipe wall to a vessel wall. */
    const FILLET = 5;

    /** Shape is the size and corner radii of a tank, in pixels and percent, and the
     * nozzles it places. */
    interface Shape {
      dimensions?: dimensions.Dimensions;
      radius?: xy.XY;
      nozzles?: Record<string, schematic.Nozzle>;
      ends?: schematic.Ends;
      supports?: schematic.VesselSupports;
    }

    /** OUTLINES holds a tank of each shape and head, by name. */
    const OUTLINES = {
      tank: {},
      sphere: { shape: "sphere", dimensions: { width: 120, height: 120 } },
      flat: { heads: "flat" },
      dished: { heads: "dished" },
      round: { heads: "round" },
      cone: { heads: "cone" },
      lying: {
        shape: "horizontal",
        heads: "dished",
        dimensions: { width: 200, height: 90 },
      },
      "lying round": {
        shape: "horizontal",
        heads: "round",
        dimensions: { width: 200, height: 90 },
      },
    } satisfies Record<string, Omit<Node.Input<"tank">, "variant">>;

    // A clear fill turns off the tint of a tank with no level, so the flow's background
    // can stand in for the level that the canvas draws under a live tank.
    const CLEAR = { type: "fixed", value: "#00000000" } as const;

    const tankOf =
      (input: Omit<Node.Input<"tank">, "variant">) =>
      ({ id, data }: { id: string; data: Shape }): ReactElement => {
        const Symbol = Node.REGISTRY.tank.Node;
        const config = Node.createConfig({
          variant: "tank",
          fillColor: CLEAR,
          ...input,
          ...(data.dimensions == null ? {} : { dimensions: data.dimensions }),
          ...(data.radius == null
            ? {}
            : { borderRadius: border.constructRadius(data.radius) }),
          ...(data.nozzles == null ? {} : { nozzles: data.nozzles }),
          ...(data.ends == null ? {} : { ends: data.ends }),
          ...(data.supports == null ? {} : { supports: data.supports }),
        });
        return (
          <Symbol
            nodeKey={id}
            selected={false}
            config={config}
            name=""
            onNameChange={NOOP}
            onConfigChange={NOOP}
          />
        );
      };

    type Outline = keyof typeof OUTLINES;
    const tanks = Object.fromEntries(
      Object.entries(OUTLINES).map(([name, input]) => [name, tankOf(input)]),
    ) as Record<Outline, ReturnType<typeof tankOf>>;

    const SYMBOLS = {
      ...tanks,
      filled: tankOf({
        dimensions: { width: 104, height: 150 },
        heads: "round",
        fillColor: { type: "fixed", value: "#2248c348" },
      }),
      box: ({ id }: { id: string }): ReactElement => {
        const Symbol = Node.REGISTRY.box.Node;
        const config = Node.createConfig({ variant: "box" });
        return (
          <Symbol
            nodeKey={id}
            selected={false}
            config={config}
            name=""
            onNameChange={NOOP}
            onConfigChange={NOOP}
          />
        );
      },
      cylinder: ({ id, data }: { id: string; data: Shape }): ReactElement => {
        const Symbol = Node.REGISTRY.cylinder.Node;
        const config = Node.createConfig({
          variant: "cylinder",
          ...(data.dimensions == null ? {} : { dimensions: data.dimensions }),
        });
        return (
          <Symbol
            nodeKey={id}
            selected={false}
            config={config}
            name=""
            onNameChange={NOOP}
            onConfigChange={NOOP}
          />
        );
      },
    };

    /** heldFlow is a flow that holds one symbol, with a pipe of tube at handle. The
     * view pans by pan, in screen pixels, so a spec can keep what it samples on the
     * page at a high zoom. */
    const heldFlow = (
      variant: keyof typeof SYMBOLS,
      handle: string | null,
      tube?: Tube.Tube,
      shape: Shape = {},
      zoom: number = 1,
      pan: xy.XY = { x: 0, y: 0 },
    ): ReactElement => {
      const nodeTypes: NodeTypes = { held: SYMBOLS[variant] };
      const nodes: RFNode[] = [
        { id: "s", type: "held", position: SYMBOL_POSITION, data: { ...shape } },
      ];
      const occupied = Node.Handle.occupiedOf(
        handle == null
          ? []
          : [
              {
                key: "p",
                source: { node: "s", param: handle },
                target: { node: "x", param: "1" },
                tube,
              },
            ],
      );
      return (
        <SynnaxWrapper>
          <div style={{ width: 800, height: 800 }}>
            <Haul.Provider>
              <ReactFlowProvider>
                <Node.Handle.OccupiedProvider value={occupied}>
                  <ReactFlow
                    className={CSS.B("schematic")}
                    nodes={nodes}
                    nodeTypes={nodeTypes}
                    defaultViewport={{ ...pan, zoom }}
                    maxZoom={Math.max(2, zoom)}
                  />
                </Node.Handle.OccupiedProvider>
              </ReactFlowProvider>
            </Haul.Provider>
          </div>
        </SynnaxWrapper>
      );
    };

    const renderHeld = async (
      variant: keyof typeof SYMBOLS,
      handle: string | null,
      tube?: Tube.Tube,
      shape: Shape = {},
      port: string | null = handle,
    ): Promise<Element> => {
      const { container } = await renderThemed(heldFlow(variant, handle, tube, shape));
      await vi.waitFor(() =>
        expect(
          container.querySelector(
            port == null ? ".react-flow__node" : `.${CSS.BE("handle", port)}`,
          ),
        ).not.toBeNull(),
      );
      return container;
    };

    const fillets = (container: Element): SVGPathElement | null =>
      container.querySelector(`.${CSS.BE("nozzle", "fillets")}`);

    it("should open a tank wall where a pipe holds a handle", async () => {
      const container = await renderHeld("tank", "1", TUBE);
      const curves = fillets(container);
      expect(curves?.getAttribute("d")?.match(/M/g)).toHaveLength(2);
      // The tank joins covers that do not touch into one path.
      const covers = container.querySelectorAll(`.${CSS.BE("nozzle", "ground")} path`);
      expect(subpaths(covers)).toBe(3);
    });

    it.each([6, 10, 14, 20])(
      "should keep the same wall thickness across a %i px pipe and a vessel",
      async (width) => {
        const tube = { ...TUBE, width };
        for (const variant of ["tank", "cylinder"] as const) {
          const container = await renderHeld(variant, "8", tube);
          const curves = fillets(container);
          if (curves == null) throw new Error("missing fillets");
          expect(parseFloat(getComputedStyle(curves).strokeWidth)).toBe(Tube.WALL);
          const wall = container.querySelector(
            variant === "tank" ? `.${CSS.BE("nozzle", "neck")}` : WALLS.cylinder,
          );
          if (wall == null) throw new Error("missing wall");
          expect(parseFloat(getComputedStyle(wall).strokeWidth)).toBe(Tube.WALL);
        }
      },
    );

    it("should paint the fillets in the symbol color, over the ground", async () => {
      const container = await renderHeld("tank", "8", TUBE);
      const curves = fillets(container);
      const tank = container.querySelector(`.${CSS.B("tank")}`);
      if (curves == null || tank == null) throw new Error("no opening");
      const probe = document.createElement("div");
      probe.style.color = "var(--pluto-symbol-display)";
      probe.style.fill = "var(--pluto-gray-l0)";
      tank.appendChild(probe);
      const { color: symbolColor, fill: ground } = getComputedStyle(probe);
      probe.remove();
      expect(getComputedStyle(curves).stroke).toBe(symbolColor);
      const cover = container.querySelector(`.${CSS.BE("nozzle", "ground")} path`);
      if (cover == null) throw new Error("no cover");
      expect(getComputedStyle(cover).fill).toBe(ground);
    });

    /** LEVEL stands in for a tank's level, which the canvas draws under the tank. */
    const LEVEL = [0, 128, 255];

    /** rgbOf returns the red, green, and blue of a color the browser computed. */
    const rgbOf = (css: string): number[] =>
      [...css.matchAll(/[\d.]+/g)].slice(0, 3).map(([v]) => Number(v));

    /** pixels returns the red, green, and blue on screen at each point, in pixels from
     * the top left of el. */
    const pixels = async (el: Element, points: xy.XY[]): Promise<number[][]> => {
      const shot = await page.screenshot({ element: el, save: false });
      const blob = await (await fetch(`data:image/png;base64,${shot}`)).blob();
      const image = await createImageBitmap(blob);
      const canvas = new OffscreenCanvas(image.width, image.height);
      const ctx = canvas.getContext("2d");
      if (ctx == null) throw new Error("no 2D canvas context");
      ctx.drawImage(image, 0, 0);
      const ratio = image.width / el.getBoundingClientRect().width;
      return points.map((p) => {
        const { data } = ctx.getImageData(
          Math.floor(p.x * ratio),
          Math.floor(p.y * ratio),
          1,
          1,
        );
        return [...data].slice(0, 3);
      });
    };

    const pixel = async (el: Element, p: xy.XY): Promise<number[]> =>
      (await pixels(el, [p]))[0];

    const expectNear = (got: number[], want: number[]): void => {
      for (const [i, c] of got.entries())
        expect(Math.abs(c - want[i]), got.join(",")).toBeLessThan(4);
    };

    it.each(Object.keys(OUTLINES) as Outline[])(
      "should show the level where a pipe enters the wall of the %s outline",
      async (variant) => {
        const { container } = await renderThemed(heldFlow(variant, "4", TUBE, {}, 2));
        const flow = container.querySelector<HTMLElement>(".react-flow");
        const tank = container.querySelector<HTMLElement>(`.${CSS.B("tank")}`);
        const node = container.querySelector(".react-flow__node");
        if (flow == null || tank == null || node == null) throw new Error("no tank");
        expect(fillets(container)).not.toBeNull();
        flow.style.background = `rgb(${LEVEL.join(",")})`;
        const probe = document.createElement("div");
        probe.style.fill = "var(--pluto-gray-l0)";
        tank.appendChild(probe);
        const ground = rgbOf(getComputedStyle(probe).fill);
        probe.remove();
        await vi.waitFor(() =>
          expect(getComputedStyle(node).visibility).toBe("visible"),
        );
        const { width, height } = tank.getBoundingClientRect();
        // At twice the zoom the middle of the wall sits 1.5 screen pixels above
        // the bottom. Sample a full pixel on either side of the clip.
        expectNear(await pixel(tank, { x: width / 2, y: height - 2.5 }), LEVEL);
        expectNear(await pixel(tank, { x: width / 2, y: height - 0.5 }), ground);
      },
    );

    /** offBlend returns how far the color c sits from every blend of a and b. */
    const offBlend = (c: number[], a: number[], b: number[]): number => {
      const ab = b.map((v, i) => v - a[i]);
      const ac = c.map((v, i) => v - a[i]);
      const dot = (u: number[], v: number[]): number =>
        u.reduce((sum, x, i) => sum + x * v[i], 0);
      const t = Math.min(Math.max(dot(ac, ab) / dot(ab, ab), 0), 1);
      return Math.hypot(...ac.map((v, i) => v - t * ab[i]));
    };

    it.each([
      ["light", Theming.SYNNAX_LIGHT],
      ["dark", Theming.SYNNAX_DARK],
    ] as const)(
      "should show no wall across an opening in a curved wall in the %s theme",
      async (_, theme) => {
        const { container } = await render(
          <Theming.Provider theme={theme}>
            {heldFlow("round", "2", TUBE, {}, 2)}
          </Theming.Provider>,
        );
        const node = await vi.waitFor(() => {
          const found = container.querySelector(".react-flow__node");
          if (found == null) throw new Error("no node");
          expect(getComputedStyle(found).visibility).toBe("visible");
          return found;
        });
        const flow = container.querySelector<HTMLElement>(".react-flow");
        const tank = node.querySelector(`.${CSS.B("tank")}`);
        const port = node.querySelector(`.${CSS.BE("handle", "2")}`);
        if (flow == null || tank == null || port == null) throw new Error("no tank");
        flow.style.background = `rgb(${LEVEL.join(",")})`;
        const ground = rgbOf(resolve("var(--pluto-gray-l0)", "fill"));
        const t = tank.getBoundingClientRect();
        const h = port.getBoundingClientRect();
        // The pipe leaves the head upward from its handle, which sits on the outer edge
        // of the wall. Down the pipe's middle, the opening shows the ground outside the
        // middle of the wall and the level inside it, and never the wall.
        const x = h.x + h.width / 2 - t.x;
        const y = h.y + h.height / 2 - t.y;
        const down = Array.from({ length: 25 }, (_, i) => ({ x, y: y - 4 + i / 2 }));
        const seen = await pixels(tank, down);
        for (const [i, c] of seen.entries())
          expect(offBlend(c, ground, LEVEL), `${c.join(",")} at ${i}`).toBeLessThan(24);
      },
    );

    it("should leave a tank wall closed where a wire holds a handle", async () => {
      const container = await renderHeld("tank", "1");
      expect(fillets(container)).toBeNull();
    });

    it("should leave a box closed where a pipe holds a handle", async () => {
      const container = await renderHeld("box", "8", TUBE);
      expect(fillets(container)).toBeNull();
    });

    it("should tint the inside of a cylinder with no fill color in its wall color", async () => {
      const container = await renderHeld("cylinder", null);
      const cylinder = container.querySelector(`.${CSS.B("cylinder")}`);
      if (cylinder == null) throw new Error("no cylinder");
      const svg = cylinder.querySelector("svg");
      if (svg == null) throw new Error("no drawing");
      const probe = document.createElementNS("http://www.w3.org/2000/svg", "g");
      probe.style.color = `color-mix(in srgb, var(--pluto-symbol-display) ${
        Flow.TINT.rest * 100
      }%, var(--pluto-gray-l0))`;
      svg.appendChild(probe);
      const tint = srgb(getComputedStyle(probe).color).slice(0, 3);
      probe.remove();
      const { width, height } = cylinder.getBoundingClientRect();
      expectNear(await pixel(cylinder, { x: width / 2, y: height * 0.7 }), tint);
    });

    it("should open a cylinder wall where a pipe holds a handle", async () => {
      const container = await renderHeld("cylinder", "4", TUBE);
      expect(fillets(container)?.getAttribute("d")?.match(/M/g)).toHaveLength(2);
    });

    const WALLS = {
      tank: `.${CSS.BE("tank", "ring")}`,
      cylinder: `.${CSS.BE("cylinder", "wall")}`,
    };

    /** onScreen returns the points of a path's data, in screen pixels. */
    const onScreen = (path: SVGPathElement): DOMPoint[] => {
      const ctm = path.getScreenCTM();
      if (ctm == null) throw new Error("no screen transform");
      return [...(path.getAttribute("d") ?? "").matchAll(/(-?[\d.]+),(-?[\d.]+)/g)].map(
        ([, x, y]) => new DOMPoint(Number(x), Number(y)).matrixTransform(ctm),
      );
    };

    /** gap returns how far p sits from the path, in pixels. */
    const gap = (path: SVGPathElement, p: DOMPoint): number => {
      const ctm = path.getScreenCTM();
      if (ctm == null) throw new Error("no screen transform");
      const at = p.matrixTransform(ctm.inverse());
      const off = (length: number): number => {
        const { x, y } = path.getPointAtLength(length);
        return Math.hypot(x - at.x, y - at.y) * Math.hypot(ctm.a, ctm.b);
      };
      const step = path.getTotalLength() / 200;
      const near = Array.from({ length: 201 }, (_, i) => off(i * step));
      let center = near.indexOf(Math.min(...near)) * step;
      for (let span = step / 2; span > 0.01; span /= 2)
        for (const next of [center - span, center + span])
          if (off(next) < off(center)) center = next;
      return off(center);
    };

    it.each([
      ...(Object.keys(OUTLINES) as Outline[]).flatMap((variant) =>
        ["1", "2", "3", "4", "5", "6", "7", "8"].map((handle) => ({ variant, handle })),
      ),
      ...["2", "3", "4", "5", "6", "7", "8"].map((handle) => ({
        variant: "cylinder" as const,
        handle,
      })),
    ])(
      "should meet the $variant wall around the pipe at handle $handle",
      async ({ variant, handle }) => {
        const container = await renderHeld(variant, handle, TUBE);
        const curves = fillets(container);
        const wall = container.querySelector<SVGPathElement>(
          variant === "cylinder" ? WALLS.cylinder : WALLS.tank,
        );
        const port = container.querySelector(`.${CSS.BE("handle", handle)}`);
        if (curves == null || wall == null || port == null)
          throw new Error("no opening");
        // Each curve leaves a pipe wall along the pipe and ends on the middle of the
        // vessel wall. A tank's wall is a ring whose edges sit half a stroke from it.
        const [start, control, end, otherStart, , otherEnd] = onScreen(curves);
        const middle = variant === "cylinder" ? 0 : Tube.WALL / 2;
        expect(Math.abs(gap(wall, end) - middle)).toBeLessThan(0.5);
        expect(Math.abs(gap(wall, otherEnd) - middle)).toBeLessThan(0.5);
        // The handle sits as far from one pipe wall as from the other.
        const rect = port.getBoundingClientRect();
        const at = { x: rect.x + rect.width / 2, y: rect.y + rect.height / 2 };
        const along = { x: control.x - start.x, y: control.y - start.y };
        const side = (p: DOMPoint): number =>
          ((at.x - p.x) * along.y - (at.y - p.y) * along.x) /
          Math.hypot(along.x, along.y);
        expect(Math.abs(side(start) + side(otherStart))).toBeLessThan(1);
      },
    );

    it.each(
      [
        { tank: "narrow", shape: { dimensions: { width: 40, height: 80 } } },
        { tank: "deep headed", shape: { radius: { x: 50, y: 30 } } },
      ].flatMap(({ tank, shape }) =>
        [6, 10, 14, 20].flatMap((width) =>
          ["2", "3", "5", "6"].map((handle) => ({ tank, shape, width, handle })),
        ),
      ),
    )(
      "should keep the fillets on a $tank tank at handle $handle of a $width px pipe",
      async ({ shape, width, handle }) => {
        const container = await renderHeld("tank", handle, { width }, shape);
        const d = fillets(container)?.getAttribute("d");
        const view = container.querySelector<SVGSVGElement>(
          `.${CSS.BE("tank", "wall")}`,
        )?.viewBox.baseVal;
        if (d == null || view == null) throw new Error("no opening");
        const [start, , end, otherStart, , otherEnd] = [
          ...d.matchAll(/(-?[\d.]+),(-?[\d.]+)/g),
        ].map(([, x, y]) => ({ x: Number(x), y: Number(y) }));
        const { width: w, height: h } = view;
        for (const [a, b] of [
          [start, end],
          [otherStart, otherEnd],
        ]) {
          // Each curve ends on the tank, and each of its arms is at most a fillet.
          expect(b.x).toBeGreaterThanOrEqual(0);
          expect(b.x).toBeLessThanOrEqual(w);
          expect(b.y).toBeGreaterThanOrEqual(0);
          expect(b.y).toBeLessThanOrEqual(h);
          expect(Math.hypot(a.x - b.x, a.y - b.y)).toBeLessThanOrEqual(2 * FILLET);
        }
      },
    );

    it.each(
      [14, 20].flatMap((width) =>
        ["2", "3", "4", "5", "6", "7", "8"].map((handle) => ({ width, handle })),
      ),
    )(
      "should end the fillets on the wall of a small cylinder at handle $handle of a $width px pipe",
      async ({ width, handle }) => {
        const container = await renderHeld(
          "cylinder",
          handle,
          { width },
          { dimensions: { width: 33, height: 90 } },
        );
        const curves = fillets(container);
        const wall = container.querySelector<SVGPathElement>(WALLS.cylinder);
        if (curves == null || wall == null) throw new Error("no opening");
        const [, , end, , , otherEnd] = onScreen(curves);
        expect(gap(wall, end)).toBeLessThan(0.5);
        expect(gap(wall, otherEnd)).toBeLessThan(0.5);
      },
    );

    describe("at stored nozzles", () => {
      const nozzle = (
        edge: location.Outer,
        at: number,
        rest: Partial<schematic.Nozzle> = {},
      ): schematic.Nozzle => ({ edge, at, blind: false, ...rest });

      /** PLACES holds a nozzle away from every default point on each side. */
      const PLACES = {
        "the top at 37%": nozzle("top", 0.37),
        "the top at 64%": nozzle("top", 0.64),
        "the bottom at 41%": nozzle("bottom", 0.41),
        "the bottom at 68%": nozzle("bottom", 0.68),
        "the left at 30%": nozzle("left", 0.3),
        "the right at 71%": nozzle("right", 0.71),
      };

      const handles = (container: Element): string[] =>
        [...container.querySelectorAll(".react-flow__handle")]
          .map((h) => h.getAttribute("data-handleid") ?? "")
          .sort();

      it("should place the eight default points on a tank with no nozzles", async () => {
        const container = await renderHeld("tank", null, TUBE, {}, "1");
        expect(handles(container)).toEqual(["1", "2", "3", "4", "5", "6", "7", "8"]);
      });

      it("should place only its nozzles once a tank has them", async () => {
        const nozzles = { "4": nozzle("bottom", 0.5), n: nozzle("left", 0.3) };
        const container = await renderHeld("tank", null, TUBE, { nozzles }, "n");
        expect(handles(container)).toEqual(["4", "n"]);
      });

      it.each(
        (Object.keys(OUTLINES) as Outline[]).flatMap((variant) =>
          Object.entries(PLACES).map(([place, at]) => ({ variant, place, at })),
        ),
      )(
        "should meet the $variant wall around a pipe at a nozzle on $place",
        async ({ variant, at }) => {
          const container = await renderHeld(variant, "n", TUBE, {
            nozzles: { n: at },
          });
          const curves = fillets(container);
          const wall = container.querySelector<SVGPathElement>(WALLS.tank);
          const port = container.querySelector(`.${CSS.BE("handle", "n")}`);
          if (curves == null || wall == null || port == null)
            throw new Error("no opening");
          const [start, control, end, otherStart, , otherEnd] = onScreen(curves);
          expect(Math.abs(gap(wall, end) - Tube.WALL / 2)).toBeLessThan(0.5);
          expect(Math.abs(gap(wall, otherEnd) - Tube.WALL / 2)).toBeLessThan(0.5);
          const rect = port.getBoundingClientRect();
          const middle = { x: rect.x + rect.width / 2, y: rect.y + rect.height / 2 };
          const along = { x: control.x - start.x, y: control.y - start.y };
          const side = (p: DOMPoint): number =>
            ((middle.x - p.x) * along.y - (middle.y - p.y) * along.x) /
            Math.hypot(along.x, along.y);
          expect(Math.abs(side(start) + side(otherStart))).toBeLessThan(1);
        },
      );

      /** flanges returns how many flange rings a tank draws, which it joins into few
       * paths. */
      const flanges = (container: Element): number =>
        subpaths(container.querySelectorAll(`.${CSS.BE("nozzle", "ring")}`));

      it("should draw a blind nozzle that no pipe holds as a stub with a blind flange", async () => {
        const container = await renderHeld(
          "tank",
          null,
          TUBE,
          {
            nozzles: { n: nozzle("left", 0.3, { blind: true }) },
            ends: "flanged",
          },
          "n",
        );
        expect(fillets(container)).not.toBeNull();
        expect(flanges(container)).toBe(2);
      });

      it("should close a blind nozzle that is not flanged with a cap", async () => {
        const container = await renderHeld(
          "tank",
          null,
          TUBE,
          {
            nozzles: { n: nozzle("top", 0.4, { blind: true }) },
          },
          "n",
        );
        const walls = container.querySelectorAll(`.${CSS.BE("nozzle", "neck")}`);
        expect(walls).toHaveLength(1);
        expect(walls[0].getAttribute("d")).toContain("A");
        expect(flanges(container)).toBe(0);
      });

      it("should leave the wall closed at a nozzle that is not blind and holds no pipe", async () => {
        const container = await renderHeld(
          "tank",
          null,
          TUBE,
          {
            nozzles: { n: nozzle("top", 0.4) },
          },
          "n",
        );
        expect(fillets(container)).toBeNull();
      });

      it.each(["a", "b"])(
        "should leave a blind nozzle open when a pipe holds handle %s at its port",
        async (handle) => {
          const container = await renderHeld("tank", handle, TUBE, {
            nozzles: {
              a: nozzle("left", 0.25, { blind: true }),
              b: nozzle("left", 0.25),
            },
          });
          expect(handles(container)).toEqual(["a", "b"]);
          const neck = container.querySelector(`.${CSS.BE("nozzle", "neck")}`);
          const d = neck?.getAttribute("d");
          expect(d).toBeTruthy();
          expect(d).not.toContain("A");
          expect(fillets(container)?.getAttribute("d")?.match(/M/g)).toHaveLength(2);
        },
      );

      it("should keep a blind flange when a pipe holds a different port", async () => {
        const container = await renderHeld("tank", "b", TUBE, {
          nozzles: {
            a: nozzle("left", 0.25, { blind: true, ends: "flanged" }),
            b: nozzle("left", 0.75),
          },
        });
        expect(flanges(container)).toBe(2);
        expect(fillets(container)?.getAttribute("d")?.match(/M/g)).toHaveLength(4);
      });

      it("should flange a nozzle whose own ends are flanged on a plain tank", async () => {
        const container = await renderHeld("tank", "n", TUBE, {
          nozzles: { n: nozzle("right", 0.7, { ends: "flanged" }) },
        });
        expect(flanges(container)).toBe(2);
      });

      it("should draw no flange at a welded nozzle of a flanged tank", async () => {
        const container = await renderHeld("tank", "n", TUBE, {
          nozzles: { n: nozzle("right", 0.7, { ends: "welded" }) },
          ends: "flanged",
        });
        expect(fillets(container)).not.toBeNull();
        expect(flanges(container)).toBe(0);
      });

      it("should take the tank's ends at a nozzle that sets none", async () => {
        const container = await renderHeld("tank", "n", TUBE, {
          nozzles: { n: nozzle("right", 0.7) },
          ends: "flanged",
        });
        expect(flanges(container)).toBe(2);
      });

      /** renderNozzle returns the tank and the flow that holds its entire drawing. */
      const renderNozzle = async (
        variant: keyof typeof SYMBOLS,
        handle: string | null,
        shape: Shape,
        zoom: number,
        pan?: xy.XY,
        theme = Theming.SYNNAX_LIGHT,
      ): Promise<{ tank: Element; flow: HTMLElement }> => {
        const { container } = await render(
          <Theming.Provider theme={theme}>
            {heldFlow(variant, handle, TUBE, shape, zoom, pan)}
          </Theming.Provider>,
        );
        return await vi.waitFor(() => {
          const flow = container.querySelector<HTMLElement>(".react-flow");
          const node = container.querySelector(".react-flow__node");
          const tank = node?.querySelector(`.${CSS.B("tank")}`);
          if (flow == null || node == null || tank == null) throw new Error("no tank");
          expect(getComputedStyle(node).visibility).toBe("visible");
          expect(fillets(tank)).not.toBeNull();
          return { tank, flow };
        });
      };

      it.each([
        ["light", Theming.SYNNAX_LIGHT, "top", 2],
        ["dark", Theming.SYNNAX_DARK, "left", 3],
      ] as const)(
        "should carry translucent fill through a nozzle without a seam in the %s theme",
        async (_, theme, side, zoom) => {
          const { tank, flow } = await renderNozzle(
            "filled",
            "n",
            { nozzles: { n: nozzle(side, 0.5) } },
            zoom,
            undefined,
            theme,
          );
          flow.style.background = "var(--pluto-gray-l0)";
          const f = flow.getBoundingClientRect();
          const t = tank.getBoundingClientRect();
          // From inside the tank through the cut to the middle of the neck.
          const through = Array.from({ length: 8 * zoom }, (_, i) => {
            const d = 4 * zoom - i;
            return side === "top"
              ? { x: t.x + t.width / 2 - f.x, y: t.y + d - f.y }
              : { x: t.x + d - f.x, y: t.y + t.height / 2 - f.y };
          });
          const [inside, ...rest] = await pixels(flow, through);
          expect(inside).not.toEqual(rgbOf(getComputedStyle(flow).backgroundColor));
          for (const c of rest) expectNear(c, inside);
        },
      );

      /** tankColor returns the red, green, and blue of the tank's wall, as a canvas
       * paints the color the browser computed. */
      const tankColor = (tank: Element): number[] => {
        const curves = fillets(tank);
        if (curves == null) throw new Error("no fillets");
        return srgb(getComputedStyle(curves).stroke).slice(0, 3);
      };

      /** Wall is where one pipe wall leaves its fillet, on the screen, and the
       * direction out of the tank along it. */
      interface Wall {
        from: DOMPoint;
        out: xy.XY;
      }

      /** wallsOf returns where each pipe wall of the tank's one opening leaves its
       * fillet. Each fillet runs from that point into the tank, so it gives the way
       * out. */
      const wallsOf = (tank: Element): Wall[] => {
        const curves = fillets(tank);
        if (curves == null) throw new Error("no fillets");
        const [a, ca, , b, cb] = onScreen(curves);
        return [
          [a, ca],
          [b, cb],
        ].map(([from, control]) => {
          const len = Math.hypot(from.x - control.x, from.y - control.y);
          return {
            from,
            out: { x: (from.x - control.x) / len, y: (from.y - control.y) / len },
          };
        });
      };

      /** along returns points every half pixel on a wall, from where it leaves its
       * fillet out to out pixels further, relative to the top left of el. */
      const along = ({ from, out }: Wall, to: number, el: Element): xy.XY[] => {
        const r = el.getBoundingClientRect();
        return Array.from({ length: Math.floor(to / 0.5) + 1 }, (_, i) => ({
          x: from.x + out.x * i * 0.5 - r.x,
          y: from.y + out.y * i * 0.5 - r.y,
        }));
      };

      /** faceOf returns how far out of where a wall leaves its fillet the nozzle's
       * flange starts. */
      const faceOf = (tank: Element, { from, out }: Wall): number => {
        const ring = tank.querySelector(`.${CSS.BE("nozzle", "ring")}`);
        if (ring == null) throw new Error("no flange");
        const r = ring.getBoundingClientRect();
        // The first ring stands nearest the wall, so its near side is the face.
        const near = {
          x: out.x > 0 ? r.left : out.x < 0 ? r.right : from.x,
          y: out.y > 0 ? r.top : out.y < 0 ? r.bottom : from.y,
        };
        return (near.x - from.x) * out.x + (near.y - from.y) * out.y;
      };

      const expectColor = (seen: number[][], want: number[], what: string): void => {
        for (const [i, c] of seen.entries())
          expect(
            Math.hypot(...c.map((v, j) => v - want[j])),
            `${what} at sample ${i}: ${c.join(",")}`,
          ).toBeLessThan(48);
      };

      it.each([1, 3])(
        "should run both walls of a flanged nozzle on a sphere's side into its flange with no gap at zoom %i",
        async (zoom) => {
          const { tank, flow } = await renderNozzle(
            "sphere",
            "n",
            { nozzles: { n: nozzle("left", 0.3, { ends: "flanged" }) } },
            zoom,
          );
          const color = tankColor(tank);
          const walls = wallsOf(tank);
          // The wall slopes across the pipe, so one fillet ends further out than the
          // other. Each wall still runs on to the flange in the tank's color.
          const [first, second] = walls.map((w) => faceOf(tank, w));
          expect(Math.abs(first - second)).toBeGreaterThan(zoom);
          for (const [i, wall] of walls.entries()) {
            const face = faceOf(tank, wall);
            const seen = await pixels(flow, along(wall, face - 0.5, flow));
            expectColor(seen, color, `wall ${i}`);
          }
        },
      );

      it.each([
        { ends: "flanged" as const, name: "a blind flange" },
        { ends: "plain" as const, name: "a cap" },
      ])(
        "should run both walls of a blind stub on a sphere's side out from its fillets with no gap, under $name",
        async ({ ends }) => {
          const { tank, flow } = await renderNozzle(
            "sphere",
            null,
            { nozzles: { n: nozzle("left", 0.3, { blind: true, ends }) } },
            3,
          );
          const color = tankColor(tank);
          const walls = wallsOf(tank);
          // The stub runs out past the fillet that ends furthest out, so both walls
          // run that far before the flange or the cap.
          const out = (w: Wall): number => {
            const [o] = walls;
            return (w.from.x - o.from.x) * o.out.x + (w.from.y - o.from.y) * o.out.y;
          };
          const furthest = Math.max(...walls.map(out));
          for (const [i, wall] of walls.entries()) {
            const seen = await pixels(
              flow,
              along(wall, furthest - out(wall) + 3, flow),
            );
            expectColor(seen, color, `wall ${i}`);
          }
        },
      );

      it("should leave no notch where a blind stub's walls leave its fillets", async () => {
        const zoom = 4;
        const { tank, flow } = await renderNozzle(
          "tank",
          null,
          { nozzles: { n: nozzle("top", 0.4, { blind: true }) } },
          zoom,
          { x: -300, y: -300 },
        );
        const color = tankColor(tank);
        const r = flow.getBoundingClientRect();
        for (const [i, { from, out }] of wallsOf(tank).entries()) {
          // The inner side of each wall faces the stub's bore, the other wall's way.
          const [a, b] = wallsOf(tank).map((w) => w.from);
          const sign = Math.sign(i === 0 ? b.x - a.x : a.x - b.x);
          // A pixel inside the end of the fillet, on the inner half of the wall's
          // stroke, just past the round end the stub's wall had there.
          const corner = {
            x: from.x + sign * (Tube.WALL / 4) * zoom - r.x,
            y: from.y - out.y * zoom - r.y,
          };
          expectColor(await pixels(flow, [corner]), color, `wall ${i}`);
        }
      });

      it("should hide a tank's supports behind the opening of a nozzle beside them in the dark theme", async () => {
        const zoom = 3;
        const { container } = await render(
          <Theming.Provider theme={Theming.SYNNAX_DARK}>
            {heldFlow(
              "dished",
              "n",
              TUBE,
              {
                dimensions: { width: 140, height: 290 },
                supports: "legs",
                nozzles: { n: nozzle("right", 0.8) },
              },
              zoom,
              { x: -500, y: -700 },
            )}
          </Theming.Provider>,
        );
        const node = await vi.waitFor(() => {
          const found = container.querySelector(".react-flow__node");
          if (found == null) throw new Error("no node");
          expect(getComputedStyle(found).visibility).toBe("visible");
          return found;
        });
        const flow = container.querySelector<HTMLElement>(".react-flow");
        const tank = node.querySelector(`.${CSS.B("tank")}`);
        const port = node.querySelector(`.${CSS.BE("handle", "n")}`);
        if (flow == null || tank == null || port == null) throw new Error("no tank");
        flow.style.background = `rgb(${LEVEL.join(",")})`;
        const ground = rgbOf(resolve("var(--pluto-gray-l0)", "fill"));
        const f = flow.getBoundingClientRect();
        const t = tank.getBoundingClientRect();
        const h = port.getBoundingClientRect();
        // The front leg stands at the side, from just above the pipe's axis down. In
        // the opening, between the middle of the wall and its inside, the level shows.
        const x = t.right - 1.5 * zoom - f.x;
        const y = h.y + h.height / 2 - f.y;
        const down = Array.from({ length: 7 }, (_, i) => ({
          x,
          y: y + (i - 2) * zoom,
        }));
        const seen = await pixels(flow, down);
        for (const [i, c] of seen.entries())
          expect(offBlend(c, ground, LEVEL), `${c.join(",")} at ${i}`).toBeLessThan(24);
      });

      it.each([
        ["capped", undefined],
        ["flanged", "flanged" as const],
      ])(
        "should hide a tank's rear leg behind a %s blind stub only as far as the stub reaches",
        async (_, ends) => {
          const zoom = 3;
          const { container } = await render(
            <Theming.Provider theme={Theming.SYNNAX_DARK}>
              {heldFlow(
                "dished",
                null,
                undefined,
                {
                  dimensions: { width: 140, height: 290 },
                  supports: "legs",
                  ends,
                  // The rear leg stands 24% of the width right of the middle.
                  nozzles: { n: nozzle("bottom", 0.74, { blind: true }) },
                },
                zoom,
                { x: -500, y: -700 },
              )}
            </Theming.Provider>,
          );
          const node = await vi.waitFor(() => {
            const found = container.querySelector(".react-flow__node");
            if (found == null) throw new Error("no node");
            expect(getComputedStyle(found).visibility).toBe("visible");
            return found;
          });
          const flow = container.querySelector<HTMLElement>(".react-flow");
          const port = node.querySelector(`.${CSS.BE("handle", "n")}`);
          if (flow == null || port == null) throw new Error("no tank");
          flow.style.background = `rgb(${LEVEL.join(",")})`;
          const f = flow.getBoundingClientRect();
          const h = port.getBoundingClientRect();
          // Down the rear leg from the wall, a quarter pixel at a time: the stub, then
          // the leg, which runs on to its base plate.
          const step = zoom / 4;
          const down = Array.from({ length: 80 }, (_, i) => ({
            x: h.x + h.width / 2 - f.x,
            y: h.y + h.height / 2 - f.y + i * step,
          }));
          const seen = await pixels(flow, down);
          // The stub's end is the last light pixel, of its cap or of its blind flange.
          const tip = seen.findLastIndex((c) => Math.min(...c) > 140);
          expect(tip).toBeGreaterThan(0);
          // Past the end, at most the half pixel a band leaves to spare shows the
          // level, not the leg.
          const level = seen
            .slice(tip + 1, tip + 17)
            .filter((c) => Math.hypot(...c.map((v, i) => v - LEVEL[i])) < 100);
          expect(level.length, seen.map((c) => c.join(",")).join(" ")).toBeLessThan(4);
        },
      );
    });

    it.each(["1", "9", "10"])(
      "should leave the valve of a cylinder closed where a pipe holds handle %s",
      async (handle) => {
        const container = await renderHeld("cylinder", handle, TUBE);
        expect(fillets(container)).toBeNull();
      },
    );
  });
});

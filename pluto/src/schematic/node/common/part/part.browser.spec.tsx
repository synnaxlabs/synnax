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
import { box } from "@synnaxlabs/x";
import { act } from "@testing-library/react";
import {
  type Node as RFNode,
  type NodeTypes,
  ReactFlow,
  ReactFlowProvider,
} from "@xyflow/react";
import { type PropsWithChildren, type ReactElement, useState } from "react";
import { describe, expect, it, vi } from "vitest";

import { CSS } from "@/css";
import { Keepout } from "@/schematic/keepout";
import { Node } from "@/schematic/node";
import { resolveBuiltin } from "@/schematic/node/symbol/resolve";
import { Tube } from "@/schematic/tube";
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

/**
 * renderPart renders a built-in part that a pipe of outer width tube holds, turned and
 * flipped as input says.
 */
const renderPart = async (
  name: string,
  tube?: number,
  input: Pick<Node.Input<"symbol">, "orientation" | "mirrored" | "scale"> = {},
): Promise<SVGSVGElement> => {
  const Symbol = Node.REGISTRY.symbol.Node;
  const config = Node.createConfig({
    variant: "symbol",
    spec: { type: "builtin", name },
    ...input,
  });
  const nodeTypes: NodeTypes = {
    part: ({ id }) => (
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
            tube: { width: tube },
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
 * had, so stored pipes stay on their handles. An instrument tap's handle 3, on its top,
 * joins the line to an instrument bubble. */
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
  instrument_tap: ["1", "2", "3"],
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
  it("should resize the arrestor housing without adding mesh at tiny scales", () => {
    const tubes = new Map([["1", 10]]);
    const markup = (scale: number): string =>
      resolveBuiltin("flame_arrestor", tubes, scale).spec!.drawing.markup;
    const width = viewBox(markup(1))[2];
    expect(viewBox(markup(0.5))[2]).toEqual(width);
    const bars = (scale: number) => markup(scale).match(/M/g)?.length;
    expect(bars(1e-9)).toEqual(bars(1));
  });

  it.each(["quick_disconnect", "axial_fan", "flame_arrestor"])(
    "should fit each end of %s to its own pipe",
    (name) => {
      const draw = (a: number, b: number) =>
        resolveBuiltin(
          name,
          new Map([
            ["1", a],
            ["2", b],
          ]),
          2,
        ).spec!.drawing.markup;
      expect(draw(6, 20)).not.toEqual(draw(20, 6));
      expect(draw(6, 20)).not.toEqual(draw(20, 20));
      expect(draw(20, 6)).not.toEqual(draw(20, 20));
    },
  );

  it("should keep the heater clearance on a scaled pipe", async () => {
    for (const scale of [0.5, 1, 2]) {
      const heights = [];
      for (const width of [6, 20]) {
        const svg = await renderPart("bake_out_heater", width, { scale });
        heights.push(svg.getBoundingClientRect().height);
      }
      expect(heights[1] - heights[0]).toBeCloseTo(14, 1);
    }
  });

  it.each([0.05, 0.5, 1, 2, 4, 10])(
    "should keep the vent and cap flush with both pipe walls at scale %d",
    async (scale) => {
      for (const width of Tube.WIDTHS)
        for (const name of ["vent", "cap"]) {
          const svg = await renderPart(name, width, { scale });
          const bounds = svg.getBoundingClientRect();
          const axis = bounds.top + bounds.height / 2;
          const [outside, inside] = svg.querySelectorAll("path");
          const wall = axis - width / 2;
          expect(outside.getBoundingClientRect().top).toBeCloseTo(wall, 1);
          expect(inside.getBoundingClientRect().top).toBeCloseTo(wall + Tube.WALL, 1);
          if (name === "vent")
            expect(outside.getBoundingClientRect().bottom).toBeCloseTo(
              axis + 1.5 * width + 7 * scale,
              1,
            );
        }
    },
  );

  it.each([0.5, 1, 2])(
    "should keep the tap and thermowell against the pipe at scale %d",
    async (scale) => {
      for (const width of [6, 20])
        for (const name of ["instrument_tap", "thermowell"]) {
          const svg = await renderPart(name, width, { scale });
          const bounds = svg.getBoundingClientRect();
          const axis = bounds.top + bounds.height / 2;
          const fitting = svg.querySelector("path")!.getBoundingClientRect();
          const wall = axis - width / 2;
          if (name === "instrument_tap") {
            const bore = svg.querySelector("path + path")!.getBoundingClientRect();
            expect(fitting.bottom).toBeCloseTo(wall + Tube.WALL, 1);
            expect(bore.bottom).toBeGreaterThan(wall + Tube.WALL);
          } else expect(fitting.bottom).toBeCloseTo(wall - 5 * scale, 0);
        }
    },
  );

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

  it.each(
    ["flange", "blind_flange"].flatMap((name) =>
      [
        [6, 14],
        [14, 22],
        [20, 28],
      ].map(([tube, height]) => ({ name, tube, height })),
    ),
  )(
    "should stand the $name 3 out of the walls of a pipe $tube wide",
    async ({ name, tube, height }) => {
      const svg = await renderPart(name, tube);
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

  it.each([6, 10, 20])(
    "should open a seam as wide as a ring in a flange on a pipe %i wide",
    async (tube) => {
      const svg = await renderPart("flange", tube);
      const [ring, seam, other] = [...svg.querySelectorAll("path")].map((s) =>
        s.getBBox(),
      );
      expect(ring.width).toBeCloseTo(2.5, 2);
      expect(seam.width).toBeCloseTo(ring.width, 2);
      expect(other.width).toBeCloseTo(ring.width, 2);
      // The seam closes the gap between the rings, and stands out as far as they do.
      expect(seam.x).toBeCloseTo(ring.x + ring.width, 2);
      expect(other.x).toBeCloseTo(seam.x + seam.width, 2);
      expect(seam.height).toBeCloseTo(ring.height, 2);
    },
  );

  /** center returns the center of a drawing's port, from the top left of its node. */
  const center = (svg: SVGSVGElement, port: string): { x: number; y: number } => {
    const node = svg.closest(".react-flow__node");
    const el = node?.querySelector(`.pluto-handle__${port}`);
    if (node == null || el == null) throw new Error(`no port ${port}`);
    const r = el.getBoundingClientRect();
    const n = node.getBoundingClientRect();
    return { x: r.left + r.width / 2 - n.left, y: r.top + r.height / 2 - n.top };
  };

  it.each(["top", "bottom"] as const)(
    "should keep a mirrored vent centered on the pipe when turned to the %s",
    async (orientation) => {
      for (const scale of [0.5, 2]) {
        const svg = await renderPart("vent", 14, {
          orientation,
          scale,
          mirrored: true,
        });
        const { left, width } = svg.getBoundingClientRect();
        const axis = left + width / 2;
        const [wall, bore] = [...svg.querySelectorAll("path")].map((path) =>
          path.getBoundingClientRect(),
        );
        const distance = (box: DOMRect): number =>
          Math.min(axis - box.left, box.right - axis);
        expect(distance(wall)).toBeCloseTo(7, 1);
        expect(distance(bore)).toBeCloseTo(7 - Tube.WALL, 1);
      }
    },
  );

  it.each(["top", "bottom"] as const)(
    "should turn a flange for a wide pipe to the %s at its full size",
    async (orientation) => {
      const svg = await renderPart("flange", 20, { orientation });
      const flat = (await renderPart("flange", 20)).getBoundingClientRect();
      // Turned, the drawing swaps its width and its height.
      const { width, height } = svg.getBoundingClientRect();
      expect(width).toBeCloseTo(flat.height, 1);
      expect(height).toBeCloseTo(flat.width, 1);
      const rest = await renderPart("flange", undefined, { orientation });
      // Each port stays on the pipe's center line, at the same point of the node.
      for (const port of ["1", "2"])
        expect(center(svg, port).x).toBeCloseTo(center(rest, port).x, 0);
    },
  );

  it("should keep a mirrored flange's ports at its rings for a wide pipe", async () => {
    const svg = await renderPart("flange", 20, { mirrored: true });
    const rest = await renderPart("flange", 20);
    const [one, two] = [center(svg, "1"), center(svg, "2")];
    // Mirroring swaps which ring each port sits at, on the pipe's center line.
    expect(one.x).toBeCloseTo(center(rest, "2").x, 0);
    expect(two.x).toBeCloseTo(center(rest, "1").x, 0);
    expect(one.y).toBeCloseTo(center(rest, "1").y, 0);
    expect(two.y).toBeCloseTo(center(rest, "2").y, 0);
  });

  it.each([6, 10, 14, 20])(
    "should narrow the bore of a pipe %i wide with the orifice's lips",
    async (tube) => {
      const svg = await renderPart("orifice", tube);
      const lips = svg.querySelector<SVGPathElement>("path.pluto--solid");
      if (lips == null) throw new Error("no lips");
      const bore = tube / 2 - 1.5;
      const inLips = (y: number): boolean => lips.isPointInFill(new DOMPoint(0, y));
      // Each lip reaches in from a wall of the bore, and the middle stays open.
      expect(inLips(-0.75 * bore)).toBe(true);
      expect(inLips(0.75 * bore)).toBe(true);
      expect(inLips(0)).toBe(false);
    },
  );

  it("should keep lines clear of a part that spills over its node on a wider pipe", async () => {
    const Symbol = Node.REGISTRY.symbol.Node;
    const config = Node.createConfig({
      variant: "symbol",
      spec: { type: "builtin", name: "flame_arrestor" },
    });
    const nodeTypes: NodeTypes = {
      part: ({ id }) => (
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
      { id: "p", type: "part", position: { x: 100, y: 100 }, data: {} },
    ];
    const store = Keepout.createStore();
    let setTube = (_: number): void => {};
    const Held = ({ children }: PropsWithChildren): ReactElement => {
      const [tube, set] = useState(10);
      setTube = set;
      const occupied = Node.Handle.occupiedOf([
        {
          key: "pipe",
          source: { node: "p", param: "1" },
          target: { node: "x", param: "1" },
          tube: { width: tube },
        },
      ]);
      return (
        <Node.Handle.OccupiedProvider value={occupied}>
          {children}
        </Node.Handle.OccupiedProvider>
      );
    };
    const { container } = await renderThemed(
      <SynnaxWrapper>
        <div style={{ width: 600, height: 600 }}>
          <Haul.Provider>
            <ReactFlowProvider>
              <Keepout.Context value={store}>
                <Held>
                  <ReactFlow
                    className={CSS.B("schematic")}
                    nodes={nodes}
                    nodeTypes={nodeTypes}
                    defaultViewport={{ x: 0, y: 0, zoom: 1 }}
                  />
                </Held>
              </Keepout.Context>
            </ReactFlowProvider>
          </Haul.Provider>
        </div>
      </SynnaxWrapper>,
    );
    const node = await vi.waitFor(() => {
      const el = container.querySelector<HTMLElement>(".react-flow__node");
      if (el?.querySelector("svg") == null) throw new Error("no drawing");
      return el;
    });
    const size = { width: node.offsetWidth, height: node.offsetHeight };
    await vi.waitFor(() => expect(store.get().has("p")).toBe(true));
    // The node keeps its size, and each drawing for a wider pipe spills over it.
    for (const tube of [14, 20]) {
      await act(async () => setTube(tube));
      const drawn = node.querySelector("svg")!.getBoundingClientRect();
      expect(drawn.width).toBeGreaterThan(size.width);
      await vi.waitFor(() =>
        expect(
          store
            .get()
            .get("p")!
            .some(
              ({ box: b, drawing }) =>
                drawing &&
                Math.abs(box.width(b) - drawn.width) < 0.5 &&
                Math.abs(box.height(b) - drawn.height) < 0.5,
            ),
        ).toBe(true),
      );
    }
    expect({ width: node.offsetWidth, height: node.offsetHeight }).toEqual(size);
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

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
import { location, type xy } from "@synnaxlabs/x";
import { type NodeTypes, ReactFlow, ReactFlowProvider } from "@xyflow/react";
import { describe, expect, it, vi } from "vitest";

import { CSS } from "@/css";
import { Route } from "@/schematic/edge/common/route";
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
/** LAP is how far, in pixels, a casing and its walls run on past each port. */
const LAP = 1;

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

/** Reach is how far each thing at a port reaches past the center of its handle, in
 * pixels along the way out of the handle. */
interface Reach {
  /** pipe is the end of the pipe on the handle. */
  pipe: number;
  casing: number;
  walls: number;
}

interface Rendered {
  node: HTMLElement;
  /** handle returns the center of a handle, from the top left of the flow. */
  handle: (key: string) => xy.XY;
  /** reach measures the port of handle key, which holds a pipe of outer width tube. */
  reach: (key: string, tube: number) => Reach;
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
  edit?: { orientation: location.Outer; mirrored: boolean },
): Promise<Rendered> => {
  const SymbolNode = Node.REGISTRY.symbol.Node;
  const selected = edit != null;
  const config = Node.createConfig({
    variant: "symbol",
    spec: { type: "builtin", name },
    scale,
    ...edit,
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
  const occupied = Node.Handle.occupiedOf(
    pipes.map(([handle, tube]) => ({
      key: `p${handle}`,
      source: { node: "p", param: handle },
      target: { node: `x${handle}`, param: "1" },
      tube: { width: tube },
    })),
  );
  const { container } = await renderThemed(
    <SynnaxWrapper>
      <div style={{ width: 800, height: 800 }}>
        <Haul.Provider>
          <ReactFlowProvider>
            <Node.Handle.OccupiedProvider value={occupied}>
              <ReactFlow
                className={CSS.cls(CSS.B("schematic"), CSS.editable(selected))}
                nodes={[
                  {
                    id: "p",
                    type: "symbol",
                    position: { x: 200, y: 200 },
                    data: {},
                    selected,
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
  if (selected)
    await vi.waitUntil(() => getComputedStyle(node).visibility === "visible");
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
  const handleOf = (key: string): Element => {
    const el = node.querySelector(`.${CSS.BE("handle", key)}`);
    if (el == null) throw new Error(`no handle ${key}`);
    return el;
  };
  const handle = (key: string): xy.XY => {
    const r = handleOf(key).getBoundingClientRect();
    return { x: r.x + r.width / 2 - origin.left, y: r.y + r.height / 2 - origin.top };
  };
  // A casing or wall path moves and draws lines only, so its numbers are its points.
  const vertices = (paths: SVGPathElement[]): xy.XY[] =>
    paths.flatMap((el) => {
      const v = (el.getAttribute("d") ?? "").match(/-?[\d.]+/g)?.map(Number) ?? [];
      return Array.from({ length: Math.floor(v.length / 2) }, (_, i) =>
        toFlow(el, new DOMPoint(v[2 * i], v[2 * i + 1])),
      );
    });
  // The first casing path is the casing's outline.
  const casing = node.querySelector<SVGPathElement>(".pluto-pump__casing");
  if (casing == null) throw new Error("pump has no casing");
  const reach = (key: string, tube: number): Reach => {
    const el = handleOf(key);
    const side = el.getAttribute("data-handlepos") ?? "";
    if (!location.isOuter(side)) throw new Error(`handle ${key} has no side`);
    const d = Route.OUTWARD[side];
    const c = handle(key);
    const along = (p: xy.XY): number => (p.x - c.x) * d.x + (p.y - c.y) * d.y;
    const across = (p: xy.XY): number =>
      Math.abs((p.x - c.x) * d.y - (p.y - c.y) * d.x);
    const farthest = (paths: SVGPathElement[]): number =>
      Math.max(
        ...vertices(paths)
          .filter((p) => across(p) <= tube / 2 + 1)
          .map(along),
      );
    const r = el.getBoundingClientRect();
    // A pipe ends TUCK inside the outer edge of its handle.
    const edge = (d.x === 0 ? r.height : r.width) / 2;
    return {
      pipe: edge - Route.TUCK,
      casing: farthest([casing]),
      walls: farthest(walls),
    };
  };
  const frame = node.querySelector(`.${CSS.BE("custom-drawing", "frame")}`);
  if (frame == null) throw new Error("drawing has no frame");
  const r = frame.getBoundingClientRect();
  return {
    node,
    handle,
    reach,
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
  // The ejector's side walls can pass close to its bottom port. Only the two ends
  // one pixel past this port belong to it.
  const end = port[along] + (key === "1" ? -LAP : LAP);
  const meeting = ends
    .filter((e) => Math.abs(e[along] - end) < TOLERANCE)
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
  it.each([
    ["piston_pump", "left", false, 1],
    ["diaphragm_pump", "right", true, 1.5],
    ["pump", "top", false, 1],
    ["centrifugal_compressor", "right", false, 1],
    ["ejection_pump", "left", true, 1],
    ["ejector_compressor", "bottom", true, 2],
  ] as const)(
    "should fit the grips to the drawing of %s facing %s",
    async (name, orientation, mirrored, scale) => {
      const { node } = await renderPump(
        name,
        [
          ["1", 6],
          ["2", 20],
        ],
        scale,
        {
          orientation,
          mirrored,
        },
      );
      const rect = (selector: string): DOMRect => {
        const el = node.querySelector(selector);
        if (el == null) throw new Error(`missing ${selector}`);
        return el.getBoundingClientRect();
      };
      const drawing = rect(".pluto-symbol__drawing > g");
      const first = rect(".react-flow__resize-control.top.left");
      const last = rect(".react-flow__resize-control.bottom.right");
      for (const gap of [
        drawing.top - (first.top + first.height / 2),
        drawing.left - (first.left + first.width / 2),
        last.bottom - last.height / 2 - drawing.bottom,
        last.right - last.width / 2 - drawing.right,
      ]) {
        expect(gap).toBeGreaterThanOrEqual(-TOLERANCE);
        expect(gap).toBeLessThan(3 * scale);
      }
    },
  );

  it("should let a press below the piston casing reach the canvas", async () => {
    const { node } = await renderPump("piston_pump", [], 1, {
      orientation: "left",
      mirrored: false,
    });
    const frame = node.getBoundingClientRect();
    const hit = (y: number) =>
      document
        .elementFromPoint(frame.left + frame.width / 2, y)
        ?.closest(".react-flow__node");
    expect(hit(frame.top + frame.height / 2)).toBe(node);
    expect(hit(frame.bottom - 2)).toBeNull();
  });

  describe.each(SUCTIONS)("%s handle %s", (name, key) => {
    it.each([
      [6, 1],
      [10, 1],
      [10, 2],
    ])("should meet the walls of a pipe %i wide at scale %i", async (tube, scale) => {
      await expectMeets(name, key, tube, scale);
    });
  });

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

  // Each kind, with a pipe on each port that opens into its casing.
  const KINDS = SUCTIONS.filter(([, key]) => key === "1").map(
    ([name]): [string, string[]] => [
      name,
      name === "ejection_pump" ? ["1", "2", "4"] : ["1", "2"],
    ],
  );

  describe.each(KINDS)("%s", (name, keys) => {
    it.each([
      [12, 8, 1],
      [6, 20, 0.5],
      [20, 6, 0.5],
    ])(
      "should meet suction %i and discharge %i at scale %s",
      async (suction, discharge, scale) => {
        const rendered = await renderPump(
          name,
          [
            ["1", suction],
            ["2", discharge],
          ],
          scale,
        );
        expectMeetsAt(rendered, "1", suction);
        expectMeetsAt(rendered, "2", discharge);
      },
    );

    it.each([
      [10, 0.5],
      [10, 1],
      [10, 2],
      [14, 1],
      [20, 0.5],
      [20, 1],
      [20, 2],
    ])(
      "should run its casing past the end of a pipe %i wide at scale %s",
      async (tube, scale) => {
        const rendered = await renderPump(
          name,
          keys.map((key): [string, number] => [key, tube]),
          scale,
        );
        for (const key of keys) {
          expectMeetsAt(rendered, key, tube);
          const { pipe, casing, walls } = rendered.reach(key, tube);
          expect(casing, `casing at port ${key}`).toBeGreaterThan(pipe);
          expect(walls, `walls at port ${key}`).toBeGreaterThan(pipe);
          expect(Math.abs(casing - LAP), `lap at port ${key}`).toBeLessThan(TOLERANCE);
          expect(Math.abs(walls - LAP), `wall lap at port ${key}`).toBeLessThan(
            TOLERANCE,
          );
        }
      },
    );
  });

  it("should raise the discharge of a volute above its suction", async () => {
    const { handle } = await renderPump("pump", [["1", 10]]);
    expect(handle("2").y).toBeLessThan(handle("1").y - 10);
  });
});

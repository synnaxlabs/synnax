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

import { schematic, type Synnax } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { resolve } from "@synnaxlabs/lyra/styletest";
import { Theming } from "@synnaxlabs/lyra/theming";
import { box, color, type dimensions, id, narrow, xy } from "@synnaxlabs/x";
import { type NodeProps, ReactFlowProvider, SmoothStepEdge } from "@xyflow/react";
import { createContext, type ReactElement, use } from "react";
import { describe, expect, it, vi } from "vitest";
import { page } from "vitest/browser";
import { render } from "vitest-browser-react";

import { Node } from "@/schematic/node";
import { Reported } from "@/schematic/reported";
import { createAsyncSynnaxWrapper, createSynnaxWrapper } from "@/testutil";
import { backdrop } from "@/vis/backdrop/aether";
import { Diagram } from "@/vis/diagram";
import { diagram } from "@/vis/diagram/aether";
import { BINDINGS } from "@/vis/diagram/testutil";
import { canvasTest } from "@/vis/render/testutil";

const SynnaxWrapper = createSynnaxWrapper({ client: null });

const THEMES = [
  ["light", Theming.SYNNAX_LIGHT],
  ["dark", Theming.SYNNAX_DARK],
] as const;

const KINDS: schematic.WallKind[] = ["sealed", "shield", "enclosure", "scope"];
const SIZES: dimensions.Dimensions[] = [
  { width: 300, height: 200 },
  { width: 120, height: 260 },
];
const SHAPES = "path, rect, circle, ellipse, line, polyline, polygon";
const PAINT = [
  "stroke",
  "fill",
  "stroke-width",
  "stroke-opacity",
  "stroke-dasharray",
  "fill-opacity",
];
const NOOP = (): void => {};

const round = (value: number): number => Math.round(value * 100) / 100;

// A computed color has more digits than its math keeps the same on each platform.
const roundAll = (text: string): string =>
  text.replace(/\d+\.\d+/g, (n) => round(Number(n)).toString());

const createWall = (
  outline: schematic.symbol.Ref,
  kind: schematic.WallKind,
  dims: dimensions.Dimensions,
): schematic.Wall => ({ kind, outline, dimensions: dims });

interface ContainerProps {
  wall?: schematic.Wall;
  name?: string;
}

const Container = ({ wall, name = "" }: ContainerProps): ReactElement => (
  <ReactFlowProvider>
    <Haul.Provider>
      <Node.GroupBox.Parents.Context value={new Map()}>
        <Node.GroupBox.spec.Node
          nodeKey="c"
          selected={false}
          name={name}
          onNameChange={NOOP}
          onConfigChange={NOOP}
          config={schematic.groupBoxNodeConfigZ.parse({ variant: "group_box", wall })}
        />
      </Node.GroupBox.Parents.Context>
    </Haul.Provider>
  </ReactFlowProvider>
);

interface Rendered {
  container: HTMLElement;
  unmount: () => Promise<void>;
}

const renderIn = async (
  theme: (typeof THEMES)[number][1],
  element: ReactElement,
): Promise<Rendered> => {
  const { container, unmount } = await render(
    <SynnaxWrapper>
      <Theming.Provider theme={theme}>{element}</Theming.Provider>
    </SynnaxWrapper>,
  );
  return { container, unmount: async () => await unmount() };
};

const wallOf = async (container: HTMLElement): Promise<SVGSVGElement> =>
  await vi.waitFor(() => {
    const svg = container.querySelector<SVGSVGElement>(".pluto-group-box__wall");
    if (svg == null || svg.querySelector(SHAPES) == null) throw new Error("no wall");
    return svg;
  });

/** @returns the geometry and the computed paint of each shape that svg draws. */
const fingerprint = (svg: SVGSVGElement): string[] =>
  Array.from(svg.querySelectorAll(SHAPES), (el) => {
    const style = getComputedStyle(el);
    const d = el.getAttribute("d") ?? "";
    return [d, ...PAINT.map((p) => roundAll(style.getPropertyValue(p)))].join(" | ");
  });

const sortKeys = (_: string, value: unknown): unknown =>
  narrow.isObject(value)
    ? Object.fromEntries(Object.entries(value).sort(([a], [b]) => (a < b ? -1 : 1)))
    : value;

describe("GroupBox walls", () => {
  it("should draw each built-in outline for each kind as recorded", async () => {
    const record: Record<string, Record<string, string[]>> = {};
    for (const [themeName, theme] of THEMES)
      for (const outline of Node.GroupBox.OUTLINES)
        for (const kind of KINDS)
          for (const dims of SIZES) {
            const wall = createWall({ type: "builtin", name: outline }, kind, dims);
            const { container, unmount } = await renderIn(
              theme,
              <Container wall={wall} />,
            );
            const svg = await wallOf(container);
            record[outline] ??= {};
            record[outline][`${themeName} ${kind} ${dims.width}x${dims.height}`] =
              fingerprint(svg);
            await unmount();
          }
    await expect(`${JSON.stringify(record, sortKeys, 2)}\n`).toMatchFileSnapshot(
      "__snapshots__/walls.json",
    );
  });

  it.each(Node.GroupBox.OUTLINES)(
    "should size the %s outline to the wall of its container",
    async (outline) => {
      const wall = createWall({ type: "builtin", name: outline }, "sealed", SIZES[1]);
      const { container } = await renderIn(
        Theming.SYNNAX_DARK,
        <Container wall={wall} />,
      );
      const svg = await wallOf(container);
      const { width, height } = svg.getBoundingClientRect();
      expect({ width, height }).toEqual(SIZES[1]);
      const box = container.querySelector<HTMLElement>(".pluto-group-box");
      expect(box?.style.width).toBe("120px");
      expect(box?.style.height).toBe("260px");
    },
  );

  it.each(THEMES)(
    "should draw the steel of the box outline in the theme's grays in %s",
    async (_, theme) => {
      const wall = createWall({ type: "builtin", name: "outline_box" }, "shield", {
        width: 200,
        height: 100,
      });
      const { container } = await renderIn(theme, <Container wall={wall} />);
      const [edge, core] = Array.from(
        (await wallOf(container)).querySelectorAll("path"),
      );
      expect(getComputedStyle(edge).stroke).toBe(
        resolve("var(--pluto-gray-l6)", "stroke"),
      );
      expect(getComputedStyle(core).stroke).toBe(
        resolve("var(--pluto-gray-l4)", "stroke"),
      );
    },
  );

  it("should draw a scope as a dashed limit in Rest at 70%", async () => {
    const wall = createWall({ type: "builtin", name: "outline_cabinet" }, "scope", {
      width: 200,
      height: 100,
    });
    const { container } = await renderIn(
      Theming.SYNNAX_DARK,
      <Container wall={wall} />,
    );
    const paths = (await wallOf(container)).querySelectorAll("path");
    expect(paths).toHaveLength(1);
    const style = getComputedStyle(paths[0]);
    expect(style.stroke).toBe(resolve("var(--pluto-gray-l9)", "stroke"));
    expect(style.strokeOpacity).toBe("0.7");
    expect(style.strokeDasharray.replace(/px/g, "")).toBe("7, 5");
  });

  it("should leave unfilled each shape of a custom outline that sets no fill", async () => {
    const client = createTestClient();
    const hull = await client.schematics.symbols.create({
      name: `Hull ${id.create()}`,
      data: {
        drawing: {
          type: "svg",
          markup:
            '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 50">' +
            '<path class="hull" d="M5 25 L50 5 L95 25 L50 45 Z" stroke="#888888"/>' +
            '<rect class="deck" x="20" y="20" width="60" height="10" fill="#444444"/>' +
            "</svg>",
        },
      },
    });
    const Wrapper = await createAsyncSynnaxWrapper({ client });
    const wall = createWall({ type: "custom", key: hull.key }, "sealed", {
      width: 200,
      height: 100,
    });
    const { container } = await render(
      <Wrapper>
        <Container wall={wall} />
      </Wrapper>,
    );
    const svg = await wallOf(container);
    const [outline, deck] = [".hull", ".deck"].map((selector) => {
      const shape = svg.querySelector(selector);
      if (shape == null) throw new Error(`no ${selector}`);
      return getComputedStyle(shape);
    });
    expect(outline.fill).toBe("none");
    expect(deck.fill).toBe("rgb(68, 68, 68)");
  });

  it("should draw the box for a missing outline", async () => {
    const wall = createWall({ type: "missing", key: "gone" }, "shield", {
      width: 200,
      height: 100,
    });
    const missing = await renderIn(Theming.SYNNAX_DARK, <Container wall={wall} />);
    const drawn = fingerprint(await wallOf(missing.container));
    await missing.unmount();
    const boxed = {
      ...wall,
      outline: { type: "builtin" as const, name: "outline_box" },
    };
    const box = await renderIn(Theming.SYNNAX_DARK, <Container wall={boxed} />);
    expect(drawn).toEqual(fingerprint(await wallOf(box.container)));
  });
});

describe("Trace", () => {
  it("should trace the box that stands in for a custom outline that fails to load", async () => {
    const client = createTestClient();
    const Wrapper = await createAsyncSynnaxWrapper({ client });
    const store = Reported.createStore<Node.GroupBox.Trace>();
    const load = Promise.withResolvers<never>();
    const retrieve = vi
      .spyOn(client.schematics.symbols, "retrieve")
      .mockReturnValue(load.promise);
    const wall = createWall(
      { type: "custom", key: "00000000-0000-4000-8000-000000000000" },
      "sealed",
      { width: 200, height: 100 },
    );
    await render(
      <Wrapper>
        <Theming.Provider theme={Theming.SYNNAX_DARK}>
          <Node.GroupBox.TraceContext value={store}>
            <Container wall={wall} />
          </Node.GroupBox.TraceContext>
        </Theming.Provider>
      </Wrapper>,
    );
    await vi.waitFor(() => expect(retrieve).toHaveBeenCalled());
    expect(store.get().get("c")).toBeUndefined();
    load.reject(new Error("The load failed."));
    const trace = await vi.waitFor(() => {
      const found = store.get().get("c");
      if (found == null || found.rings.length === 0) throw new Error("no trace");
      return found;
    });
    // The box runs along the edges of its drawing.
    const points = trace.rings.flatMap(({ points }) => points);
    const bound = box.bound(points.map((p) => xy.construct(p.x, p.y)));
    expect(box.left(bound)).toBeLessThan(trace.size.width * 0.05);
    expect(box.right(bound)).toBeGreaterThan(trace.size.width * 0.95);
    expect(box.top(bound)).toBeLessThan(trace.size.height * 0.05);
    expect(box.bottom(bound)).toBeGreaterThan(trace.size.height * 0.95);
  });
});

describe("Theme paint", () => {
  const spec = schematic.symbol.specZ.parse({
    drawing: {
      type: "svg",
      markup:
        '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 50">' +
        '<path class="hull" d="M5 25 L50 5 L95 25 L50 45 Z" stroke-width="2"/>' +
        '<path class="fin" d="M40 5 L30 0 L60 0 Z" stroke-width="1"/></svg>',
    },
    parts: [
      { key: "hull", name: "Hull", selectors: [".hull"] },
      { key: "fin", name: "Fin", selectors: [".fin"] },
    ],
    looks: [
      {
        key: "hull",
        part: "hull",
        stroke: { type: "theme", role: "wall" },
        fill: { type: "theme", role: "box" },
      },
      {
        key: "fin",
        part: "fin",
        stroke: { type: "theme", role: "rest" },
        fill: { type: "theme", role: "quiet" },
      },
    ],
  });

  const Painted = (): ReactElement => {
    const paints = Node.Custom.usePaints(spec, Node.Custom.NO_READINGS);
    return (
      <Node.Primitive.Div>
        <Node.Custom.Drawing spec={spec} paints={paints} />
      </Node.Primitive.Div>
    );
  };

  const shapesOf = async (container: HTMLElement): Promise<SVGPathElement[]> =>
    await vi.waitFor(() => {
      const hull = container.querySelector<SVGPathElement>(".hull");
      const fin = container.querySelector<SVGPathElement>(".fin");
      if (hull == null || fin == null) throw new Error("no drawing");
      expect(hull.style.stroke).not.toBe("");
      return [hull, fin];
    });

  it("should paint each part in the gray of its role in each theme, as recorded", async () => {
    const record: Record<string, Record<string, string>> = {};
    for (const [themeName, theme] of THEMES) {
      const { container, unmount } = await renderIn(
        theme,
        <ReactFlowProvider>
          <Painted />
        </ReactFlowProvider>,
      );
      const [hull, fin] = await shapesOf(container);
      expect(getComputedStyle(hull).stroke).toBe(
        resolve("var(--pluto-gray-l6)", "stroke"),
      );
      expect(getComputedStyle(hull).fill).toBe(resolve("var(--pluto-gray-l1)", "fill"));
      expect(getComputedStyle(fin).stroke).toBe(
        resolve("var(--pluto-gray-l9)", "stroke"),
      );
      expect(getComputedStyle(fin).fill).toBe(resolve("var(--pluto-gray-l7)", "fill"));
      record[themeName] = {
        hull: `${getComputedStyle(hull).stroke} | ${getComputedStyle(hull).fill}`,
        fin: `${getComputedStyle(fin).stroke} | ${getComputedStyle(fin).fill}`,
      };
      await unmount();
    }
    await expect(`${JSON.stringify(record, sortKeys, 2)}\n`).toMatchFileSnapshot(
      "__snapshots__/theme_paint.json",
    );
  });
});

describe("Container name", () => {
  const WALL = createWall({ type: "builtin", name: "outline_cabinet" }, "enclosure", {
    width: 200,
    height: 120,
  });

  it("should draw the name above the wall, from its left edge", async () => {
    const { container } = await renderIn(
      Theming.SYNNAX_DARK,
      <Container wall={WALL} name="Control cabinet" />,
    );
    const wall = (await wallOf(container)).getBoundingClientRect();
    const name = await vi.waitUntil(() =>
      Array.from(container.querySelectorAll("*")).find(
        (el) => el.children.length === 0 && el.textContent === "Control cabinet",
      ),
    );
    const at = name.getBoundingClientRect();
    expect(at.bottom).toBeLessThanOrEqual(wall.top);
    expect(at.bottom).toBeGreaterThan(wall.top - 20);
    expect(at.left).toBeCloseTo(wall.left, 0);
  });

  it("should draw no name for a container with none", async () => {
    const { container } = await renderIn(
      Theming.SYNNAX_DARK,
      <Container wall={WALL} name="" />,
    );
    await wallOf(container);
    expect(container.querySelector(".pluto-group-box")?.textContent).toBe("");
  });

  it("should draw no name for a group with no wall", async () => {
    const { container } = await renderIn(
      Theming.SYNNAX_DARK,
      <Container name="Feed" />,
    );
    await vi.waitUntil(() => container.querySelector(".pluto-group-box"));
    expect(container.textContent).not.toContain("Feed");
  });
});

describe("Container face", () => {
  /** LEVEL stands in for what the lower canvas draws under the wall, such as the level
   * of a tank that the container holds. */
  const LEVEL = [0, 128, 255];
  const AT: xy.XY = { x: 40, y: 30 };
  const PARENTS = new Map();
  const REGISTRY = { ...diagram.REGISTRY, ...backdrop.REGISTRY };

  interface Faced {
    container: HTMLElement;
    recorder: canvasTest.Recorder;
    /** resize gives the container a wall of another size, as a resize does. */
    resize: (wall: schematic.Wall) => Promise<void>;
  }

  const WallContext = createContext<schematic.Wall | null>(null);
  WallContext.displayName = "WallContext";

  const NodeView = ({
    id,
    positionAbsoluteX: x,
    positionAbsoluteY: y,
  }: NodeProps): ReactElement => {
    const wall = use(WallContext);
    if (wall == null) throw new Error("no wall");
    return (
      <Node.GroupBox.spec.Node
        nodeKey={id}
        position={{ x, y }}
        selected={false}
        name=""
        onNameChange={NOOP}
        onConfigChange={NOOP}
        config={schematic.groupBoxNodeConfigZ.parse({ variant: "group_box", wall })}
      />
    );
  };

  const NODE_TYPES = { custom: NodeView };
  const EDGE_TYPES = { default: SmoothStepEdge };

  /** renderFaced draws a container of wall in a diagram, at AT. */
  const renderFaced = async (
    wall: schematic.Wall,
    theme: (typeof THEMES)[number][1],
    client?: Synnax,
  ): Promise<Faced> => {
    const recorder = canvasTest.record();
    const Wrapper =
      client == null
        ? createSynnaxWrapper({
            client: null,
            renderContext: recorder,
            additionalRegistry: REGISTRY,
          })
        : await createAsyncSynnaxWrapper({
            client,
            renderContext: recorder,
            additionalRegistry: REGISTRY,
          });
    const tree = (w: schematic.Wall): ReactElement => (
      <Wrapper>
        <Theming.Provider theme={theme}>
          <Shortcut.Provider bindings={BINDINGS} os="macOS">
            <Haul.Provider>
              <Node.GroupBox.Parents.Context value={PARENTS}>
                <WallContext value={w}>
                  <div style={{ width: 600, height: 400 }}>
                    <Diagram.Provider>
                      <Diagram.Diagram
                        nodeTypes={NODE_TYPES}
                        edgeTypes={EDGE_TYPES}
                        nodes={[{ key: "c", position: AT }]}
                        edges={[]}
                        onMove={NOOP}
                        onConnect={NOOP}
                        onDelete={NOOP}
                        selected={[]}
                        onSelectionChange={NOOP}
                        editable={false}
                        onEditableChange={NOOP}
                        viewportMode="zoom"
                        onViewportModeChange={NOOP}
                        dragHandle=".pluto-drag-handle"
                        pointedNode={() => null}
                        isJunction={() => false}
                        snap={{ disabled: true, mode: "partner" }}
                        onSnapChange={NOOP}
                        visible
                      />
                    </Diagram.Provider>
                  </div>
                </WallContext>
              </Node.GroupBox.Parents.Context>
            </Haul.Provider>
          </Shortcut.Provider>
        </Theming.Provider>
      </Wrapper>
    );
    const { container, rerender } = await render(tree(wall));
    const flow = await vi.waitUntil(() =>
      container.querySelector<HTMLElement>(".react-flow"),
    );
    flow.style.background = `rgb(${LEVEL.join(",")})`;
    const resize = async (w: schematic.Wall): Promise<void> => {
      await rerender(tree(w));
    };
    return { container, recorder, resize };
  };

  /** faceBounds draws a frame and returns the box around what the face drew. */
  const faceBounds = (recorder: canvasTest.Recorder): box.Box => {
    recorder.lower2d.calls.length = 0;
    recorder.renderLast(diagram.Diagram.TYPE);
    return box.bound(
      recorder.lower2d.calls
        .filter((c) => c.op === "moveTo" || c.op === "lineTo")
        .map((c) => xy.construct(c.args[0] as number, c.args[1] as number)),
    );
  };

  /** createHull creates a custom outline whose shape fills, as a deck does. */
  const createHull = async (client: Synnax): Promise<string> =>
    (
      await client.schematics.symbols.create({
        name: `Filled hull ${id.create()}`,
        data: {
          drawing: {
            type: "svg",
            markup:
              '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 50">' +
              '<rect x="2" y="2" width="96" height="46" rx="8" fill="#444444" ' +
              'stroke="#888888"/></svg>',
          },
        },
      })
    ).key;

  /** middleOf returns the red, green, and blue on screen at the middle of el. */
  const middleOf = async (el: Element): Promise<number[]> => {
    const shot = await page.screenshot({ element: el, save: false });
    const blob = await (await fetch(`data:image/png;base64,${shot}`)).blob();
    const image = await createImageBitmap(blob);
    const canvas = new OffscreenCanvas(image.width, image.height);
    const ctx = canvas.getContext("2d");
    if (ctx == null) throw new Error("no 2D canvas context");
    ctx.drawImage(image, 0, 0);
    const { data } = ctx.getImageData(
      Math.floor(image.width / 2),
      Math.floor(image.height / 2),
      1,
      1,
    );
    return [...data].slice(0, 3);
  };

  // The wall is drawn once wallOf finds it, and its node shows once the diagram
  // measures it. One screenshot can take longer than a waitFor, so take only one.
  const expectLevel = async (wall: SVGSVGElement): Promise<void> => {
    const node = wall.closest(".react-flow__node");
    if (node == null) throw new Error("no node");
    await vi.waitFor(() => expect(getComputedStyle(node).visibility).toBe("visible"));
    const got = await middleOf(wall);
    for (const [i, c] of got.entries())
      expect(Math.abs(c - LEVEL[i]), got.join(",")).toBeLessThan(4);
  };

  const CABINET = createWall(
    { type: "builtin", name: "outline_cabinet" },
    "enclosure",
    {
      width: 240,
      height: 160,
    },
  );

  it("should show the level of a tank inside a cabinet", async () => {
    const { container } = await renderFaced(CABINET, Theming.SYNNAX_LIGHT);
    await expectLevel(await wallOf(container));
  });

  it("should show the level of a tank inside a filled custom outline", async () => {
    const client = createTestClient();
    const wall = createWall(
      { type: "custom", key: await createHull(client) },
      "sealed",
      {
        width: 240,
        height: 120,
      },
    );
    const { container } = await renderFaced(wall, Theming.SYNNAX_LIGHT, client);
    await expectLevel(await wallOf(container));
  });

  it.each(THEMES)(
    "should draw the ground and mounting plate of a cabinet on the lower canvas in %s",
    async (_, theme) => {
      const { container, recorder } = await renderFaced(CABINET, theme);
      await wallOf(container);
      const fills = (): string[] =>
        recorder.lower2d.calls
          .filter((c) => c.op === "set:fillStyle")
          .map((c) => c.args[0] as string);
      const want = ["var(--pluto-gray-l0)", "var(--pluto-gray-l2)"].map((v) =>
        color.hex(resolve(v, "fill")),
      );
      // The recording loop draws only when asked, as the loop draws a frame.
      await vi.waitFor(() => {
        recorder.renderLast(diagram.Diagram.TYPE);
        expect(fills()).toEqual(expect.arrayContaining(want));
      });
      // The face covers the cabinet where it sits in the diagram.
      const drawn = box.bound(
        recorder.lower2d.calls
          .filter((c) => c.op === "moveTo" || c.op === "lineTo")
          .map((c) => xy.construct(c.args[0] as number, c.args[1] as number)),
      );
      const { width, height } = CABINET.dimensions;
      expect(Math.abs(box.left(drawn) - AT.x)).toBeLessThan(4);
      expect(Math.abs(box.top(drawn) - AT.y)).toBeLessThan(4);
      expect(Math.abs(box.right(drawn) - AT.x - width)).toBeLessThan(4);
      expect(Math.abs(box.bottom(drawn) - AT.y - height)).toBeLessThan(4);
    },
  );

  it("should leave out of the face each shape that a custom outline does not draw", async () => {
    const client = createTestClient();
    const { key } = await client.schematics.symbols.create({
      name: `Clipped hull ${id.create()}`,
      data: {
        drawing: {
          type: "svg",
          markup:
            '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 50">' +
            '<defs><clipPath id="page"><rect width="100" height="50" ' +
            'fill="#ffffff"/></clipPath></defs>' +
            '<g clip-path="url(#page)">' +
            '<rect x="2" y="2" width="96" height="46" rx="8" fill="#444444" ' +
            'stroke="#888888"/>' +
            '<rect x="10" y="10" width="20" height="20" fill="#ff0000" ' +
            'style="display: none"/></g></svg>',
        },
      },
    });
    const wall = createWall({ type: "custom", key }, "sealed", {
      width: 240,
      height: 120,
    });
    const { container, recorder } = await renderFaced(
      wall,
      Theming.SYNNAX_LIGHT,
      client,
    );
    await wallOf(container);
    const fills = (): string[] => {
      recorder.lower2d.calls.length = 0;
      recorder.renderLast(diagram.Diagram.TYPE);
      return recorder.lower2d.calls
        .filter((c) => c.op === "set:fillStyle")
        .map((c) => c.args[0] as string);
    };
    const hull = color.hex(color.construct("#444444"));
    let seen: string[] = [];
    await vi.waitFor(() => {
      seen = fills();
      expect(seen).toContain(hull);
    });
    // The clip path's white and the hidden red never reach the canvas.
    expect(seen).toEqual([hull]);
  });

  it("should read a custom outline's face again once a look's named color loads", async () => {
    const client = createTestClient();
    const palette = await client.groups.create({
      scope: "color",
      name: `Face palette ${id.create()}`,
    });
    const named = await client.colors.create({
      name: `Deck blue ${id.create()}`,
      light: "#3366cc",
      group: palette.key,
    });
    const { key } = await client.schematics.symbols.create({
      name: `Named hull ${id.create()}`,
      data: {
        drawing: {
          type: "svg",
          markup:
            '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 50">' +
            '<rect class="hull" x="2" y="2" width="96" height="46" rx="8" ' +
            'fill="#444444" stroke="#888888"/></svg>',
        },
        parts: [{ key: "hull", name: "Hull", selectors: [".hull"] }],
        looks: [
          {
            key: "hull",
            part: "hull",
            fill: { type: "color", value: { type: "named", key: named.key } },
          },
        ],
      },
    });
    const wall = createWall({ type: "custom", key }, "sealed", {
      width: 240,
      height: 120,
    });
    const { container, recorder } = await renderFaced(
      wall,
      Theming.SYNNAX_LIGHT,
      client,
    );
    await wallOf(container);
    // A look finds its color in the list of all colors, which the Core can answer late.
    await client.colors.watch({}).retrieve();
    const blue = color.hex(color.construct("#3366cc"));
    await vi.waitFor(() => {
      recorder.lower2d.calls.length = 0;
      recorder.renderLast(diagram.Diagram.TYPE);
      expect(
        recorder.lower2d.calls
          .filter((c) => c.op === "set:fillStyle")
          .map((c) => c.args[0] as string),
      ).toEqual([blue]);
    });
  });

  it("should build the face of a cabinet without reading its drawing", async () => {
    const read = vi.spyOn(SVGGeometryElement.prototype, "getPointAtLength");
    try {
      const { container, recorder } = await renderFaced(CABINET, Theming.SYNNAX_DARK);
      await wallOf(container);
      await vi.waitFor(() =>
        expect(box.width(faceBounds(recorder))).toBeGreaterThan(0),
      );
      expect(read).not.toHaveBeenCalled();
    } finally {
      read.mockRestore();
    }
  });

  it("should keep in the wall the fill of a shape in a color the face cannot read", async () => {
    const client = createTestClient();
    const { key } = await client.schematics.symbols.create({
      name: `Wide gamut hull ${id.create()}`,
      data: {
        drawing: {
          type: "svg",
          markup:
            '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 50">' +
            '<rect class="hull" x="2" y="2" width="96" height="46" rx="8" ' +
            'fill="#444444" stroke="#888888"/>' +
            '<rect class="deck" x="20" y="20" width="60" height="10" ' +
            'fill="oklch(0.6 0.1 80)"/></svg>',
        },
      },
    });
    const wall = createWall({ type: "custom", key }, "sealed", {
      width: 240,
      height: 120,
    });
    const { container, recorder } = await renderFaced(
      wall,
      Theming.SYNNAX_LIGHT,
      client,
    );
    const svg = await wallOf(container);
    const hull = color.hex(color.construct("#444444"));
    await vi.waitFor(() => {
      recorder.lower2d.calls.length = 0;
      recorder.renderLast(diagram.Diagram.TYPE);
      expect(
        recorder.lower2d.calls
          .filter((c) => c.op === "set:fillStyle")
          .map((c) => c.args[0] as string),
      ).toEqual([hull]);
    });
    const deck = svg.querySelector(".deck");
    if (deck == null) throw new Error("no deck");
    expect(getComputedStyle(deck).fill).not.toBe("none");
  });

  it("should stretch a custom outline's face on a resize without reading it again", async () => {
    const client = createTestClient();
    const key = await createHull(client);
    const wall = createWall({ type: "custom", key }, "sealed", {
      width: 240,
      height: 120,
    });
    const read = vi.spyOn(SVGGeometryElement.prototype, "getPointAtLength");
    try {
      const { container, recorder, resize } = await renderFaced(
        wall,
        Theming.SYNNAX_LIGHT,
        client,
      );
      await wallOf(container);
      await vi.waitFor(() =>
        expect(box.right(faceBounds(recorder))).toBeGreaterThan(AT.x + 200),
      );
      expect(read).toHaveBeenCalled();
      read.mockClear();
      const wider = { ...wall, dimensions: { width: 400, height: 200 } };
      await resize(wider);
      await vi.waitFor(() => {
        const drawn = faceBounds(recorder);
        expect(box.right(drawn)).toBeGreaterThan(AT.x + 380);
        expect(box.bottom(drawn)).toBeGreaterThan(AT.y + 180);
      });
      expect(read).not.toHaveBeenCalled();
    } finally {
      read.mockRestore();
    }
  });
});

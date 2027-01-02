// Copyright 2027 Synnax Labs, Inc.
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
import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { box, type dimensions, type location, xy } from "@synnaxlabs/x";
import {
  type Node as RFNode,
  type NodeTypes,
  ReactFlow,
  ReactFlowProvider,
} from "@xyflow/react";
import { type ReactElement, useState } from "react";
import { describe, expect, it, vi } from "vitest";
import { page } from "vitest/browser";

import { Aether } from "@/aether";
import { aether } from "@/aether/aether";
import { CSS } from "@/css";
import { Edge } from "@/schematic/edge";
import { Flow } from "@/schematic/flow";
import { Keepout } from "@/schematic/keepout";
import { Node } from "@/schematic/node";
import { srgb } from "@/schematic/testutil";
import { createSynnaxWrapper } from "@/testutil";
import { bandStrip } from "@/vis/bandStrip/aether";
import { gauge } from "@/vis/gauge/aether";
import { level } from "@/vis/level/aether";
import { readout } from "@/vis/readout/aether";
import { stalenessTest } from "@/vis/staleness/aether/testutil";

const AT = { x: 100, y: 100 };
const SIZE = { width: 125, height: 200 };
const TUBE = { width: 10 };
const NOOP = (): void => {};
const SynnaxWrapper = createSynnaxWrapper({ client: null });

type Input = Omit<Node.Input<"tank">, "variant">;

interface RenderOptions {
  /** held names the handles that a pipe holds. */
  held?: string[];
  keepouts?: Keepout.Store;
  selected?: boolean;
  onConfigChange?: (config: Partial<schematic.TankNodeConfig>) => void;
}

interface Rendered {
  container: Element;
  /** set changes what the tank stands on. */
  set: (supports?: schematic.VesselSupports) => void;
}

/** rectOf returns the box of the element that the selector picks, from the top left
 * of the diagram. */
const rectOf = (container: Element, selector: string): DOMRect => {
  const el = container.querySelector(selector);
  const flow = container.querySelector(".react-flow");
  if (el == null || flow == null) throw new Error(`no ${selector}`);
  const { x, y, width, height } = el.getBoundingClientRect();
  const origin = flow.getBoundingClientRect();
  return new DOMRect(x - origin.x, y - origin.y, width, height);
};

const renderTank = async (
  input: Input,
  { held = [], keepouts, selected = false, onConfigChange = NOOP }: RenderOptions = {},
): Promise<Rendered> => {
  let set!: Rendered["set"];
  const Host = (): ReactElement => {
    const [supports, setSupports] = useState(input.supports);
    set = setSupports;
    const nodeTypes: NodeTypes = {
      tank: ({ id }) => {
        const Tank = Node.REGISTRY.tank.Node;
        const config = Node.createConfig({
          variant: "tank",
          dimensions: SIZE,
          ...input,
          supports,
        });
        return (
          <Tank
            nodeKey={id}
            selected={selected}
            config={config}
            name="Tank"
            onNameChange={() => {}}
            onConfigChange={onConfigChange}
          />
        );
      },
    };
    const nodes: RFNode[] = [
      { id: "tank", type: "tank", position: AT, data: {}, selected },
    ];
    const occupied = Node.Handle.occupiedOf(
      held.map((handle) => ({
        key: handle,
        source: { node: "tank", param: handle },
        target: { node: "x", param: "1" },
        tube: TUBE,
      })),
    );
    return (
      <Keepout.Context value={keepouts ?? null}>
        <Node.Handle.OccupiedProvider value={occupied}>
          <ReactFlow
            className={CSS.B("schematic")}
            nodes={nodes}
            nodeTypes={nodeTypes}
            defaultViewport={{ x: 0, y: 0, zoom: 1 }}
          />
        </Node.Handle.OccupiedProvider>
      </Keepout.Context>
    );
  };
  const { container } = await renderThemed(
    <SynnaxWrapper>
      <div style={{ width: 800, height: 800 }}>
        <Haul.Provider>
          <ReactFlowProvider>
            <Host />
          </ReactFlowProvider>
        </Haul.Provider>
      </div>
    </SynnaxWrapper>,
  );
  const node = container.querySelector(".react-flow__node");
  if (node == null) throw new Error("no node");
  await vi.waitFor(() => expect(getComputedStyle(node).visibility).toBe("visible"));
  return { container, set };
};

/** pixel returns the red, green, and blue on screen at p, in pixels from the top left
 * of el. */
const pixel = async (el: Element, p: xy.XY): Promise<number[]> => {
  const shot = await page.screenshot({ element: el, save: false });
  const blob = await (await fetch(`data:image/png;base64,${shot}`)).blob();
  const image = await createImageBitmap(blob);
  const canvas = new OffscreenCanvas(image.width, image.height);
  const ctx = canvas.getContext("2d");
  if (ctx == null) throw new Error("no 2D canvas context");
  ctx.drawImage(image, 0, 0);
  const ratio = image.width / el.getBoundingClientRect().width;
  const { data } = ctx.getImageData(
    Math.floor(p.x * ratio),
    Math.floor(p.y * ratio),
    1,
    1,
  );
  return [...data].slice(0, 3);
};

/** rgbOf returns the red, green, and blue of a color the browser computed. */
const rgbOf = (css: string): number[] =>
  [...css.matchAll(/[\d.]+/g)].slice(0, 3).map(([v]) => Number(v));

/** fillOf returns the red, green, and blue of a fill that the tank resolves. */
const fillOf = (container: Element, fill: string): number[] => {
  const tank = container.querySelector(`.${CSS.B("tank")}`);
  if (tank == null) throw new Error("no tank");
  const probe = document.createElement("div");
  probe.style.fill = fill;
  tank.appendChild(probe);
  const rgb = rgbOf(getComputedStyle(probe).fill);
  probe.remove();
  return rgb;
};

const expectNear = (got: number[], want: number[]): void => {
  for (const [i, c] of got.entries())
    expect(Math.abs(c - want[i]), got.join(",")).toBeLessThan(4);
};

/** crosses reports whether any run of a line passes through the inside of a box. */
const crosses = (points: xy.XY[], b: box.Box): boolean =>
  points.slice(1).some((q, i) => {
    const p = points[i];
    const [left, right] = [Math.min(p.x, q.x), Math.max(p.x, q.x)];
    const [top, bottom] = [Math.min(p.y, q.y), Math.max(p.y, q.y)];
    return (
      right > box.left(b) &&
      left < box.right(b) &&
      bottom > box.top(b) &&
      top < box.bottom(b)
    );
  });

describe("Tank supports", () => {
  it("should grow the node's box down by its legs and keep its top left", async () => {
    const plain = await renderTank({ heads: "dished" });
    const bare = rectOf(plain.container, ".react-flow__node");
    const bareTank = rectOf(plain.container, `.${CSS.B("tank")}`);
    const legs = await renderTank({ heads: "dished", supports: "legs" });
    const grown = rectOf(legs.container, ".react-flow__node");
    const tank = rectOf(legs.container, `.${CSS.B("tank")}`);
    expect(tank).toMatchObject({
      x: bareTank.x,
      y: bareTank.y,
      width: SIZE.width,
      height: SIZE.height,
    });
    expect(grown.x).toBe(bare.x);
    expect(grown.y).toBe(bare.y);
    expect(grown.width).toBe(bare.width);
    expect(grown.height - bare.height).toBeCloseTo(18);
  });

  it.each([["legs"], ["skirt"], ["lugs"], [undefined]] as const)(
    "should keep its handles on the tank when it stands on %s",
    async (supports) => {
      const { container } = await renderTank({ supports, heads: "dished" });
      const tank = rectOf(container, `.${CSS.B("tank")}`);
      const center = (handle: string): xy.XY => {
        const r = rectOf(container, `.${CSS.BE("handle", handle)}`);
        return { x: r.x + r.width / 2, y: r.y + r.height / 2 };
      };
      expect(center("4").y).toBeCloseTo(tank.bottom - 1, 0);
      expect(center("7").y).toBeCloseTo(tank.top + SIZE.height / 2, 0);
      expect(center("1").y).toBeCloseTo(tank.top + 1, 0);
    },
  );

  it.each([
    ["legs", "vertical", 18],
    ["skirt", "vertical", 18],
    ["legs", "sphere", 18],
    ["saddles", "horizontal", 16],
  ] as const)(
    "should stand %s on a %s tank on the floor",
    async (supports, shape, floor) => {
      const { container } = await renderTank({ supports, shape, heads: "dished" });
      const tank = rectOf(container, `.${CSS.B("tank")}`);
      const stand = rectOf(container, `.${CSS.BE("tank", "stand")}`);
      expect(stand.bottom).toBeCloseTo(tank.bottom + floor, 0);
      expect(stand.left).toBeGreaterThan(tank.left - 10);
      expect(stand.right).toBeLessThan(tank.right + 10);
    },
  );

  it("should hang lugs beside a tank, above its middle", async () => {
    const { container } = await renderTank({ supports: "lugs", heads: "dished" });
    const tank = rectOf(container, `.${CSS.B("tank")}`);
    const node = rectOf(container, ".react-flow__node");
    const stand = rectOf(container, `.${CSS.BE("tank", "stand")}`);
    expect(stand.left).toBeCloseTo(tank.left - 14, 0);
    expect(stand.right).toBeCloseTo(tank.right + 14, 0);
    expect(stand.bottom).toBeLessThan(tank.top + SIZE.height / 2 - 10);
    expect(node.bottom - tank.bottom).toBeLessThan(2);
  });

  it("should hold its supports in its node", async () => {
    const { container } = await renderTank({ supports: "legs", heads: "dished" });
    const stand = container.querySelector(`.${CSS.BE("tank", "stand")}`);
    expect(stand?.closest(".react-flow__node")).not.toBeNull();
  });

  it.each([
    ["under its legs", "bottom", "legs"],
    ["under a tank with none", "bottom", undefined],
  ] as const)("should sit a bottom label %s", async (_, side, supports) => {
    const { container } = await renderTank({
      supports,
      heads: "dished",
      label: { text: "TK-101" },
      places: { items: [{ item: "label", side }] },
    });
    const label = rectOf(container, `.${CSS.BE("symbol", "label")}`);
    const node = rectOf(container, ".react-flow__node");
    expect(label.top).toBeGreaterThan(node.bottom);
  });

  it.each([["left"], ["right"]] as const)(
    "should center a %s label on a tank on legs, not on its legs",
    async (side) => {
      const { container } = await renderTank({
        supports: "legs",
        heads: "dished",
        label: { text: "TK-101" },
        places: { items: [{ item: "label", side }] },
      });
      const label = rectOf(container, `.${CSS.BE("symbol", "label")}`);
      const tank = rectOf(container, `.${CSS.B("tank")}`);
      const off = label.y + label.height / 2 - (tank.y + tank.height / 2);
      expect(Math.abs(off)).toBeLessThan(1.5);
    },
  );

  it.each([
    ["no pipe leaves the bottom", [], 0.75],
    ["a pipe leaves the right of the bottom", ["6"], 0.25],
    ["pipes leave the left and right of the bottom", ["5", "6"], 0.5],
    ["pipes leave the whole bottom", ["4", "5", "6"], null],
  ])("should open the skirt's door where %s", async (_, held, at) => {
    const { container } = await renderTank(
      { supports: "skirt", heads: "dished" },
      { held },
    );
    const tank = rectOf(container, `.${CSS.B("tank")}`);
    const door = container.querySelector(`.${CSS.BEM("tank", "steel", "door")}`);
    if (at == null) {
      expect(door).toBeNull();
      return;
    }
    if (door == null) throw new Error("no door");
    const { left, width } = door.getBoundingClientRect();
    expect(left + width / 2 - tank.left).toBeCloseTo(at * SIZE.width, 0);
  });

  it("should tint the inside of a tank with no fill color in its wall color", async () => {
    const { container } = await renderTank({ heads: "dished" });
    const tank = container.querySelector(`.${CSS.B("tank")}`);
    if (tank == null) throw new Error("no tank");
    const probe = document.createElement("div");
    probe.style.color = `color-mix(in srgb, var(--pluto-symbol-display) ${
      Flow.TINT.rest * 100
    }%, var(--pluto-gray-l0))`;
    tank.appendChild(probe);
    const tint = srgb(getComputedStyle(probe).color).slice(0, 3);
    probe.remove();
    expectNear(await pixel(tank, { x: SIZE.width / 2, y: SIZE.height / 2 }), tint);
  });

  it("should draw nothing of its skirt inside the tank", async () => {
    // A clear fill turns off the tint, so the flow's background shows inside.
    const { container } = await renderTank({
      supports: "skirt",
      heads: "dished",
      fillColor: { type: "fixed", value: "#00000000" },
    });
    const flow = container.querySelector<HTMLElement>(".react-flow");
    const tank = container.querySelector(`.${CSS.B("tank")}`);
    if (flow == null || tank == null) throw new Error("no tank");
    flow.style.background = "rgb(0, 128, 255)";
    // Inside the bottom head, where the skirt runs behind the tank.
    expectNear(
      await pixel(tank, { x: SIZE.width / 2, y: SIZE.height - 12 }),
      [0, 128, 255],
    );
  });

  it("should let a pipe that leaves the bottom pass in front of its skirt", async () => {
    const { container } = await renderTank(
      { supports: "skirt", heads: "dished" },
      { held: ["4"] },
    );
    const node = container.querySelector(".react-flow__node");
    if (node == null) throw new Error("no node");
    const steel = fillOf(container, "var(--pluto-gray-l4)");
    const flow = container.querySelector<HTMLElement>(".react-flow");
    if (flow == null) throw new Error("no flow");
    flow.style.background = "rgb(0, 128, 255)";
    const below = SIZE.height + 9;
    // The pipe's band runs under the center of the tank, and the skirt shows beside it.
    expectNear(await pixel(node, { x: SIZE.width / 2, y: below }), [0, 128, 255]);
    expectNear(await pixel(node, { x: SIZE.width / 2 + 9, y: below }), steel);
  });

  /** resized drags a resize control of a selected tank, the bottom edge unless control
   * names another, down by px, and right by px for a control on the right. It returns
   * the dimensions the tank stores. */
  const resized = async (
    input: Input,
    by = 20,
    control = "bottom",
  ): Promise<unknown> => {
    const onConfigChange = vi.fn();
    const { container } = await renderTank(input, { selected: true, onConfigChange });
    const el = container.querySelector<HTMLElement>(
      `.react-flow__resize-control.${control}`,
    );
    if (el == null) throw new Error("no resize control");
    const { x, y, width, height } = el.getBoundingClientRect();
    const across = control.includes("right") ? 1 : 0;
    const drag = (type: string, dy: number): void => {
      const target = type === "mousedown" ? el : window;
      target.dispatchEvent(
        new MouseEvent(type, {
          bubbles: true,
          view: window,
          button: 0,
          clientX: x + width / 2 + across * dy,
          clientY: y + height / 2 + dy,
        }),
      );
    };
    drag("mousedown", 0);
    drag("mousemove", by / 2);
    drag("mousemove", by);
    drag("mouseup", by);
    await vi.waitFor(() => expect(onConfigChange).toHaveBeenCalled());
    return onConfigChange.mock.lastCall?.[0];
  };

  it("should resize the tank on its legs as it resizes a tank with none", async () => {
    const bare = await resized({ heads: "dished" });
    expect(bare).toMatchObject({ dimensions: { height: expect.any(Number) } });
    expect(await resized({ heads: "dished", supports: "legs" })).toEqual(bare);
  });

  it.each([
    ["a sphere on legs", { shape: "sphere", dimensions: { width: 125, height: 125 } }],
    ["a tank on legs", {}],
    [
      "a lying tank on saddles",
      { shape: "horizontal", dimensions: { width: 200, height: 125 } },
    ],
  ] as const)(
    "should keep the aspect of %s when a corner is dragged",
    async (_, input) => {
      const { width, height } = "dimensions" in input ? input.dimensions : SIZE;
      const supports =
        "shape" in input && input.shape === "horizontal" ? "saddles" : "legs";
      const { dimensions: stored } = (await resized(
        { heads: "dished", supports, ...input },
        60,
        "bottom.right",
      )) as { dimensions: dimensions.Dimensions };
      expect(stored.width).toBeGreaterThan(width);
      expect(stored.height / stored.width).toBeCloseTo(height / width, 2);
    },
  );

  it("should stop a wide, flat tank at its least height when a corner is dragged", async () => {
    const stored = await resized(
      { heads: "dished", dimensions: { width: 300, height: 20 } },
      -400,
      "bottom.right",
    );
    expect(stored).toMatchObject({ dimensions: { height: 10 } });
  });

  it("should stop a tank on its legs at the height it stops a tank with none", async () => {
    const bare = await resized({ heads: "dished" }, -400);
    expect(bare).toMatchObject({ dimensions: { height: expect.any(Number) } });
    expect(await resized({ heads: "dished", supports: "legs" }, -400)).toEqual(bare);
  });

  describe("keepouts", () => {
    const lines = (keepouts: Keepout.Part[]): Map<string, Edge.Lines.Line> => {
      const end = (node: string, y: number, orientation: location.Outer) => ({
        node,
        handle: { position: { x: 80, y }, orientation },
      });
      const body = (key: string, at: xy.XY, size = { width: 40, height: 40 }) => ({
        key,
        box: box.construct(at, size),
        routing: "around" as const,
        keepouts: [],
      });
      const bodies = [
        body("a", { x: 60, y: -40 }),
        body("b", { x: 60, y: 400 }),
        { ...body("tank", AT, SIZE), keepouts },
      ];
      return new Map(
        Edge.Lines.layout({
          bodies: new Map(bodies.map((b) => [b.key, b])),
          pipes: [
            {
              key: "ab",
              source: end("a", 0, "bottom"),
              target: end("b", 400, "top"),
              draw: "tube",
              bends: [],
              segments: [],
              strokeWidth: 2,
              width: Edge.Lines.tubeWidth(2),
            },
          ],
          cache: Edge.Route.createCache(),
        }).lines.map((l) => [l.key, l]),
      );
    };

    /** reported returns the boxes a tank reports beside its name for lines to keep
     * clear of, placed on the diagram, once it reports count of them. */
    const reported = async (
      store: Keepout.Store,
      count: number,
    ): Promise<Keepout.Part[]> => {
      // The name is the first box, above the tank.
      await vi.waitFor(() => expect(store.get().get("tank")?.length).toBe(count + 1));
      const [, ...parts] = store.get().get("tank") ?? [];
      return parts.map((k) => ({ box: box.translate(k.box, AT), drawing: k.drawing }));
    };

    it("should route a line around the lugs of a tank", async () => {
      const store = Keepout.createStore();
      await renderTank({ supports: "lugs", heads: "dished" }, { keepouts: store });
      const lugs = await reported(store, 2);
      // A line just clear of the tank's side runs straight when the tank has no lugs.
      expect(
        lines([])
          .get("ab")
          ?.points.every((p) => p.x === 80),
      ).toBe(true);
      const { points } = lines(lugs).get("ab")!;
      expect(points.some((p) => p.x < 80)).toBe(true);
      for (const lug of lugs) expect(crosses(points, lug.box)).toBe(false);
    });

    it("should report the supports again when they change", async () => {
      const store = Keepout.createStore();
      const { set } = await renderTank({ heads: "dished" }, { keepouts: store });
      await reported(store, 0);
      set("lugs");
      const lugs = await reported(store, 2);
      // The lug on the left reaches 14 px past the tank's side.
      expect(box.left(lugs[0].box)).toBeLessThan(AT.x - 12);
      set(undefined);
      await reported(store, 0);
    });
  });
});

describe("Tank readout", () => {
  const LIMITS: Input["redline"] = {
    bands: [
      { key: "ok", threshold: 0, color: [48, 164, 108, 255], normal: true },
      { key: "high", threshold: 80, color: [229, 72, 77, 255] },
    ],
  };
  const READING = `.${CSS.BE("readout", "reading")}`;
  const UNITS = `.${CSS.BE("readout", "units")}`;
  const STRIP = `.${CSS.BE("readout", "strip")}`;

  // renderReadout draws a tank that shows its readout, with a stand-in for the worker.
  // It returns where the worker draws the number and its strip.
  const renderReadout = async (input: Input) => {
    const boxes: Record<"readout" | "strip", box.Box> = {
      readout: box.ZERO,
      strip: box.ZERO,
    };
    const registry = {
      ...stalenessTest.createRegistry(level.Level.TYPE, level.Level.z),
      ...stalenessTest.createRegistry(gauge.Gauge.TYPE, gauge.Gauge.z),
      ...stalenessTest.createRegistry(readout.Numeric.TYPE, readout.Numeric.z, (s) => {
        boxes.readout = s.box;
      }),
      ...stalenessTest.createRegistry(
        bandStrip.BandStrip.TYPE,
        bandStrip.BandStrip.z,
        (s) => {
          boxes.strip = s.box;
        },
      ),
    };
    const [workerSide, mainSide] = aether.createMockPair();
    aether.render({ worker: workerSide, registry });
    const change: {
      name: (name: string) => void;
      config: (config: Input) => void;
    } = { name: NOOP, config: NOOP };
    const Tank = Node.REGISTRY.tank.Node;
    const Host = (): ReactElement => {
      const [name, setName] = useState("TK-1");
      const [config, setConfig] = useState(input);
      change.name = setName;
      change.config = (next) => setConfig((prev) => ({ ...prev, ...next }));
      return (
        <div
          className="react-flow__node"
          style={{ position: "absolute", left: 0, top: 0 }}
        >
          <Tank
            nodeKey="tank"
            selected={false}
            config={Node.createConfig({
              variant: "tank",
              channel: 7,
              units: "psi",
              dimensions: SIZE,
              readoutVisible: true,
              ...config,
            })}
            name={name}
            onNameChange={NOOP}
            onConfigChange={NOOP}
          />
        </div>
      );
    };
    const { container } = await renderThemed(
      <Aether.Provider worker={mainSide}>
        <div className={CSS.B("schematic")} style={{ width: 400, height: 400 }}>
          <div className="react-flow">
            <Haul.Provider>
              <ReactFlowProvider>
                <Host />
              </ReactFlowProvider>
            </Haul.Provider>
          </div>
        </div>
      </Aether.Provider>,
    );
    return { container, boxes, change };
  };

  const expectLevel = async (
    container: Element,
    boxes: Record<"readout" | "strip", box.Box>,
  ): Promise<void> =>
    await vi.waitFor(() => {
      const reading = rectOf(container, READING);
      const units = rectOf(container, UNITS);
      const strip = rectOf(container, STRIP);
      expect(box.top(boxes.readout)).toBeCloseTo(reading.top, 1);
      expect(box.height(boxes.readout)).toBeCloseTo(reading.height, 1);
      expect(box.center(boxes.readout).y).toBeCloseTo(units.top + units.height / 2, 1);
      expect(box.bottom(boxes.strip)).toBeCloseTo(strip.bottom, 1);
    });

  it("should draw level with its units over a strip", async () => {
    const { container, boxes } = await renderReadout({ redline: LIMITS });
    await expectLevel(container, boxes);
  });

  it("should stay level with its units when it gets its first limits", async () => {
    const { container, boxes, change } = await renderReadout({});
    await vi.waitFor(() => expect(box.areaIsZero(boxes.readout)).toBe(false));
    change.config({ redline: LIMITS });
    await expectLevel(container, boxes);
  });

  it("should follow its box when a name over it grows", async () => {
    const { container, boxes, change } = await renderReadout({
      redline: LIMITS,
      places: {
        items: [{ item: "label", side: "center", nudge: xy.ZERO }],
        sides: [],
      },
    });
    await expectLevel(container, boxes);
    const { top } = rectOf(container, READING);
    change.name("Liquid oxygen tank on the north side of the stand");
    await vi.waitFor(() =>
      expect(rectOf(container, READING).top).toBeGreaterThan(top + 4),
    );
    await expectLevel(container, boxes);
  });

  it("should follow its box when the scale leaves its side", async () => {
    const { container, boxes, change } = await renderReadout({
      scaleVisible: true,
      scaleSide: "right",
      places: {
        items: [{ item: "readout", side: "right", nudge: xy.ZERO }],
        sides: [],
      },
    });
    const expectInBox = async (): Promise<void> =>
      await vi.waitFor(() =>
        expect(box.left(boxes.readout)).toBeCloseTo(rectOf(container, READING).left, 1),
      );
    await expectInBox();
    const { left } = rectOf(container, READING);
    change.config({ scaleSide: "left" });
    await vi.waitFor(() =>
      expect(rectOf(container, READING).left).toBeLessThan(left - 4),
    );
    await expectInBox();
  });

  it("should follow its box when a name over it wraps beside the tank", async () => {
    const { container, boxes, change } = await renderReadout({
      redline: LIMITS,
      label: { maxInlineSize: 60 },
      places: {
        items: [
          { item: "label", side: "right", nudge: xy.ZERO },
          { item: "readout", side: "right", nudge: xy.ZERO },
        ],
        sides: [{ side: "right", direction: "y" }],
      },
    });
    // The name is at its full width, so more of it grows only its height. The slot is
    // as tall as the tank, so it does not resize.
    change.name("Liquid oxygen tank");
    await expectLevel(container, boxes);
    const { top } = rectOf(container, READING);
    change.name("Liquid oxygen tank on the north side");
    await vi.waitFor(() =>
      expect(rectOf(container, READING).top).toBeGreaterThan(top + 4),
    );
    await expectLevel(container, boxes);
  });
});

describe("Tank preview", () => {
  /** TOLERANCE is how far, in pixels, a drawing may sit from where a spec wants it. */
  const TOLERANCE = 1;

  const CASES: Array<[string, Input]> = [
    ...(["vertical", "horizontal", "sphere"] as const).flatMap((shape) =>
      (["flat", "dished", "round", "cone"] as const).map((heads): [string, Input] => [
        `a ${shape} tank with ${heads} heads`,
        { shape, heads },
      ]),
    ),
    ...(
      [
        ["vertical", "legs"],
        ["vertical", "skirt"],
        ["vertical", "lugs"],
        ["horizontal", "saddles"],
        ["sphere", "legs"],
        ["sphere", "skirt"],
      ] as const
    ).map(([shape, supports]): [string, Input] => [
      `a ${shape} tank on ${supports}`,
      { shape, supports },
    ]),
    [
      "a tank with a blind nozzle",
      { nozzles: { n: { edge: "left", at: 0.5, blind: true } } },
    ],
  ];

  /** drawingOf returns the box on the screen that every path of the drawing fills. */
  const drawingOf = (root: Element): DOMRect => {
    // A mask is not drawn, and the stand's mask reaches far past the tank.
    const rects = [...root.querySelectorAll("path")]
      .filter((p) => p.closest("defs") == null)
      .map((p) => p.getBoundingClientRect())
      .filter((r) => r.width > 0 || r.height > 0);
    if (rects.length === 0) throw new Error("no drawing");
    const left = Math.min(...rects.map((r) => r.left));
    const top = Math.min(...rects.map((r) => r.top));
    const right = Math.max(...rects.map((r) => r.right));
    const bottom = Math.max(...rects.map((r) => r.bottom));
    return new DOMRect(left, top, right - left, bottom - top);
  };

  const center = (r: DOMRect): xy.XY => ({
    x: r.left + r.width / 2,
    y: r.top + r.height / 2,
  });

  describe.each([
    [
      "a thumbnail",
      `.${CSS.B("symbol-thumbnail")}`,
      (config: Node.ConfigOf<"tank">) => <Node.Thumbnail config={config} />,
    ],
    [
      "its own box",
      `.${CSS.B("tank")}`,
      (config: Node.ConfigOf<"tank">) => (
        <div style={{ display: "flex", padding: 40 }}>
          <Node.REGISTRY.tank.Preview {...config} scale={1} />
        </div>
      ),
    ],
  ])("in %s", (_, selector, host) => {
    it.each(CASES)("should draw %s whole at the center", async (_, input) => {
      const config = Node.createConfig({ variant: "tank", ...input });
      const { container } = await renderThemed(
        <SynnaxWrapper>{host(config)}</SynnaxWrapper>,
      );
      const root = container.querySelector(selector);
      if (root == null) throw new Error(`no ${selector}`);
      await vi.waitFor(() => {
        const b = root.getBoundingClientRect();
        const drawing = drawingOf(root);
        expect(drawing.left).toBeGreaterThanOrEqual(b.left - TOLERANCE);
        expect(drawing.right).toBeLessThanOrEqual(b.right + TOLERANCE);
        expect(drawing.top).toBeGreaterThanOrEqual(b.top - TOLERANCE);
        expect(drawing.bottom).toBeLessThanOrEqual(b.bottom + TOLERANCE);
        expect(xy.distance(center(drawing), center(b))).toBeLessThan(TOLERANCE);
      });
    });
  });
});

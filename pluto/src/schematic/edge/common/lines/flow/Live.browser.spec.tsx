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
import { color, DataType, id, TimeSpan } from "@synnaxlabs/x";
import { ReactFlow } from "@xyflow/react";
import { describe, expect, it, vi } from "vitest";
import { page } from "vitest/browser";
import { render } from "vitest-browser-react";

import { Edge } from "@/schematic/edge";
import { Flow } from "@/schematic/flow";
import { center } from "@/schematic/node/symboltest";
import { createChannelTelem } from "@/schematic/node/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { symbolNode } from "@/vis/symbolNode/aether";

const edge = (variant: string, key = "line") =>
  schematic.edgeZ.parse({
    key,
    source: { node: "a", param: "1" },
    target: { node: "b", param: "2" },
    config: {
      variant,
      states: [
        {
          key: variant === "data" ? "messages" : "rate",
          source: { type: "channel", key: 42 },
        },
      ],
    },
  });

const line = (e: schematic.Edge, x = 0): Edge.Lines.Line => {
  const { draw, renderedWidth } = Edge.resolveSpec(e.config.variant);
  return {
    key: e.key,
    variant: e.config.variant,
    tubular: Edge.tubular(draw),
    color: e.config.strokeColor,
    width: renderedWidth(2),
    strokeWidth: 2,
    points: [
      { x, y: 10 },
      { x: x + 180, y: 10 },
    ],
    bridges: [],
    gaps: [],
    labels: [],
  };
};
const drawOf = (variant: string) => Edge.resolveSpec(variant).draw;

const draw = async (
  edges: schematic.Edge[],
  lines = edges.map((e) => line(e)),
  client: Synnax | null = null,
) => {
  const { sources, factory } = createChannelTelem({ 42: 100, 43: 1, 44: 2 });
  const Wrapper = await createAsyncSynnaxWrapper({
    client,
    additionalRegistry: symbolNode.REGISTRY,
    telemFactories: [factory],
  });
  const drawing = (lines: Edge.Lines.Line[]) => (
    <Wrapper>
      <div style={{ width: 600, height: 400 }}>
        <ReactFlow>
          <svg>
            <Edge.Lines.Drawing lines={lines} edges={edges} drawOf={drawOf} />
          </svg>
        </ReactFlow>
      </div>
    </Wrapper>
  );
  const { container, rerender } = await render(drawing(lines));
  const update = (next: Edge.Lines.Line[]) => rerender(drawing(next));
  const marks = container.querySelector<SVGGElement>('[id$="-flow"]')!;
  return { container, marks, sources, update };
};
describe("Live lines", () => {
  it("should follow contents and rate changes from independent channels and stop on missing data", async () => {
    const pipe = edge("pipe");
    pipe.config.states.push(
      schematic.stateBindingZ.parse({
        key: "contents",
        source: { type: "channel", key: 43 },
      }),
    );
    const { marks, sources, container } = await draw([pipe]);
    const tint = container.querySelector('[id$="-tints"]')!;
    // The line moves, so each tint takes its moving value once its fade ends.
    const moving = (contents: number) => String(Flow.lineTint(contents, true));
    await vi.waitFor(() => expect(tint.getAttribute("opacity")).toBe(moving(1)));
    expect(marks.getAttribute("stroke-width")).toBe("7");
    const phase = () => marks.getAttribute("stroke-dashoffset");
    const before = phase();
    await vi.waitFor(() => expect(phase()).not.toBe(before));
    sources.get(43)!.setValue(3);
    await vi.waitFor(() => expect(tint.getAttribute("opacity")).toBe(moving(3)));
    sources.get(43)!.setValue(0);
    await vi.waitFor(() => expect(marks.getAttribute("visibility")).toBe("hidden"));
    sources.get(43)!.setValue(2);
    await vi.waitFor(() => expect(tint.getAttribute("opacity")).toBe(moving(2)));
    sources.get(42)!.setValue(NaN);
    await vi.waitFor(() => expect(tint.getAttribute("opacity")).toBe("0"));
    expect(marks.getAttribute("visibility")).toBe("hidden");
  });

  describe("lost data", () => {
    const PICKED = "#3b82f6";
    const picked = (variant: string): schematic.Edge => {
      const e = edge(variant);
      e.config.strokeColor = { type: "fixed", value: color.construct(PICKED) };
      return e;
    };
    const inks = (container: Element) =>
      new Set(
        [...container.querySelectorAll("defs > g[color]")].map((g) =>
          color.hex(g.getAttribute("color")!),
        ),
      );
    const keepsColor = (container: Element) =>
      expect(inks(container)).toEqual(new Set([color.hex(PICKED)]));

    it.each(["pipe", "power"])(
      "should keep the color of a %s with no data, under an unknown badge",
      async (variant) => {
        const { container, sources } = await draw([picked(variant)]);
        const screen = page.elementLocator(container);
        expect(screen.getByRole("img", { name: "Unknown" }).query()).toBeNull();
        sources.get(42)!.setValue(NaN);
        await expect
          .element(screen.getByRole("img", { name: "Unknown" }))
          .toBeInTheDocument();
        keepsColor(container);
        sources.get(42)!.setValue(100);
        await expect
          .element(screen.getByRole("img", { name: "Unknown" }))
          .not.toBeInTheDocument();
      },
    );

    it("should keep the color of a line at a rate of zero, with no badge", async () => {
      const { container, marks, sources } = await draw([picked("power")]);
      sources.get(42)!.setValue(0);
      await vi.waitFor(() => expect(marks.getAttribute("opacity")).toBe("0"), {
        timeout: 3000,
      });
      keepsColor(container);
      expect(container.querySelector(".pluto-lines__lost-data")).toBeNull();
    });

    it("should keep the color of an empty capillary, with no badge", async () => {
      const capillary = picked("capillary");
      capillary.config.states = [
        schematic.stateBindingZ.parse({
          key: "contents",
          source: { type: "channel", key: 43 },
        }),
      ];
      const { container, marks, sources } = await draw([capillary]);
      sources.get(43)!.setValue(0);
      await vi.waitFor(() => expect(marks.getAttribute("visibility")).toBe("hidden"));
      keepsColor(container);
      expect(container.querySelector(".pluto-lines__lost-data")).toBeNull();
    });

    it("should keep the color of a stale line, under a stale badge", async () => {
      const stale = picked("pipe");
      stale.config.stalenessTimeout = TimeSpan.milliseconds(50).nanoseconds;
      const { container, sources } = await draw([stale]);
      // A reading ages from its first sample.
      sources.get(42)!.setValue(50);
      await expect
        .element(page.elementLocator(container).getByRole("img", { name: "Stale" }))
        .toBeInTheDocument();
      keepsColor(container);
    });

    it("should keep the color of a line whose channel was deleted, and say so", async () => {
      const client = createTestClient();
      const { key } = await client.channels.create({
        name: `line_${id.create()}`,
        dataType: DataType.FLOAT64,
        virtual: true,
      });
      await client.channels.delete(key);
      const gone = picked("pipe");
      gone.config.states = [
        schematic.stateBindingZ.parse({
          key: "rate",
          source: { type: "channel", key },
        }),
      ];
      const { container } = await draw([gone], [line(gone)], client);
      const screen = page.elementLocator(container);
      await expect.element(screen.getByText("Deleted channel")).toBeInTheDocument();
      expect(screen.getByRole("img", { name: "Unknown" }).query()).toBeNull();
      keepsColor(container);
    });

    it("should center its badge halfway along the line", async () => {
      const bent = picked("pipe");
      const ln = line(bent);
      ln.points = [
        { x: 0, y: 10 },
        { x: 100, y: 10 },
        { x: 100, y: 210 },
      ];
      const { container, marks, sources } = await draw([bent], [ln]);
      sources.get(42)!.setValue(NaN);
      const badge = await vi.waitUntil(() =>
        container.querySelector(".pluto-lines__lost-data"),
      );
      const { left, top } = marks.ownerSVGElement!.getBoundingClientRect();
      const { x, y } = center(badge);
      expect(x - left).toBeCloseTo(100, 0);
      expect(y - top).toBeCloseTo(60, 0);
    });
  });

  it.each([false, true])(
    "should gate pipe motion on State with Rate bound = %s",
    async (bound) => {
      const pipe = edge("pipe");
      if (!bound) pipe.config.states = [];
      pipe.config.states.push(
        schematic.stateBindingZ.parse({
          key: "active",
          source: { type: "channel", key: 43 },
        }),
      );
      const { marks, sources, container } = await draw([pipe]);
      const phase = () => marks.getAttribute("stroke-dashoffset");
      const before = phase();
      await vi.waitFor(() => expect(phase()).not.toBe(before));
      sources.get(43)!.setValue(0);
      await vi.waitFor(() => expect(marks.getAttribute("opacity")).toBe("0"), {
        timeout: 3000,
      });
      expect(container.querySelector('[id$="-tints"]')?.getAttribute("opacity")).toBe(
        String(Flow.TINT.rest),
      );
      sources.get(43)!.setValue(1);
      await vi.waitFor(() =>
        expect(Number(marks.getAttribute("opacity"))).toBeGreaterThan(0),
      );
      sources.get(43)!.setValue(NaN);
      await vi.waitFor(() => expect(marks.getAttribute("visibility")).toBe("hidden"));
    },
  );
  it.each([0, NaN])(
    "should stay still if State turned off while Contents was %s",
    async (contents) => {
      const pipe = edge("pipe");
      pipe.config.states.push(
        schematic.stateBindingZ.parse({
          key: "active",
          source: { type: "channel", key: 43 },
        }),
        schematic.stateBindingZ.parse({
          key: "contents",
          source: { type: "channel", key: 44 },
        }),
      );
      const { marks, sources } = await draw([pipe]);
      await vi.waitFor(() => expect(marks.getAttribute("opacity")).toBe("1"));
      sources.get(44)!.setValue(contents);
      await vi.waitFor(() => expect(marks.getAttribute("visibility")).toBe("hidden"));
      sources.get(43)!.setValue(0);
      sources.get(44)!.setValue(2);
      await vi.waitFor(() => expect(marks.hasAttribute("visibility")).toBe(false));
      expect(marks.getAttribute("opacity")).toBe("0");
    },
  );
  it("should carry a band across the join of two pipes, in either drawing order", async () => {
    const a = edge("pipe", "left");
    const b = edge("pipe", "right");
    const { container } = await draw([b, a], [line(b, 180), line(a)]);
    const phase = (key: string) =>
      Number(
        container
          .querySelector(`[id$="-line-${key}-flow"]`)
          ?.getAttribute("stroke-dashoffset"),
      );
    await vi.waitFor(() => expect(phase("right") - phase("left")).toBeCloseTo(180));
  });
  it("should keep overlapping bridge cuts open", async () => {
    const e = edge("pipe");
    const ln = line(e);
    for (const x of [45, 48])
      ln.bridges.push({ at: { x, y: 10 }, direction: { x: 0, y: 1 }, under: 8 });
    const single = { ...ln, bridges: ln.bridges.slice(0, 1) };
    const { container, marks, update } = await draw([e], [single]);
    const current = () => container.querySelector('[id$="-flow"]');
    await update([ln]);
    expect(current() === marks).toBe(true);
    expect(container.querySelectorAll('clipPath[id*="-gaps-"]')).toHaveLength(2);
    const group = marks.parentElement!;
    const svg = marks.ownerSVGElement!;
    const probe = document.createElementNS(svg.namespaceURI, "rect");
    probe.setAttribute("width", "100");
    probe.setAttribute("height", "30");
    group.append(probe);
    const { left, top } = svg.getBoundingClientRect();
    const visible = (x: number) =>
      document.elementsFromPoint(left + x, top + 10).includes(probe);
    expect([visible(30), visible(41), visible(46), visible(52), visible(60)]).toEqual([
      true,
      false,
      false,
      false,
      true,
    ]);
    probe.remove();
    await update([single]);
    expect(current() === marks).toBe(true);
  });
  it("should keep a line static when only its nominal rate is set", async () => {
    const e = edge("pipe");
    e.config.states = [
      schematic.stateBindingZ.parse({ key: "rate", bounds: { lower: 0, upper: 12 } }),
    ];
    const { marks } = await draw([e]);
    expect(marks).toBeNull();
  });
  it.each([0, 100])(
    "should honor nominal %i with State on and an empty Rate picker",
    async (upper) => {
      const pipe = edge("pipe");
      pipe.config.states = [
        schematic.stateBindingZ.parse({
          key: "active",
          source: { type: "local", value: 1 },
        }),
        schematic.stateBindingZ.parse({
          key: "rate",
          source: { type: "channel" },
          bounds: { lower: -1, upper },
        }),
      ];
      const { marks } = await draw([pipe]);
      expect(marks.getAttribute("opacity")).toBe(upper === 0 ? "0" : "1");
    },
  );
  it.each([
    "power",
    "electric",
    "data",
    "connection",
    "vacuum",
    "hose",
    "hydraulic",
    "pneumatic",
    "jacketed",
  ])("should draw live %s marks on the same path across a bridge", async (variant) => {
    const e = edge(variant);
    const ln = line(e);
    ln.bridges.push({ at: { x: 50, y: 10 }, direction: { x: 0, y: 1 }, under: 8 });
    const { marks, container } = await draw([e], [ln]);
    await vi.waitFor(() =>
      expect(Number(marks.getAttribute("opacity"))).toBeGreaterThan(0),
    );
    expect(container.querySelectorAll('use[href$="-flow"]')).toHaveLength(1);
    if (variant === "vacuum") {
      expect(container.querySelector('[id$="-tints"]')).toBeNull();
      await vi.waitFor(() =>
        expect(marks.firstElementChild?.getAttribute("d")).toContain("L"),
      );
    } else if (variant === "data")
      await vi.waitFor(() =>
        expect(
          marks.firstElementChild?.getAttribute("stroke-dasharray")?.split(" ").length,
        ).toBeGreaterThan(2),
      );
    else expect(marks.hasAttribute("stroke-dashoffset")).toBe(true);
  });
});

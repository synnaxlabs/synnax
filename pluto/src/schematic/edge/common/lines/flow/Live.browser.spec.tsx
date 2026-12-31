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

import {
  access,
  channel,
  framer,
  schematic,
  type Synnax,
  user,
} from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
  recordResponses,
} from "@synnaxlabs/client/testutil";
import { renderThemed, withMotionAsync } from "@synnaxlabs/lyra/styletest";
import { color, DataType, id, TimeSpan } from "@synnaxlabs/x";
import { ReactFlow } from "@xyflow/react";
import type { ReactElement } from "react";
import { beforeAll, describe, expect, it, vi } from "vitest";
import { page } from "vitest/browser";
import { render } from "vitest-browser-react";

import { CSS } from "@/css";
import { Edge } from "@/schematic/edge";
import { Flow } from "@/schematic/flow";
import { TelemTest } from "@/telem/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { Problem } from "@/vis/problem";
import { symbolNode } from "@/vis/symbolNode/aether";

const client = createTestClient();

/** The channels that the lines read. Each draws with its value in VALUES at first. */
const keys = { rate: 0, boolean: 0, uint8: 0, contents: 0 };

const VALUES = { rate: 100, boolean: 1, uint8: 1, contents: 1 };

const createChannel = async (dataType: DataType): Promise<channel.Key> => {
  const { key } = await client.channels.create({
    name: `line_${id.create()}`,
    dataType,
    virtual: true,
  });
  return key;
};

beforeAll(async () => {
  keys.rate = await createChannel(DataType.FLOAT64);
  keys.boolean = await createChannel(DataType.BOOLEAN);
  keys.uint8 = await createChannel(DataType.UINT8);
  keys.contents = await createChannel(DataType.UINT8);
});

/** @returns a binding of the state to the channel. */
const bound = (
  state: string,
  key: channel.Key,
  bounds?: { lower: number; upper: number },
): schematic.StateBinding =>
  schematic.stateBindingZ.parse({
    key: state,
    source: { type: "channel", key },
    bounds,
  });

const edge = (variant: string, key = "line") =>
  schematic.edgeZ.parse({
    key,
    source: { node: "a", param: "1" },
    target: { node: "b", param: "2" },
    config: {
      variant,
      states: [bound(variant === "data" ? "messages" : "flow", keys.rate)],
    },
  });

const line = (e: schematic.Edge, x = 0, length = 180): Edge.Lines.Line => {
  const { draw } = Edge.resolveSpec(e.config.variant);
  return {
    key: e.key,
    draw,
    color: e.config.strokeColor,
    width: Edge.Lines.widthOf(draw, 2),
    strokeWidth: 2,
    points: [
      { x, y: 10 },
      { x: x + length, y: 10 },
    ],
    bridges: [],
    gaps: [],
    labels: [],
  };
};

/** Shows what each line reports, as the indicator of its pipe does. */
const Reported = (): ReactElement[] =>
  [...Problem.useReports()].map(([key, report]) => (
    <div key={key} data-testid={`${key} report`}>
      <Problem.Badges {...Problem.badgesOf(report)} />
    </div>
  ));

const draw = async (
  edges: schematic.Edge[],
  lines = edges.map((e) => line(e)),
  synnax: Synnax | null = client,
) => {
  const { sources, factory } = TelemTest.createChannels({
    [keys.rate]: VALUES.rate,
    [keys.boolean]: VALUES.boolean,
    [keys.uint8]: VALUES.uint8,
    [keys.contents]: VALUES.contents,
  });
  const Wrapper = await createAsyncSynnaxWrapper({
    client: synnax,
    additionalRegistry: symbolNode.REGISTRY,
    telemFactories: [factory],
  });
  const drawing = (lines: Edge.Lines.Line[]) => (
    <Wrapper>
      <Problem.Provider visible editable={false}>
        <div style={{ width: 600, height: 400 }}>
          <ReactFlow>
            <svg>
              <Edge.Lines.Drawing lines={lines} edges={edges} />
            </svg>
          </ReactFlow>
        </div>
        <Reported />
      </Problem.Provider>
    </Wrapper>
  );
  const { container, rerender } = await render(drawing(lines));
  const update = (next: Edge.Lines.Line[]) => rerender(drawing(next));
  const marks = container.querySelector<SVGGElement>('[id$="-flow"]')!;
  const set = (name: keyof typeof keys, value: number) =>
    sources.get(keys[name])!.setValue(value);
  return { container, marks, set, update };
};

describe("Live lines", () => {
  it("should ease each ink of a faded line once, and none while editing", async () => {
    const live = edge("pipe", "live");
    const plain = schematic.edgeZ.parse({
      key: "plain",
      source: { node: "a", param: "1" },
      target: { node: "b", param: "2" },
      config: { variant: "pipe" },
    });
    const lines = [
      line(live),
      {
        ...line(plain, 200),
        labels: [
          {
            text: "LOX",
            at: { x: 290, y: 10 },
            angle: 0,
            look: { size: 12, weight: 400 },
            along: 0.5,
            below: false,
            index: -1,
            group: "plain",
            copies: 1,
          },
        ],
      },
    ];
    const Wrapper = await createAsyncSynnaxWrapper({
      client,
      additionalRegistry: symbolNode.REGISTRY,
      telemFactories: [TelemTest.createChannels({ [keys.rate]: VALUES.rate }).factory],
    });
    const view = (faded: boolean, editable: boolean) => (
      <Wrapper>
        <div className={CSS.cls(CSS.B("schematic"), CSS.editable(editable))}>
          <ReactFlow>
            <svg className={CSS.B("lines")}>
              <Edge.Lines.Drawing
                lines={lines}
                edges={[live, plain]}
                faded={faded ? new Set(["live", "plain"]) : undefined}
              />
            </svg>
          </ReactFlow>
        </div>
      </Wrapper>
    );
    const { container, rerender } = await renderThemed(view(false, false));
    const svg = container.querySelector(".pluto-lines")!;
    const easing = () =>
      [...svg.querySelectorAll("*")].filter((el) => el.getAnimations().length > 0);
    // An ease can end before a slow computer looks at it, so this keeps each one.
    const eased: Element[] = [];
    svg.addEventListener("transitionrun", ({ target }) => {
      if (target instanceof Element) eased.push(target);
    });
    await withMotionAsync(async () => {
      // An ease starts from a style that the browser resolved, which this read forces.
      expect(easing().length).toBe(0);
      await rerender(view(true, false));
      await vi.waitFor(() => {
        expect(easing().length).toBe(0);
        expect(eased.some((el) => el.matches("g[color]"))).toBe(true);
        expect(eased.some((el) => el.matches("path[stroke]"))).toBe(true);
        expect(eased.some((el) => el.matches("text"))).toBe(true);
      });
      // WebKit runs the ease of a child after the ease of the ink that it inherits.
      eased.forEach((el) =>
        expect(eased.some((other) => other !== el && other.contains(el))).toBe(false),
      );
      eased.length = 0;
      await rerender(view(true, true));
      await rerender(view(false, true));
      expect(easing().length).toBe(0);
      expect(eased).toHaveLength(0);
    });
  });

  it("should follow contents and flow changes from independent channels and stop on missing data", async () => {
    const pipe = edge("pipe");
    pipe.config.states.push(bound("contents", keys.contents));
    const { marks, set, container } = await draw([pipe]);
    const tint = container.querySelector('[id$="-tints"]')!;
    // The line moves, so each tint takes its moving value once its fade ends.
    const moving = (contents: number) => String(Flow.lineTint(contents, true));
    await vi.waitFor(() => expect(tint.getAttribute("opacity")).toBe(moving(1)));
    expect(marks.getAttribute("stroke-width")).toBe("7");
    const phase = () => marks.firstElementChild?.getAttribute("stroke-dashoffset");
    const before = phase();
    await vi.waitFor(() => expect(phase()).not.toBe(before));
    set("contents", 3);
    await vi.waitFor(() => expect(tint.getAttribute("opacity")).toBe(moving(3)));
    set("contents", 0);
    await vi.waitFor(() => expect(marks.getAttribute("visibility")).toBe("hidden"));
    set("contents", 2);
    await vi.waitFor(() => expect(tint.getAttribute("opacity")).toBe(moving(2)));
    set("rate", NaN);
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
      "should keep the color of a %s with no data, and report it",
      async (variant) => {
        const { container, set } = await draw([picked(variant)]);
        const screen = page.elementLocator(container);
        await expect
          .element(screen.getByRole("img", { name: "Unknown" }))
          .not.toBeInTheDocument();
        set("rate", NaN);
        await expect
          .element(screen.getByRole("img", { name: "Unknown" }))
          .toBeInTheDocument();
        keepsColor(container);
        set("rate", 100);
        await expect
          .element(screen.getByRole("img", { name: "Unknown" }))
          .not.toBeInTheDocument();
      },
    );

    it("should keep the color of a line at a rate of zero, and report nothing", async () => {
      const { container, marks, set } = await draw([picked("power")]);
      const unknown = page
        .elementLocator(container)
        .getByRole("img", { name: "Unknown" });
      set("rate", NaN);
      await expect.element(unknown).toBeInTheDocument();
      set("rate", 0);
      await expect.element(unknown).not.toBeInTheDocument();
      await vi.waitFor(() => expect(marks.getAttribute("opacity")).toBe("0"), {
        timeout: 3000,
      });
      keepsColor(container);
    });

    it("should keep the color of an empty capillary, and report nothing", async () => {
      const capillary = picked("capillary");
      capillary.config.states = [bound("contents", keys.contents)];
      const { container, marks, set } = await draw([capillary], undefined, null);
      const unknown = page
        .elementLocator(container)
        .getByRole("img", { name: "Unknown" });
      set("contents", NaN);
      await expect.element(unknown).toBeInTheDocument();
      set("contents", 0);
      await expect.element(unknown).not.toBeInTheDocument();
      await vi.waitFor(() => expect(marks.getAttribute("visibility")).toBe("hidden"));
      keepsColor(container);
    });

    it("should keep the color of a stale line, and report it", async () => {
      const stale = picked("pipe");
      stale.config.stalenessTimeout = TimeSpan.milliseconds(50).nanoseconds;
      const { container, set } = await draw([stale]);
      // A reading ages from its first sample.
      set("rate", 50);
      await expect
        .element(page.elementLocator(container).getByRole("img", { name: "Stale" }))
        .toBeInTheDocument();
      keepsColor(container);
    });

    it("should keep the color of a line whose channel was deleted, and report it", async () => {
      const key = await createChannel(DataType.FLOAT64);
      await client.channels.delete(key);
      const gone = picked("pipe");
      gone.config.states = [bound("flow", key)];
      const { container } = await draw([gone]);
      const screen = page.elementLocator(container);
      await expect
        .element(screen.getByRole("img", { name: "Deleted channel" }))
        .toBeInTheDocument();
      expect(screen.getByRole("img", { name: "Unknown" }).query()).toBeNull();
      keepsColor(container);
    });

    it("should show no flow until it knows the channel's type, and report it", async () => {
      const { container, marks } = await draw([picked("pipe")], undefined, null);
      await expect
        .element(page.elementLocator(container).getByRole("img", { name: "Unknown" }))
        .toBeInTheDocument();
      expect(marks.getAttribute("visibility")).toBe("hidden");
      expect(container.querySelector('[id$="-tints"]')?.getAttribute("opacity")).toBe(
        "0",
      );
      keepsColor(container);
    });

    it("should report a channel whose type the user cannot read", async () => {
      const viewer = await createTestClientWithPolicy(client, {
        name: id.create(),
        objects: [
          channel.resourceID(keys.contents),
          framer.TYPE_RESOURCE_ID,
          user.TYPE_RESOURCE_ID,
          access.role.TYPE_RESOURCE_ID,
          access.policy.TYPE_RESOURCE_ID,
        ],
        actions: ["retrieve"],
      });
      const reads = recordResponses(viewer, "/channel/retrieve");
      const { container, marks } = await draw([picked("pipe")], undefined, viewer);
      await vi.waitFor(() => expect(reads.length).toBeGreaterThan(0));
      await expect(Promise.all(reads)).rejects.toThrow("access denied");
      await expect
        .element(page.elementLocator(container).getByRole("img", { name: "Unknown" }))
        .toBeInTheDocument();
      expect(marks.getAttribute("visibility")).toBe("hidden");
      expect(
        page
          .elementLocator(container)
          .getByRole("img", { name: "Deleted channel" })
          .query(),
      ).toBeNull();
    });
  });

  describe("flow", () => {
    const flowing = (binding: schematic.StateBinding): schematic.Edge => {
      const pipe = edge("pipe");
      pipe.config.states = [binding];
      return pipe;
    };
    const opacity = (marks: Element) => Number(marks.getAttribute("opacity"));
    const moves = async (marks: Element) =>
      await vi.waitFor(() => expect(opacity(marks)).toBeGreaterThan(0.9), {
        timeout: 3000,
      });
    const stops = async (marks: Element) =>
      await vi.waitFor(() => expect(opacity(marks)).toBe(0), { timeout: 3000 });
    const visible = async (marks: Element) =>
      await vi.waitFor(() => expect(marks.hasAttribute("visibility")).toBe(false));

    it.each(["boolean", "uint8"] as const)(
      "should show a %s channel as on or off",
      async (type) => {
        const { marks, set, container } = await draw([
          flowing(bound("flow", keys[type])),
        ]);
        await moves(marks);
        set(type, 0);
        await stops(marks);
        expect(container.querySelector('[id$="-tints"]')?.getAttribute("opacity")).toBe(
          String(Flow.TINT.rest),
        );
        set(type, 1);
        await moves(marks);
        set(type, NaN);
        await vi.waitFor(() => expect(marks.getAttribute("visibility")).toBe("hidden"));
      },
    );

    it("should show a state channel on the messages of a data line", async () => {
      const data = edge("data");
      data.config.states = [bound("messages", keys.uint8)];
      // The marks hide once the last message is across, 1.4 s here. On a line that a
      // message crosses in under 1.2 s, they also hide between messages.
      const { marks, set } = await draw([data], [line(data, 0, 80)]);
      await moves(marks);
      set("uint8", 0);
      await stops(marks);
    });

    it("should keep a state channel off at a value that is not on", async () => {
      const { marks, set } = await draw([flowing(bound("flow", keys.uint8))]);
      await moves(marks);
      set("uint8", 50);
      await stops(marks);
    });

    it("should move a state channel at the nominal speed whatever its nominal rate", async () => {
      const { marks } = await draw([
        flowing(bound("flow", keys.uint8, { lower: -1, upper: 0 })),
      ]);
      await moves(marks);
    });

    it("should show any other channel as a rate", async () => {
      const { marks, set } = await draw([flowing(bound("flow", keys.rate))]);
      const dashes = () =>
        marks.firstElementChild?.getAttribute("stroke-dasharray")?.split(" ");
      await moves(marks);
      // A forward band starts with a zero dash, and a reversed band has none.
      expect(dashes()?.[0]).toBe("0");
      // One of a nominal 100 is too slow to show.
      set("rate", 1);
      await stops(marks);
      set("rate", -50);
      await moves(marks);
      expect(dashes()?.[0]).not.toBe("0");
    });

    it("should keep a rate still at a nominal rate of zero", async () => {
      const { marks } = await draw([
        flowing(bound("flow", keys.rate, { lower: -1, upper: 0 })),
      ]);
      await visible(marks);
      expect(opacity(marks)).toBe(0);
    });

    it.each([
      { value: 100, moving: true },
      { value: 0, moving: false },
    ])(
      "should show a local value of $value with no channel to read",
      async ({ value, moving }) => {
        const local = flowing(
          schematic.stateBindingZ.parse({
            key: "flow",
            source: { type: "local", value },
          }),
        );
        // It reads a channel of an unknown type, so it reports once its wait ends.
        const lost = edge("pipe", "lost");
        const { marks, container } = await draw([local, lost], undefined, null);
        await visible(marks);
        if (moving) await moves(marks);
        else expect(opacity(marks)).toBe(0);
        const screen = page.elementLocator(container);
        await expect.element(screen.getByTestId("lost report")).toBeInTheDocument();
        expect(screen.getByTestId("line report").query()).toBeNull();
      },
    );

    it.each([0, NaN])(
      "should stay still if its flow stopped while Contents was %s",
      async (contents) => {
        const pipe = flowing(bound("flow", keys.uint8));
        pipe.config.states.push(bound("contents", keys.contents));
        const { marks, set } = await draw([pipe]);
        await moves(marks);
        set("contents", contents);
        await vi.waitFor(() => expect(marks.getAttribute("visibility")).toBe("hidden"));
        set("uint8", 0);
        set("contents", 2);
        await visible(marks);
        expect(opacity(marks)).toBe(0);
      },
    );
  });

  it("should carry a band across the join of two pipes, in either drawing order", async () => {
    const a = edge("pipe", "left");
    const b = edge("pipe", "right");
    const { container } = await draw([b, a], [line(b, 180), line(a)]);
    const phase = (key: string) =>
      Number(
        container
          .querySelector(`[id$="-line-${key}-flow"] > path`)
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
    // When a clip has a clip of its own, WebKit is slow and cuts off the outer walls.
    expect(container.querySelector("clipPath[clip-path]")).toBeNull();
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
      schematic.stateBindingZ.parse({ key: "flow", bounds: { lower: 0, upper: 12 } }),
    ];
    const { marks } = await draw([e], undefined, null);
    expect(marks).toBeNull();
  });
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
    else expect(marks.firstElementChild?.hasAttribute("stroke-dashoffset")).toBe(true);
  });
});

// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, schematic, type Synnax } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
} from "@synnaxlabs/client/testutil";
import { renderThemed, withMotion } from "@synnaxlabs/lyra/styletest";
import { clickInPage, fillInPage, pressInPage } from "@synnaxlabs/lyra/testutil";
import { box, id } from "@synnaxlabs/x";
import { act } from "@testing-library/react";
import { type NodeProps, ReactFlow, ReactFlowProvider } from "@xyflow/react";
import { type FC, Profiler, type PropsWithChildren, type ReactElement } from "react";
import { afterEach, assert, describe, expect, it, vi } from "vitest";
import { page } from "vitest/browser";
import { cleanup, render } from "vitest-browser-react";
import type { z } from "zod";

import { Keepout } from "@/schematic/keepout";
import { Node } from "@/schematic/node";
import { queryButton } from "@/schematic/node/common/toggle/testutil";
import { Bind } from "@/schematic/node/symbol/bind";
import type { telem } from "@/telem/aether";
import { TelemTest } from "@/telem/testutil";
import { createAsyncSynnaxWrapper, createSynnaxWrapper } from "@/testutil";
import { Mode } from "@/vis/diagram/testutil";
import { readout } from "@/vis/readout/aether";
import { canvasTest } from "@/vis/render/testutil";
import { symbolNode } from "@/vis/symbolNode/aether";

// A node with a command channel mounts the control icon, and a valve with a state
// channel mounts its readout.
const REGISTRY = {
  ...symbolNode.REGISTRY,
  ...readout.REGISTRY,
};

const MARKUP =
  '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10">' +
  '<rect class="lamp" width="10" height="10" /></svg>';

// The lamp blinks while the active state reads 1.
const DATA: Partial<schematic.symbol.Spec> = {
  parts: [{ key: "lamp", name: "Lamp", selectors: [".lamp"] }],
  states: [
    {
      type: "enumeration",
      key: "active",
      name: "Active",
      match: { type: "exact" },
      default: 0,
    },
  ],
  looks: [
    {
      key: "blink",
      part: "lamp",
      blink: { period: 1e9 },
      when: { type: "equals", state: "active", values: [1] },
    },
  ],
};

type Config = Omit<z.input<typeof schematic.symbolNodeConfigZ>, "variant">;

const renderNode = async (
  Wrapper: FC<PropsWithChildren>,
  config: Config,
  onConfigChange = vi.fn(),
  name = "",
) =>
  await render(
    <Wrapper>
      <Node.Custom.MotionProvider>
        <ReactFlowProvider>
          <Mode>
            {/* The diagram's node holds each symbol, and a readout measures itself in
            it. */}
            <div className="react-flow__node" data-id="s1">
              <Node.REGISTRY.symbol.Node
                nodeKey="s1"
                selected={false}
                name={name}
                onNameChange={() => {}}
                onConfigChange={onConfigChange}
                config={schematic.symbolNodeConfigZ.parse({
                  variant: "symbol",
                  ...config,
                })}
              />
            </div>
          </Mode>
        </ReactFlowProvider>
      </Node.Custom.MotionProvider>
    </Wrapper>,
  );

const renderLamp = async (config: Pick<Config, "motionDisabled"> = {}) => {
  const client = createTestClient();
  const symbol = await client.schematics.symbols.create({
    name: `Lamp ${id.create()}`,
    data: { drawing: { type: "svg", markup: MARKUP }, ...DATA },
  });
  const Wrapper = await createAsyncSynnaxWrapper({
    client,
    additionalRegistry: REGISTRY,
    renderContext: canvasTest.record(),
  });
  const { container } = await renderNode(Wrapper, {
    spec: { type: "custom", key: symbol.key },
    states: [{ key: "active", source: { type: "local", value: 1 } }],
    ...config,
  });
  return await vi.waitUntil(() => container.querySelector(".lamp"));
};

const BuiltinWrapper = createSynnaxWrapper({
  client: null,
  additionalRegistry: symbolNode.REGISTRY,
});

// Probe shows the reading of channel 9. Updates arrive in order, so once it shows a new
// one, those sent before it have arrived too.
const Probe = (): ReactElement => {
  const { readings } = Bind.use({
    aetherKey: "probe",
    states: [{ key: "value", source: { type: "channel", key: 9 } }],
  });
  return <output>{String(readings.get("value")?.value)}</output>;
};

// The theme gives the colors that a drawing with no node color falls back to.
const renderBuiltin = async (
  name: string,
  selector: string,
  color?: string,
): Promise<SVGElement> => {
  const { container } = await renderThemed(
    <BuiltinWrapper>
      <ReactFlowProvider>
        <Node.REGISTRY.symbol.Node
          nodeKey="s1"
          selected={false}
          name=""
          onNameChange={vi.fn()}
          onConfigChange={vi.fn()}
          config={schematic.symbolNodeConfigZ.parse({
            variant: "symbol",
            spec: { type: "builtin", name },
            color: color == null ? undefined : { type: "fixed", value: color },
          })}
        />
      </ReactFlowProvider>
    </BuiltinWrapper>,
  );
  return await vi.waitUntil(() => container.querySelector<SVGElement>(selector));
};

// renderValve renders a valve whose active state has source, and returns its button.
const renderValve = async (
  factory: telem.Factory,
  source: schematic.StateBinding["source"],
): Promise<HTMLButtonElement> => {
  const Wrapper = createSynnaxWrapper({
    client: null,
    additionalRegistry: REGISTRY,
    renderContext: canvasTest.record(),
    telemFactories: [factory],
  });
  const { container } = await renderNode(Wrapper, {
    spec: { type: "builtin", name: "valve" },
    states: [{ key: "active", source }],
  });
  return await vi.waitUntil(() => queryButton(container));
};

// createAsk creates a symbol whose click asks for a value of state.
const createAsk = async (client: Synnax, state: schematic.symbol.State) =>
  await client.schematics.symbols.create({
    name: `Ask ${id.create()}`,
    data: {
      drawing: { type: "svg", markup: MARKUP },
      states: [state],
      commands: [{ key: "set", name: "Set", state: state.key, value: { type: "ask" } }],
      interactions: [{ type: "fire", key: "click", command: "set" }],
    },
  });

// renderAsk renders a node of symbol, whose state reads a local value of 0 unless
// binding names another source, and clicks it. It returns the spy on its config changes
// and its button.
const renderAsk = async (
  client: Synnax,
  symbol: schematic.symbol.Symbol,
  binding: Partial<schematic.StateBinding> = {},
) => {
  const Wrapper = await createAsyncSynnaxWrapper({
    client,
    additionalRegistry: REGISTRY,
    renderContext: canvasTest.record(),
    telemFactories: [TelemTest.createChannels().factory],
  });
  const onConfigChange = vi.fn();
  const { container } = await renderNode(
    Wrapper,
    {
      spec: { type: "custom", key: symbol.key },
      states: [
        {
          key: symbol.data.states[0].key,
          source: { type: "local", value: 0 },
          ...binding,
        },
      ],
    },
    onConfigChange,
  );
  const button = await vi.waitUntil(() => queryButton(container));
  await clickInPage(button);
  return { onConfigChange, button };
};

describe("Symbol node", () => {
  it("should move a part by the value of its bound state", async () => {
    const lamp = await renderLamp();
    // The lamp dims for the second half of each one second period.
    await vi.waitFor(() => expect(lamp.getAttribute("opacity")).toBe("0.2"), {
      timeout: 2000,
    });
  });

  it("should not move a part on a node with motion disabled", async () => {
    const lamp = await renderLamp({ motionDisabled: true });
    for (let i = 0; i < 3; i++) await new Promise(requestAnimationFrame);
    expect(lamp.getAttribute("opacity")).toBeNull();
  });

  it("should keep the stroke width of a custom drawing", async () => {
    const lamp = await renderLamp();
    expect(getComputedStyle(lamp).strokeWidth).toBe("1px");
  });

  it("should draw no fill on a shape that sets none", async () => {
    const lamp = await renderLamp();
    expect(getComputedStyle(lamp).fill).toBe("none");
  });

  it("should draw a copy of a built-in as wide as the built-in", async () => {
    const client = createTestClient();
    const data = Node.BUILTINS.get("ball_valve");
    assert(data != null);
    const copy = await client.schematics.symbols.create({
      name: `Ball (copy) ${id.create()}`,
      data,
    });
    const Wrapper = await createAsyncSynnaxWrapper({
      client,
      additionalRegistry: REGISTRY,
      renderContext: canvasTest.record(),
    });
    const widthOf = async (spec: Config["spec"]) => {
      const { container } = await renderNode(Wrapper, { spec });
      const body = await vi.waitUntil(() =>
        container.querySelector(".pluto-valve__body"),
      );
      return getComputedStyle(body).strokeWidth;
    };
    expect([
      await widthOf({ type: "custom", key: copy.key }),
      await widthOf({ type: "builtin", name: "ball_valve" }),
    ]).toEqual(["2px", "2px"]);
  });

  it("should draw an ISO cap at 0.6 of the size of other built-ins", async () => {
    const Wrapper = createSynnaxWrapper({ client: null, additionalRegistry: REGISTRY });
    const { container } = await renderNode(Wrapper, {
      spec: { type: "builtin", name: "iso_cap" },
    });
    const drawing = await vi.waitUntil(() =>
      container.querySelector(".pluto-symbol__drawing"),
    );
    const { width, height } = drawing.getBoundingClientRect();
    // The drawing is 36 by 48, and Primitive.SVG draws a built-in at 0.8 of its size.
    expect(width).toBeCloseTo(36 * 0.8 * 0.6, 1);
    expect(height).toBeCloseTo(48 * 0.8 * 0.6, 1);
  });

  it("should connect a switch at the middle of its left and right edges", async () => {
    const Wrapper = createSynnaxWrapper({ client: null, additionalRegistry: REGISTRY });
    const Switch = ({ id }: NodeProps) => (
      <Node.REGISTRY.symbol.Node
        nodeKey={id}
        selected={false}
        name=""
        onNameChange={vi.fn()}
        onConfigChange={vi.fn()}
        config={schematic.symbolNodeConfigZ.parse({
          variant: "symbol",
          spec: { type: "builtin", name: "switch" },
        })}
      />
    );
    const { container } = await render(
      <Wrapper>
        <ReactFlowProvider>
          <div style={{ width: 400, height: 400 }}>
            <ReactFlow
              nodes={[
                { id: "s1", type: "symbol", position: { x: 100, y: 100 }, data: {} },
              ]}
              nodeTypes={{ symbol: Switch }}
            />
          </div>
        </ReactFlowProvider>
      </Wrapper>,
    );
    const handlesOf = () =>
      [...container.querySelectorAll<HTMLElement>(".react-flow__handle")].map((h) => [
        h.dataset.handleid,
        h.style.left,
        h.style.top,
      ]);
    await expect.poll(handlesOf).toEqual([
      ["1", "0%", "50%"],
      ["2", "100%", "50%"],
    ]);
  });

  it("should ask which command to send while its state is unknown", async () => {
    const { sinks, factory } = TelemTest.createChannels();
    const button = await renderValve(factory, { type: "channel", key: 5, command: 7 });
    await expect.element(page.getByRole("img", { name: "Unknown" })).toBeVisible();
    await clickInPage(button);
    const open = page.getByRole("menuitem", { name: "Open" });
    await expect.element(page.getByRole("menuitem", { name: "Close" })).toBeVisible();
    // Other menus have a minimum width, and this one fits its text.
    expect(getComputedStyle(page.getByRole("dialog").element()).minWidth).toBe("0px");
    await clickInPage(open);
    await expect.poll(() => sinks.get(7)?.values).toEqual([1]);
    await expect.element(open).not.toBeInTheDocument();
  });

  describe("where the command menu opens", () => {
    const rect = (selector: string): box.Box => {
      const el = document.querySelector(selector);
      assert(el != null, `nothing matches ${selector}`);
      return box.construct(el);
    };

    // With waiting, a first press sends a command that the device does not answer yet.
    const openMenu = async (
      config: Partial<Config> = {},
      { zoom = 1, waiting = false, top = 200 } = {},
    ) => {
      const { factory } = TelemTest.createChannels(waiting ? { 5: 0, 7: 0 } : {});
      const Wrapper = createSynnaxWrapper({
        client: null,
        additionalRegistry: REGISTRY,
        renderContext: canvasTest.record(),
        telemFactories: [factory],
      });
      const { container } = await renderNode(
        ({ children }) => (
          <Wrapper>
            <div
              style={{
                position: "absolute",
                left: 200,
                top,
                transform: `scale(${zoom})`,
                transformOrigin: "0 0",
              }}
            >
              {children}
            </div>
          </Wrapper>
        ),
        {
          spec: { type: "builtin", name: "valve" },
          states: [{ key: "active", source: { type: "channel", key: 5, command: 7 } }],
          ...config,
        },
        undefined,
        "Fuel valve",
      );
      const button = await vi.waitUntil(() => queryButton(container));
      if (waiting) {
        await expect
          .element(page.getByRole("img", { name: "Unknown" }))
          .not.toBeInTheDocument();
        await clickInPage(button);
        await vi.waitUntil(() => button.querySelector(".pluto-command-light"));
      }
      await clickInPage(button);
      const menu = page.getByRole("dialog");
      await expect.element(menu).toBeVisible();
      // The frame places the menu after its first layout.
      await vi.waitUntil(() => (menu.element() as HTMLElement).style.left !== "");
      return {
        node: rect('[data-id="s1"]'),
        menu: box.construct(menu.element()),
        // The button is the box of the drawing, a little wider than its lines.
        body: box.construct(button),
        drawing: rect(".pluto-symbol__drawing"),
        readout: rect(".pluto-symbol__readout"),
        name: rect(".pluto-symbol__label"),
      };
    };

    it.each<[string, Partial<Config>]>([
      ["in its usual place", {}],
      ["above", { places: { items: [{ item: "readout", side: "top" }], sides: [] } }],
      ["beside", { places: { items: [{ item: "readout", side: "left" }], sides: [] } }],
      [
        "moved by a person",
        {
          places: {
            items: [{ item: "readout", side: "bottom", nudge: { x: 30, y: 25 } }],
            sides: [],
          },
        },
      ],
    ])("should keep clear of a readout %s and of the name", async (_, config) => {
      const { node, menu, readout, name } = await openMenu(config);
      // The readout is outside the box of the node, so that box cannot place the menu.
      expect(box.contains(node, readout)).toBe(false);
      expect(box.area(box.intersection(menu, readout))).toBe(0);
      expect(box.area(box.intersection(menu, name))).toBe(0);
    });

    it.each([0.5, 2])(
      "should open next to the symbol at a zoom of %s",
      async (zoom) => {
        const { menu, drawing, readout, name } = await openMenu({}, { zoom });
        const lowest = Math.max(...[drawing, readout, name].map((b) => box.bottom(b)));
        const gap = box.top(menu) - lowest;
        expect(gap).toBeGreaterThanOrEqual(0);
        // The space around the items of the symbol grows with the zoom.
        expect(gap).toBeLessThan(20 * zoom);
      },
    );

    it("should open above the name and the readout with no room below", async () => {
      const { menu, body, drawing, readout, name } = await openMenu(
        {},
        { top: window.innerHeight - 100 },
      );
      const highest = Math.min(...[drawing, readout, name].map((b) => box.top(b)));
      expect(box.bottom(menu)).toBeLessThanOrEqual(highest);
      expect(box.left(menu)).toBeCloseTo(box.left(body), 0);
    });

    it("should open in the same place while the symbol waits for its device", async () => {
      const usual = await openMenu();
      await cleanup();
      const waiting = await openMenu({}, { waiting: true });
      expect(document.querySelector(".pluto-command-light")).not.toBeNull();
      expect(box.area(box.intersection(waiting.menu, waiting.readout))).toBe(0);
      expect(box.topLeft(waiting.menu)).toEqual(box.topLeft(usual.menu));
    });
  });

  it("should take a click on a valve's drawing but not beside it in its box", async () => {
    const { factory } = TelemTest.createChannels();
    const button = await renderValve(factory, { type: "channel", key: 5, command: 7 });
    const svg = button.querySelector(".pluto-custom-drawing__frame > svg");
    expect(svg).toBeInstanceOf(SVGElement);
    const box = button.getBoundingClientRect();
    const drawn = svg!.getBoundingClientRect();
    // The valve on the default pipe draws inside its box, which keeps its old size.
    expect(drawn.left).toBeGreaterThan(box.left + 2);
    const beside = document.elementFromPoint(box.left + 1, box.top + 1);
    expect(button.contains(beside)).toBe(false);
    const on = document.elementFromPoint(
      drawn.left + drawn.width / 2,
      drawn.top + drawn.height / 2,
    );
    expect(button.contains(on)).toBe(true);
  });

  it("should not measure a symbol again for a new reading", async () => {
    const { sources, factory } = TelemTest.createChannels({ 5: 0 });
    const frame = vi.fn((read: () => void) => read());
    const store = Keepout.createStore(frame);
    const Wrapper = createSynnaxWrapper({
      client: null,
      additionalRegistry: REGISTRY,
      renderContext: canvasTest.record(),
      telemFactories: [factory],
    });
    const { container } = await renderNode(
      ({ children }) => (
        <Keepout.Context value={store}>
          <Wrapper>{children}</Wrapper>
        </Keepout.Context>
      ),
      {
        spec: { type: "builtin", name: "valve" },
        states: [{ key: "active", source: { type: "channel", key: 5 } }],
      },
    );
    await expect
      .element(page.getByRole("img", { name: "Unknown" }))
      .not.toBeInTheDocument();
    const drawing = () =>
      container.querySelector(".pluto-custom-drawing__frame > svg")?.innerHTML;
    const shut = drawing();
    const before = frame.mock.calls.length;
    expect(before).toBeGreaterThan(0);
    act(() => sources.get(5)?.setValue(1));
    await expect.poll(drawing).not.toBe(shut);
    expect(frame).toHaveBeenCalledTimes(before);
  });

  it("should open a valve with no state channel on its first click", async () => {
    const { sinks, factory } = TelemTest.createChannels();
    const button = await renderValve(factory, { type: "channel", command: 7 });
    await vi.waitUntil(() => sinks.has(7));
    await clickInPage(button);
    await expect.poll(() => sinks.get(7)?.values).toEqual([1]);
    expect(page.getByRole("menuitem").elements()).toHaveLength(0);
  });

  it("should ask which command to send while its command channel disagrees", async () => {
    const { sinks, factory } = TelemTest.createChannels({ 5: 0, 7: 1 });
    const button = await renderValve(factory, { type: "channel", key: 5, command: 7 });
    await expect
      .element(page.getByRole("img", { name: "Unknown" }))
      .not.toBeInTheDocument();
    await clickInPage(button);
    await clickInPage(page.getByRole("menuitem", { name: "Close" }));
    await expect.poll(() => sinks.get(7)?.values).toEqual([0]);
  });

  it("should ask on a second press before the first command comes back", async () => {
    const { sinks, sources, factory } = TelemTest.createChannels({ 5: 0 });
    const button = await renderValve(factory, { type: "channel", key: 5, command: 7 });
    const unknown = page.getByRole("img", { name: "Unknown" });
    await expect.element(unknown).not.toBeInTheDocument();
    const close = page.getByRole("menuitem", { name: "Close" });
    const fill = () => button.querySelector(".pluto-valve__body")?.getAttribute("fill");
    const shut = fill();
    await clickInPage(button);
    await expect.poll(() => sinks.get(7)?.values).toEqual([1]);
    expect(fill()).toBe(shut);
    await clickInPage(button);
    await expect.element(close).toBeVisible();
    expect(sinks.get(7)?.values).toEqual([1]);
    await clickInPage(close);
    await expect.poll(() => sinks.get(7)?.values).toEqual([1, 0]);
    // The device opens and shuts again, and the command channel reports both.
    for (const value of [1, 0])
      for (const channel of [7, 5]) sources.get(channel)?.setValue(value);
    await expect.element(close).not.toBeInTheDocument();
    await clickInPage(button);
    await expect.poll(() => sinks.get(7)?.values).toEqual([1, 0, 1]);
  });

  it("should render once for a press and not for an unchanged reading", async () => {
    const { sinks, sources, factory } = TelemTest.createChannels({ 5: 0, 7: 0, 9: 0 });
    const onRender = vi.fn();
    const Wrapper = createSynnaxWrapper({
      client: null,
      additionalRegistry: REGISTRY,
      renderContext: canvasTest.record(),
      telemFactories: [factory],
    });
    const { container } = await renderNode(
      ({ children }) => (
        <Wrapper>
          <Probe />
          <Profiler id="symbol" onRender={onRender}>
            {children}
          </Profiler>
        </Wrapper>
      ),
      {
        spec: { type: "builtin", name: "valve" },
        states: [{ key: "active", source: { type: "channel", key: 5, command: 7 } }],
      },
    );
    const button = await vi.waitUntil(() => queryButton(container));
    await expect
      .element(page.getByRole("img", { name: "Unknown" }))
      .not.toBeInTheDocument();
    const probe = page.getByRole("status");
    // settle waits until every update before it has reached React.
    const settle = async (value: number) => {
      act(() => sources.get(9)?.setValue(value));
      await expect.element(probe).toHaveTextContent(`${value}`);
    };
    // The first sample renders the symbol once, as its readout then has data.
    act(() => sources.get(5)?.setValue(0));
    await settle(1);
    const before = onRender.mock.calls.length;
    await clickInPage(button);
    await expect.poll(() => sinks.get(7)?.values).toEqual([1]);
    act(() => sources.get(5)?.setValue(0));
    await settle(2);
    expect(onRender).toHaveBeenCalledTimes(before + 1);
  });

  describe("light", () => {
    const LIGHT = ".pluto-command-light";

    // Presses a shut valve whose device does nothing, on a clock that stands still.
    const press = async () => {
      const { sources, factory } = TelemTest.createChannels({ 5: 0, 7: 0 });
      const button = await renderValve(factory, {
        type: "channel",
        key: 5,
        command: 7,
      });
      await expect
        .element(page.getByRole("img", { name: "Unknown" }))
        .not.toBeInTheDocument();
      const before = button.getBoundingClientRect();
      vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
      await act(async () => button.click());
      const advance = async (ms: number) =>
        await act(async () => {
          await vi.advanceTimersByTimeAsync(ms);
        });
      return {
        button,
        before,
        sources,
        advance,
        light: () => button.querySelector(LIGHT),
      };
    };

    afterEach(() => {
      vi.useRealTimers();
    });

    it("should go on without a gap for a second press, for 5 seconds more", async () => {
      const { button, advance, light } = await press();
      await advance(3000);
      const first = light();
      expect(first).not.toBeNull();
      await act(async () => button.click());
      const open = page
        .getByRole("menuitem", { name: "Open" })
        .element() as HTMLElement;
      await act(async () => open.click());
      await advance(4999);
      expect(light()).toBe(first);
      await advance(1);
      expect(light()).toBeNull();
      expect(page.getByRole("img", { name: "Not applied" }).elements()).toHaveLength(1);
    });

    it("should follow every arm of a valve, and change no size", async () => {
      const { button, before, advance, light } = await press();
      await advance(200);
      const arms = [...button.querySelectorAll(".pluto-valve__body")];
      const head = light()?.querySelector(".pluto--head");
      assert(arms.length === 2 && head != null);
      // A box holds half of the stroke, and the light is wider than the line.
      const extra = 1;
      const rects = arms.map((el) => el.getBoundingClientRect());
      const body = {
        left: Math.min(...rects.map(({ left }) => left)),
        top: Math.min(...rects.map(({ top }) => top)),
        right: Math.max(...rects.map(({ right }) => right)),
        bottom: Math.max(...rects.map(({ bottom }) => bottom)),
      };
      const round = head.getBoundingClientRect();
      for (const side of ["left", "top", "right", "bottom"] as const)
        expect(Math.abs(body[side] - round[side])).toBeLessThan(extra);
      expect(button.getBoundingClientRect()).toEqual(before);
    });

    it("should move only the dashes of its strokes", async () => {
      const { advance, light } = await press();
      await advance(200);
      const moved = withMotion(() =>
        (light()?.getAnimations({ subtree: true }) ?? []).map(({ effect }) => {
          assert(effect instanceof KeyframeEffect);
          const own = ["offset", "computedOffset", "easing", "composite"];
          const keys = effect.getKeyframes().flatMap((frame) => Object.keys(frame));
          return [...new Set(keys.filter((key) => !own.includes(key)))];
        }),
      );
      expect(moved).toEqual(Array.from({ length: 3 }, () => ["strokeDashoffset"]));
    });
  });

  it("should ask which command to send for a value that matches neither", async () => {
    const onConfigChange = vi.fn();
    const Wrapper = createSynnaxWrapper({
      client: null,
      additionalRegistry: REGISTRY,
      renderContext: canvasTest.record(),
    });
    const { container } = await renderNode(
      Wrapper,
      {
        spec: { type: "builtin", name: "valve" },
        states: [
          {
            key: "active",
            source: { type: "local", value: 3 },
            match: { type: "exact" },
          },
        ],
      },
      onConfigChange,
    );
    const button = await vi.waitUntil(() => queryButton(container));
    await clickInPage(button);
    expect(onConfigChange).not.toHaveBeenCalled();
    await clickInPage(page.getByRole("menuitem", { name: "Open" }));
    expect(onConfigChange).toHaveBeenCalledExactlyOnceWith({
      states: [
        schematic.stateBindingZ.parse({
          key: "active",
          source: { type: "local", value: 1 },
          match: { type: "exact" },
        }),
      ],
    });
  });

  it("should ask which command to send for a click on a part", async () => {
    const client = createTestClient();
    const symbol = await client.schematics.symbols.create({
      name: `Lamp switch ${id.create()}`,
      data: {
        drawing: { type: "svg", markup: MARKUP },
        ...DATA,
        commands: [
          {
            key: "off",
            name: "Off",
            state: "active",
            value: { type: "fixed", value: 0 },
          },
          {
            key: "on",
            name: "On",
            state: "active",
            value: { type: "fixed", value: 1 },
          },
        ],
        interactions: [
          { type: "next", key: "switch", part: "lamp", commands: ["off", "on"] },
        ],
      },
    });
    const Wrapper = await createAsyncSynnaxWrapper({
      client,
      additionalRegistry: symbolNode.REGISTRY,
    });
    const onConfigChange = vi.fn();
    const { container } = await renderNode(
      Wrapper,
      {
        spec: { type: "custom", key: symbol.key },
        states: [{ key: "active", source: { type: "local", value: 3 } }],
      },
      onConfigChange,
    );
    const lamp = await vi.waitUntil(() => container.querySelector(".lamp"));
    await clickInPage(lamp);
    expect(onConfigChange).not.toHaveBeenCalled();
    await clickInPage(page.getByRole("menuitem", { name: "On" }));
    expect(onConfigChange).toHaveBeenCalledExactlyOnceWith({
      states: [
        schematic.stateBindingZ.parse({
          key: "active",
          source: { type: "local", value: 1 },
        }),
      ],
    });
  });

  it("should send the entry picked for a command that asks for its value", async () => {
    const client = createTestClient();
    const { key: enumeration } = await client.enumerations.create({
      name: `Mode ${id.create()}`,
      entries: [
        { key: "auto", value: 0, name: "Auto" },
        { key: "manual", value: 2, name: "Manual" },
      ],
    });
    const symbol = await createAsk(client, {
      type: "enumeration",
      key: "mode",
      name: "Mode",
      enumeration,
      match: { type: "exact" },
      default: 0,
    });
    const { onConfigChange } = await renderAsk(client, symbol);
    await clickInPage(page.getByRole("menuitem", { name: "Manual" }));
    expect(onConfigChange).toHaveBeenCalledExactlyOnceWith({
      states: [
        schematic.stateBindingZ.parse({
          key: "mode",
          source: { type: "local", value: 2 },
        }),
      ],
    });
  });

  it("should send the number typed for a command that asks for its value", async () => {
    const client = createTestClient();
    const symbol = await createAsk(client, {
      type: "number",
      key: "level",
      name: "Level",
      bounds: { lower: 0, upper: 100 },
    });
    const { onConfigChange, button } = await renderAsk(client, symbol);
    const set = page.getByRole("button", { name: "Set" });
    const field = page.getByRole("textbox");
    await expect.element(set).toHaveAttribute("aria-disabled", "true");
    await pressInPage(field, "Enter");
    expect(onConfigChange).not.toHaveBeenCalled();
    await fillInPage(field, "42");
    await clickInPage(set);
    expect(onConfigChange).toHaveBeenCalledExactlyOnceWith({
      states: [
        schematic.stateBindingZ.parse({
          key: "level",
          source: { type: "local", value: 42 },
        }),
      ],
    });
    await clickInPage(button);
    await expect.element(field).toHaveValue(null);
    await expect.element(set).toHaveAttribute("aria-disabled", "true");
  });

  it.each([
    ["converts", "bar"],
    ["does not convert, which the command refuses", "°C"],
  ])("should ask for a number in a unit that %s", async (_, units) => {
    const client = createTestClient();
    const { key } = await client.channels.create({
      name: id.create(),
      dataType: DataType.FLOAT64,
      virtual: true,
      unit: "psi",
    });
    const symbol = await createAsk(client, {
      type: "number",
      key: "level",
      name: "Level",
      bounds: { lower: 0, upper: 100 },
    });
    await renderAsk(client, symbol, {
      source: { type: "channel", key, command: key },
      units,
    });
    await expect.element(page.getByRole("textbox")).toBeVisible();
    await expect.element(page.getByText(units, { exact: true })).toBeVisible();
  });

  it("should give an enumeration state with no enumeration a number field", async () => {
    const client = createTestClient();
    const symbol = await createAsk(client, {
      type: "enumeration",
      key: "mode",
      name: "Mode",
      match: { type: "exact" },
      default: 0,
    });
    const { onConfigChange } = await renderAsk(client, symbol);
    await fillInPage(page.getByRole("textbox"), "3");
    await pressInPage(page.getByRole("textbox"), "Enter");
    expect(onConfigChange).toHaveBeenCalledExactlyOnceWith({
      states: [
        schematic.stateBindingZ.parse({
          key: "mode",
          source: { type: "local", value: 3 },
        }),
      ],
    });
  });

  it("should show why the entries of its enumeration did not load", async () => {
    const client = createTestClient();
    const { key: enumeration } = await client.enumerations.create({
      name: `Mode ${id.create()}`,
      entries: [{ key: "auto", value: 0, name: "Auto" }],
    });
    const symbol = await createAsk(client, {
      type: "enumeration",
      key: "mode",
      name: "Mode",
      enumeration,
      match: { type: "exact" },
      default: 0,
    });
    // A user who can read the symbol but not its enumeration.
    const limited = await createTestClientWithPolicy(client, {
      name: "symbols",
      objects: [schematic.symbol.TYPE_RESOURCE_ID],
      actions: ["retrieve"],
    });
    await renderAsk(limited, symbol);
    await expect
      .element(page.getByText("Failed to retrieve enumeration"))
      .toBeVisible();
    expect(page.getByRole("menuitem").elements()).toHaveLength(0);
  });

  // A shape body, and the medium in a meter's bore.
  it.each(["t_junction", "flowmeter_orifice"])(
    "should fill the solid shapes of %s with the node color",
    async (name) => {
      const solid = await renderBuiltin(name, ".pluto--solid", "#ff0000");
      await vi.waitFor(() =>
        expect(getComputedStyle(solid).fill).toBe("rgb(255, 0, 0)"),
      );
    },
  );

  // The theme draws a body and a meter's medium in the stroke color of the drawing.
  it.each([
    ["t_junction", ".lyra-symbol-colored", "stroke"],
    ["flowmeter_orifice", ".lyra-symbol-colored", "stroke"],
  ] as const)(
    "should fill the solid shapes of %s as the theme draws them with no node color",
    async (name, selector, property) => {
      const solid = await renderBuiltin(name, ".pluto--solid");
      const theme = solid.closest(selector);
      assert(theme != null);
      expect(getComputedStyle(solid).fill).toBe(getComputedStyle(theme)[property]);
    },
  );

  it("should stroke a built-in in the theme color with no node color", async () => {
    const path = await renderBuiltin("nozzle", "path");
    const root = path.closest(".lyra-symbol-colored");
    assert(root != null);
    expect(path.style.stroke).toBe("");
    expect(getComputedStyle(path).stroke).toBe(getComputedStyle(root).stroke);
  });
});

describe("Symbol label inside its drawing", () => {
  const renderLabeled = async (name: string): Promise<Element> => {
    const config = schematic.symbolNodeConfigZ.parse({
      variant: "symbol",
      spec: { type: "builtin", name },
      label: { text: "PT 101" },
      places: { items: [{ item: "label", side: "center" }] },
    });
    const Labeled = ({ id }: NodeProps) => (
      <Node.REGISTRY.symbol.Node
        nodeKey={id}
        selected={false}
        name=""
        onNameChange={vi.fn()}
        onConfigChange={vi.fn()}
        config={config}
      />
    );
    const { container } = await renderThemed(
      <BuiltinWrapper>
        <div style={{ width: 400, height: 400 }}>
          <ReactFlowProvider>
            <ReactFlow
              nodes={[
                { id: "s", type: "labeled", position: { x: 100, y: 100 }, data: {} },
              ]}
              nodeTypes={{ labeled: Labeled }}
              defaultViewport={{ x: 0, y: 0, zoom: 1 }}
            />
          </ReactFlowProvider>
        </div>
      </BuiltinWrapper>,
    );
    return container;
  };

  it("should center the label on the drawing of a built-in that holds it", async () => {
    const container = await renderLabeled("instrument_bubble");
    const label = await vi.waitUntil(() =>
      container.querySelector(".pluto-symbol__label"),
    );
    const drawing = container.querySelector(".pluto-symbol__drawing");
    assert(drawing != null);
    const l = label.getBoundingClientRect();
    const d = drawing.getBoundingClientRect();
    expect(l.left + l.width / 2).toBeCloseTo(d.left + d.width / 2, 0);
    expect(l.top + l.height / 2).toBeCloseTo(d.top + d.height / 2, 0);
    expect(l.width).toBeLessThan(d.width);
    expect(l.height).toBeLessThan(d.height);
  });

  it("should show a label above a built-in that cannot hold it", async () => {
    const container = await renderLabeled("gate_valve");
    await vi.waitUntil(() => container.querySelector(".pluto-symbol__drawing"));
    const label = container.querySelector(".pluto-symbol__label");
    expect(label?.closest(".lyra--location-top")).not.toBeNull();
  });
});

describe("Symbol thumbnail", () => {
  // Each draws inside a frame that keeps the box the symbol had: the U tube spills
  // far past its frame, the thruster reaches past it downstream of its injector, and
  // the valve draws smaller than its frame.
  it.each(["heat_exchanger_m", "thruster", "valve"])(
    "should center all of %s in its thumbnail, with no frame",
    async (name) => {
      const config = Node.createConfig({
        variant: "symbol",
        spec: { type: "builtin", name },
      });
      const { container } = await renderThemed(
        <BuiltinWrapper>
          <Node.Thumbnail config={config} />
        </BuiltinWrapper>,
      );
      const svg = await vi.waitUntil(() =>
        container.querySelector(".pluto-symbol__drawing"),
      );
      const thumbnail = container.querySelector(".pluto-symbol-thumbnail");
      assert(thumbnail != null);
      expect(container.querySelector(".pluto-custom-drawing__frame")).toBeNull();
      const t = thumbnail.getBoundingClientRect();
      const s = svg.getBoundingClientRect();
      expect(s.left).toBeGreaterThanOrEqual(t.left - 0.5);
      expect(s.right).toBeLessThanOrEqual(t.right + 0.5);
      expect(s.top).toBeGreaterThanOrEqual(t.top - 0.5);
      expect(s.bottom).toBeLessThanOrEqual(t.bottom + 0.5);
      expect(s.left + s.width / 2).toBeCloseTo(t.left + t.width / 2, 0);
      expect(s.top + s.height / 2).toBeCloseTo(t.top + t.height / 2, 0);
    },
  );
});

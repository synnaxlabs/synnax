// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, schematic, type Synnax } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
  SyntheticCore,
} from "@synnaxlabs/client/testutil";
import { id, Rate, sleep, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { act, fireEvent, render } from "@testing-library/react";
import { ReactFlowProvider } from "@xyflow/react";
import type { FC, PropsWithChildren } from "react";
import { afterEach, assert, describe, expect, it, vi } from "vitest";
import type { z } from "zod";

import { ControlKey } from "@/schematic/controlKey";
import { Node } from "@/schematic/node";
import { queryButton } from "@/schematic/node/common/toggle/testutil";
import { createChannelTelem } from "@/schematic/node/testutil";
import type { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";
import { control } from "@/telem/control/aether";
import { controlTest } from "@/telem/control/aether/testutil";
import { createAsyncSynnaxWrapper, createSynnaxWrapper } from "@/testutil";
import { symbolNode } from "@/vis/symbolNode/aether";

// A node with a command channel mounts the control chip.
const REGISTRY = { ...symbolNode.REGISTRY, ...controlTest.createRegistry() };

const LocalWrapper = createSynnaxWrapper({
  client: null,
  additionalRegistry: REGISTRY,
});

const createCoreWrapper = (core: SyntheticCore): FC<PropsWithChildren> =>
  createSynnaxWrapper({
    client: null,
    additionalRegistry: REGISTRY,
    telemFactories: [telemTest.createRemoteFactory(core)],
  });

// The light theme of the wrapper shows #abcdef as #a0c2e3.
const COLOR = { type: "fixed" as const, value: "#abcdef" };
const FILLED = "[fill='#a0c2e3']";
const FILLED_SOLID = `.pluto--solid${FILLED}`;
const STROKED = "rgb(160, 194, 227)";
const RED_PAINT = {
  type: "color",
  value: { type: "fixed", value: "#ff0000" },
} as const;

// Every sample of the synthetic Core reads as 1 through this match.
const WITHIN = { type: "within" as const, bounds: { lower: -2, upper: 2 } };

type Config = Omit<z.input<typeof schematic.symbolNodeConfigZ>, "variant">;

const renderNode = (
  config: Config,
  Wrapper: FC<PropsWithChildren> = LocalWrapper,
  onConfigChange = vi.fn(),
) =>
  render(
    <Wrapper>
      <ReactFlowProvider>
        <Node.REGISTRY.symbol.Node
          nodeKey="s1"
          selected={false}
          onConfigChange={onConfigChange}
          config={schematic.symbolNodeConfigZ.parse({ variant: "symbol", ...config })}
        />
      </ReactFlowProvider>
    </Wrapper>,
  );

const createCustomSymbol = async (
  markup: string,
  data: Partial<z.input<typeof schematic.symbol.specZ>> = {},
  telemFactories?: telem.Factory[],
): Promise<{ key: string; client: Synnax; Wrapper: FC<PropsWithChildren> }> => {
  const client = createTestClient();
  const { key } = await client.schematics.symbols.create({
    name: "Custom",
    data: { drawing: { type: "svg", markup }, ...data },
  });
  const Wrapper = await createAsyncSynnaxWrapper({
    client,
    additionalRegistry: REGISTRY,
    telemFactories,
  });
  return { key, client, Wrapper };
};

// A node reads a channel that the Core does not hold as deleted, so a node that a
// client renders binds channels that exist.
const createChannels = async (
  client: Synnax,
  count: number,
): Promise<channel.Key[]> => {
  const created = await client.channels.create(
    Array.from({ length: count }, () => ({
      name: `symbol_${id.create()}`,
      dataType: DataType.FLOAT64,
      virtual: true,
    })),
  );
  return created.map(({ key }) => key);
};

// Wraps a node in a schematic that holds control and binds keys to its controls.
const withKeys = (
  Wrapper: FC<PropsWithChildren>,
  keys: z.input<typeof schematic.controlKeyZ>[],
): FC<PropsWithChildren> => {
  const parsed = keys.map((k) => schematic.controlKeyZ.parse(k));
  const Keyed: FC<PropsWithChildren> = ({ children }) => (
    <Wrapper>
      <ControlKey.Provider>
        {children}
        <ControlKey.Listener schematic="main" name="Main" keys={parsed} acquired />
      </ControlKey.Provider>
    </Wrapper>
  );
  return Keyed;
};

const pressKey = (key: string): void => {
  fireEvent.keyDown(window, { key, code: key });
  fireEvent.keyUp(window, { key, code: key });
};

const MARKUP =
  '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10">' +
  '<rect class="body" width="10" height="10" /></svg>';

describe("Symbol node", () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it("should fill a built-in symbol while a local state reads active", async () => {
    const { container } = renderNode({
      spec: { type: "builtin", name: "valve" },
      color: COLOR,
      states: [{ key: "active", source: { type: "local", value: 1 } }],
    });
    await vi.waitFor(() => expect(container.querySelector(FILLED)).not.toBeNull());
  });

  it.each([
    [0, 1],
    [1, 0],
  ])(
    "should write %d then %d to a local state on two clicks of a valve",
    (from, to) => {
      const onConfigChange = vi.fn();
      const { container } = renderNode(
        {
          spec: { type: "builtin", name: "valve" },
          states: [{ key: "active", source: { type: "local", value: from } }],
        },
        LocalWrapper,
        onConfigChange,
      );
      const button = queryButton(container);
      assert(button != null);
      fireEvent.click(button);
      expect(onConfigChange).toHaveBeenCalledExactlyOnceWith({
        states: [
          schematic.stateBindingZ.parse({
            key: "active",
            source: { type: "local", value: to },
          }),
        ],
      });
    },
  );

  describe("control keys", () => {
    const VALVE_KEY = [{ function: 1, node: "s1" }];
    const local = (value: number) => ({
      states: [
        schematic.stateBindingZ.parse({
          key: "active",
          source: { type: "local", value },
        }),
      ],
    });

    it("should write to a local state as a click does when its key goes up", () => {
      const onConfigChange = vi.fn();
      renderNode(
        {
          spec: { type: "builtin", name: "valve" },
          states: [{ key: "active", source: { type: "local", value: 0 } }],
        },
        withKeys(LocalWrapper, VALVE_KEY),
        onConfigChange,
      );
      fireEvent.keyDown(window, { key: "F1", code: "F1" });
      expect(onConfigChange).not.toHaveBeenCalled();
      fireEvent.keyUp(window, { key: "F1", code: "F1" });
      expect(onConfigChange).toHaveBeenCalledExactlyOnceWith(local(1));
    });

    it("should write once the key has stayed down for the hold delay of the node", () => {
      vi.useFakeTimers();
      const onConfigChange = vi.fn();
      renderNode(
        {
          spec: { type: "builtin", name: "valve" },
          states: [{ key: "active", source: { type: "local", value: 0 } }],
          onClickDelay: Number(TimeSpan.milliseconds(500).valueOf()),
        },
        withKeys(LocalWrapper, VALVE_KEY),
        onConfigChange,
      );
      fireEvent.keyDown(window, { key: "F1", code: "F1" });
      vi.advanceTimersByTime(499);
      expect(onConfigChange).not.toHaveBeenCalled();
      act(() => {
        vi.advanceTimersByTime(1);
      });
      expect(onConfigChange).toHaveBeenCalledExactlyOnceWith(local(1));
      fireEvent.keyUp(window, { key: "F1", code: "F1" });
      expect(onConfigChange).toHaveBeenCalledOnce();
    });

    it("should press nothing for a key of another node", () => {
      const onConfigChange = vi.fn();
      renderNode(
        {
          spec: { type: "builtin", name: "valve" },
          states: [{ key: "active", source: { type: "local", value: 0 } }],
        },
        withKeys(LocalWrapper, [{ function: 1, node: "other" }]),
        onConfigChange,
      );
      pressKey("F1");
      expect(onConfigChange).not.toHaveBeenCalled();
    });
  });

  it("should close an open valve on a click", async () => {
    const { sinks, factory } = createChannelTelem({ 5: 1 });
    const { container } = renderNode(
      {
        spec: { type: "builtin", name: "valve" },
        color: COLOR,
        states: [{ key: "active", source: { type: "channel", key: 5, command: 7 } }],
      },
      createSynnaxWrapper({
        client: null,
        additionalRegistry: REGISTRY,
        telemFactories: [factory],
      }),
    );
    const button = queryButton(container);
    assert(button != null);
    await act(async () => await vi.waitFor(() => expect(sinks.has(7)).toBe(true)));
    await vi.waitFor(() => expect(container.querySelector(FILLED)).not.toBeNull());
    fireEvent.click(button);
    await expect.poll(() => sinks.get(7)?.values).toEqual([0]);
  });

  it("should write a command with no state to the channel of its binding", async () => {
    const { sinks, factory } = createChannelTelem();
    const { key, client, Wrapper } = await createCustomSymbol(
      MARKUP,
      {
        commands: [{ key: "vent", name: "Vent", value: { type: "fixed", value: 1 } }],
        interactions: [{ type: "fire", key: "click", command: "vent" }],
      },
      [factory],
    );
    const [vent] = await createChannels(client, 1);
    const { container } = renderNode(
      { spec: { type: "custom", key }, commands: [{ key: "vent", channel: vent }] },
      Wrapper,
    );
    const button = await vi.waitUntil(() => queryButton(container));
    await vi.waitUntil(() => sinks.has(vent));
    fireEvent.click(button);
    await expect.poll(() => sinks.get(vent)?.values).toEqual([1]);
  });

  it("should acquire control of every command channel through one chip", async () => {
    const client = createTestClient();
    const state = (key: string): schematic.symbol.State => ({
      type: "enumeration",
      key,
      name: key,
      match: { type: "exact" },
      default: 0,
    });
    const open = (key: string, s?: string): schematic.symbol.Command => ({
      key,
      name: key,
      state: s,
      value: { type: "fixed", value: 1 },
    });
    const { key } = await client.schematics.symbols.create({
      name: "Pair",
      data: {
        drawing: { type: "svg", markup: MARKUP },
        states: [state("a"), state("b")],
        commands: [open("openA", "a"), open("openB", "b"), open("vent")],
      },
    });
    const chipSinks = vi.fn();
    const Wrapper = await createAsyncSynnaxWrapper({
      client,
      additionalRegistry: {
        ...symbolNode.REGISTRY,
        ...controlTest.createRegistry(chipSinks),
      },
      telemFactories: [createChannelTelem().factory],
    });
    const [a, b, vent] = await createChannels(client, 3);
    renderNode(
      {
        spec: { type: "custom", key },
        states: [
          { key: "a", source: { type: "channel", command: a } },
          { key: "b", source: { type: "channel", command: b } },
        ],
        commands: [{ key: "vent", channel: vent }],
      },
      Wrapper,
    );
    const all = control.acquireChannelControl({
      channels: [a, b, vent],
      authority: 255,
    });
    await vi.waitFor(() => expect(chipSinks).toHaveBeenCalledWith(all));
    for (const [sink] of chipSinks.mock.calls) expect(sink).toEqual(all);
  });

  it("should compare each command value after the symbol's match", async () => {
    const within = { type: "within" as const, bounds: { lower: 4, upper: 6 } };
    const { key, Wrapper } = await createCustomSymbol(MARKUP, {
      states: [
        {
          type: "enumeration",
          key: "active",
          name: "Active",
          match: within,
          default: 0,
        },
      ],
      commands: [
        {
          key: "close",
          name: "Close",
          state: "active",
          value: { type: "fixed", value: 0 },
        },
        {
          key: "open",
          name: "Open",
          state: "active",
          value: { type: "fixed", value: 5 },
        },
      ],
      interactions: [{ type: "next", key: "click", commands: ["close", "open"] }],
    });
    const onConfigChange = vi.fn();
    const { container } = renderNode(
      {
        spec: { type: "custom", key },
        states: [{ key: "active", source: { type: "local", value: 5 } }],
      },
      Wrapper,
      onConfigChange,
    );
    fireEvent.click(await vi.waitUntil(() => queryButton(container)));
    expect(onConfigChange).toHaveBeenCalledExactlyOnceWith({
      states: [
        schematic.stateBindingZ.parse({
          key: "active",
          source: { type: "local", value: 0 },
        }),
      ],
    });
  });

  it("should send the command of a fire click", async () => {
    const { key, Wrapper } = await createCustomSymbol(MARKUP, {
      states: [{ type: "number", key: "level", name: "Level" }],
      commands: [
        {
          key: "fill",
          name: "Fill",
          state: "level",
          value: { type: "fixed", value: 7 },
        },
      ],
      interactions: [{ type: "fire", key: "click", command: "fill" }],
    });
    const onConfigChange = vi.fn();
    const { container } = renderNode(
      {
        spec: { type: "custom", key },
        states: [{ key: "level", source: { type: "local", value: 0 } }],
      },
      Wrapper,
      onConfigChange,
    );
    const button = await vi.waitUntil(() => queryButton(container));
    fireEvent.click(button);
    expect(onConfigChange).toHaveBeenCalledExactlyOnceWith({
      states: [
        schematic.stateBindingZ.parse({
          key: "level",
          source: { type: "local", value: 7 },
        }),
      ],
    });
  });

  it.each<[string, Pick<Config, "disabled" | "states">]>([
    [
      "while disabled",
      {
        disabled: true,
        states: [{ key: "active", source: { type: "local", value: 0 } }],
      },
    ],
    [
      "when its state has no command channel",
      { states: [{ key: "active", source: { type: "channel" } }] },
    ],
  ])("should take no clicks %s", (_, config) => {
    const { container } = renderNode({
      spec: { type: "builtin", name: "valve" },
      ...config,
    });
    expect(container.querySelector(".pluto-symbol")).not.toBeNull();
    expect(queryButton(container)).toBeNull();
  });

  describe("clicks on parts", () => {
    // The left part is a group of two shapes. The body is in no part.
    const PARTS_MARKUP =
      '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 30 10">' +
      '<rect class="body" width="10" height="10" />' +
      '<g class="left"><rect x="10" width="10" height="10" />' +
      '<rect x="10" width="5" height="5" /></g>' +
      '<rect class="right" x="20" width="10" height="10" /></svg>';
    const HOVERED = "pluto-symbol__part--hovered";
    const PRESSED = "pluto-symbol__part--pressed";

    const renderParts = async (
      interactions: schematic.symbol.Interaction[],
      config: Partial<Config> = {},
      telemFactories?: telem.Factory[],
      keys?: z.input<typeof schematic.controlKeyZ>[],
    ) => {
      const { key, Wrapper } = await createCustomSymbol(
        PARTS_MARKUP,
        {
          parts: [
            { key: "left", name: "Left", selectors: [".left"] },
            { key: "right", name: "Right", selectors: [".right"] },
          ],
          states: [{ type: "number", key: "level", name: "Level" }],
          commands: [
            {
              key: "open",
              name: "Open",
              state: "level",
              value: { type: "fixed", value: 1 },
            },
            {
              key: "close",
              name: "Close",
              state: "level",
              value: { type: "fixed", value: 0 },
            },
          ],
          interactions,
        },
        telemFactories,
      );
      const onConfigChange = vi.fn();
      const { container, queryByRole } = renderNode(
        {
          spec: { type: "custom", key },
          states: [{ key: "level", source: { type: "local", value: 0.5 } }],
          ...config,
        },
        keys == null ? Wrapper : withKeys(Wrapper, keys),
        onConfigChange,
      );
      const shape = async (selector: string): Promise<Element> =>
        await vi.waitUntil(() => container.querySelector(selector));
      const sent = (value: number) => ({
        states: [
          schematic.stateBindingZ.parse({
            key: "level",
            source: { type: "local", value },
          }),
        ],
      });
      return { container, queryByRole, onConfigChange, shape, sent };
    };

    const PART_CLICKS: schematic.symbol.Interaction[] = [
      { type: "fire", key: "left", part: "left", command: "open" },
      { type: "fire", key: "right", part: "right", command: "close" },
    ];

    it.each([
      [".left rect", 1],
      [".right", 0],
    ])("should send the command of the part that holds %s", async (selector, value) => {
      const { onConfigChange, shape, sent } = await renderParts(PART_CLICKS);
      fireEvent.click(await shape(selector));
      expect(onConfigChange).toHaveBeenCalledExactlyOnceWith(sent(value));
    });

    it.each([
      [2, "fill", 1],
      [3, "drain", 0],
    ])(
      "should send the command of the part interaction that F%d names",
      async (fn, interaction, value) => {
        const keys = [{ function: fn, node: "s1", interaction }];
        const { onConfigChange, shape, sent } = await renderParts(
          [
            { type: "fire", key: "fill", part: "left", command: "open" },
            { type: "fire", key: "drain", part: "right", command: "close" },
          ],
          {},
          undefined,
          keys,
        );
        await shape(".left rect");
        pressKey(`F${fn}`);
        expect(onConfigChange).toHaveBeenCalledExactlyOnceWith(sent(value));
      },
    );

    it("should take no click outside its parts", async () => {
      const { container, onConfigChange, shape } = await renderParts(PART_CLICKS);
      fireEvent.click(await shape(".body"));
      expect(onConfigChange).not.toHaveBeenCalled();
      expect(container.querySelector("button")).toBeNull();
    });

    it("should send only the command of a part inside a drawing that takes clicks", async () => {
      const { onConfigChange, shape, sent } = await renderParts([
        { type: "fire", key: "body", command: "close" },
        { type: "fire", key: "left", part: "left", command: "open" },
      ]);
      fireEvent.click(await shape(".left rect"));
      expect(onConfigChange).toHaveBeenCalledExactlyOnceWith(sent(1));
      fireEvent.click(await shape(".body"));
      expect(onConfigChange).toHaveBeenLastCalledWith(sent(0));
    });

    it("should send nothing for a press on a part released off it", async () => {
      const { onConfigChange, shape, sent } = await renderParts([
        { type: "fire", key: "body", command: "close" },
        { type: "fire", key: "left", part: "left", command: "open" },
      ]);
      const body = await shape(".body");
      fireEvent.mouseDown(await shape(".left rect"));
      fireEvent.mouseUp(body);
      fireEvent.click(body);
      expect(onConfigChange).not.toHaveBeenCalled();
      await vi.waitFor(() => {
        fireEvent.click(body);
        expect(onConfigChange).toHaveBeenCalledExactlyOnceWith(sent(0));
      });
    });

    it("should tint each shape of the part under the pointer", async () => {
      const { container, shape } = await renderParts(PART_CLICKS);
      fireEvent.mouseOver(await shape(".left rect"));
      const tinted = () =>
        Array.from(container.querySelectorAll(`.${HOVERED}`), (el) =>
          el.parentElement?.getAttribute("class"),
        );
      expect(tinted()).toEqual(["left", "left"]);
      fireEvent.mouseOver(await shape(".body"));
      expect(tinted()).toEqual([]);
    });

    it("should change no class of a part shape on a value update", async () => {
      const { sources, factory } = createChannelTelem();
      const [level, command] = await createChannels(createTestClient(), 2);
      const { queryByRole, shape } = await renderParts(
        PART_CLICKS,
        {
          states: [{ key: "level", source: { type: "channel", key: level, command } }],
        },
        [factory],
      );
      const drawing = (await shape(".pluto-symbol__part--clickable")).closest("svg");
      assert(drawing != null);
      await vi.waitUntil(() => queryByRole("img", { name: "Unknown" }));
      const changes: MutationRecord[] = [];
      const observer = new MutationObserver((records) => changes.push(...records));
      observer.observe(drawing, { subtree: true, attributeFilter: ["class"] });
      act(() => sources.get(level)?.setValue(1));
      await vi.waitFor(() =>
        expect(queryByRole("img", { name: "Unknown" })).toBeNull(),
      );
      changes.push(...observer.takeRecords());
      expect(changes).toEqual([]);
      observer.disconnect();
    });

    it("should run the click of a part after the hold delay of the node", async () => {
      const { onConfigChange, shape, sent } = await renderParts(PART_CLICKS, {
        onClickDelay: Number(TimeSpan.milliseconds(500).valueOf()),
      });
      const right = await shape(".right");
      fireEvent.click(right);
      expect(onConfigChange).not.toHaveBeenCalled();
      vi.useFakeTimers();
      fireEvent.mouseDown(right);
      expect(right.classList).toContain(PRESSED);
      vi.advanceTimersByTime(499);
      expect(onConfigChange).not.toHaveBeenCalled();
      act(() => {
        vi.advanceTimersByTime(1);
      });
      expect(onConfigChange).toHaveBeenCalledExactlyOnceWith(sent(0));
      expect(right.classList).not.toContain(PRESSED);
    });
  });

  it.each(["filter", "light", "thruster"])(
    "should stroke the built-in %s in the node color",
    async (name) => {
      const { container } = renderNode({
        spec: { type: "builtin", name },
        color: COLOR,
      });
      await vi.waitFor(() =>
        expect(container.querySelector<SVGElement>("path, circle")?.style.stroke).toBe(
          STROKED,
        ),
      );
    },
  );

  it.each([
    ["t_junction", "path.pluto--solid"],
    ["flowmeter_orifice", "text"],
  ])(
    "should not stroke a shape of %s with no stroke of its own in a colored node",
    async (name, selector) => {
      const { container } = renderNode({
        spec: { type: "builtin", name },
        color: COLOR,
      });
      await vi.waitFor(() =>
        expect(container.querySelector(FILLED_SOLID)).not.toBeNull(),
      );
      expect(container.querySelector<SVGElement>(selector)?.style.stroke).toBe("");
    },
  );

  it("should keep the contrast detail lines of a running pump in a colored node", async () => {
    const { container } = renderNode({
      spec: { type: "builtin", name: "pump" },
      color: COLOR,
      states: [{ key: "active", source: { type: "local", value: 1 } }],
    });
    await vi.waitFor(() => {
      const details = container.querySelectorAll<SVGElement>(".pluto--detail");
      expect(details.length).toBeGreaterThan(0);
      details.forEach((el) =>
        expect(el.style.stroke).not.toMatch(/^$|^rgb\(160, 194, 227\)$/),
      );
    });
  });

  it("should stroke a valve in the color of its entry in a colored node", async () => {
    const client = createTestClient();
    const { key: enumeration } = await client.enumerations.create({
      name: "Colored valve",
      entries: [
        { key: "closed", value: 0, name: "Closed" },
        {
          key: "open",
          value: 1,
          name: "Open",
          color: { type: "fixed", value: "#00ff00" },
        },
      ],
    });
    const Wrapper = await createAsyncSynnaxWrapper({
      client,
      additionalRegistry: symbolNode.REGISTRY,
    });
    const { container } = renderNode(
      {
        spec: { type: "builtin", name: "valve" },
        color: COLOR,
        states: [{ key: "active", source: { type: "local", value: 1 }, enumeration }],
      },
      Wrapper,
    );
    // The light theme shows #00ff00 as #00e800.
    await vi.waitFor(() =>
      expect(container.querySelector<SVGElement>("path")?.style.stroke).toBe(
        "rgb(0, 232, 0)",
      ),
    );
  });

  it("should keep the look strokes of a custom symbol in a colored node", async () => {
    const { key, Wrapper } = await createCustomSymbol(
      '<svg xmlns="http://www.w3.org/2000/svg"><rect class="body" /></svg>',
      {
        parts: [{ key: "body", name: "Body", selectors: [".body"] }],
        looks: [
          {
            key: "red",
            part: "body",
            stroke: RED_PAINT,
          },
        ],
      },
    );
    const { container } = renderNode(
      { spec: { type: "custom", key }, color: COLOR },
      Wrapper,
    );
    await vi.waitFor(() =>
      expect(container.querySelector<SVGElement>("rect.body")?.style.stroke).not.toBe(
        "",
      ),
    );
    expect(container.querySelector("svg")?.getAttribute("style")).not.toContain(
      "--pluto-symbol-color",
    );
  });

  it.each<[string, Partial<z.input<typeof schematic.symbol.specZ>>, string]>([
    [
      "should not stroke a shape with stroke none from a whole-drawing look",
      { parts: [], looks: [{ key: "stroke", stroke: RED_PAINT }] },
      ".line",
    ],
    [
      "should stroke a shape with stroke none from a look on its part",
      {
        parts: [{ key: "body", name: "Body", selectors: [".body"] }],
        looks: [{ key: "body", part: "body", stroke: RED_PAINT }],
      },
      ".body",
    ],
  ])("%s", async (_, data, stroked) => {
    const { key, Wrapper } = await createCustomSymbol(
      '<svg xmlns="http://www.w3.org/2000/svg"><rect class="body" stroke="none" />' +
        '<path class="line" d="M0 0L1 1" /></svg>',
      data,
    );
    const { container } = renderNode({ spec: { type: "custom", key } }, Wrapper);
    const stroke = (selector: string) =>
      container.querySelector<SVGElement>(selector)?.style.stroke;
    await vi.waitFor(() => expect(stroke(stroked)).not.toBe(""));
    expect(stroke(stroked === ".line" ? ".body" : ".line")).toBe("");
  });

  it("should draw a state with no source at its default", async () => {
    const { container } = renderNode({
      spec: { type: "builtin", name: "valve" },
      color: COLOR,
      states: [{ key: "active", default: 1 }],
    });
    await vi.waitFor(() => expect(container.querySelector(FILLED)).not.toBeNull());
  });

  it("should fill a built-in symbol while its channel reads active", async () => {
    const now = TimeStamp.now();
    const core = new SyntheticCore({ rate: Rate.hz(10), start: now, now });
    const [reading] = core.data;
    const { container } = renderNode(
      {
        spec: { type: "builtin", name: "valve" },
        color: COLOR,
        states: [
          {
            key: "active",
            source: { type: "channel", key: reading.key },
            match: WITHIN,
          },
        ],
      },
      createCoreWrapper(core),
    );
    await act(
      async () => await vi.waitFor(() => expect(core.streams(reading.key)).toBe(true)),
    );
    expect(container.querySelector(FILLED)).toBeNull();
    await act(async () => core.advance(TimeSpan.seconds(1)));
    await vi.waitFor(() => expect(container.querySelector(FILLED)).not.toBeNull());
  });

  it("should show the stale indicator while a state reads a stale channel", async () => {
    // Fakes only the sweep's clock, so React and the worker still run on real timers.
    vi.useFakeTimers({ toFake: ["setInterval", "clearInterval", "performance"] });
    // Stamps every sample a minute ago, so the reading is stale once one arrives.
    const now = TimeStamp.now().sub(TimeSpan.minutes(1));
    const core = new SyntheticCore({ rate: Rate.hz(10), start: now, now });
    const [reading] = core.data;
    const { findByRole } = renderNode(
      {
        spec: { type: "builtin", name: "valve" },
        states: [
          {
            key: "active",
            source: { type: "channel", key: reading.key },
          },
        ],
      },
      createCoreWrapper(core),
    );
    await act(
      async () => await vi.waitFor(() => expect(core.streams(reading.key)).toBe(true)),
    );
    await act(async () => core.advance(TimeSpan.seconds(1)));
    await findByRole("img", { name: "Stale" });
  });

  it("should never show the stale indicator for a local state", async () => {
    const { container, queryByRole } = renderNode({
      spec: { type: "builtin", name: "valve" },
      color: COLOR,
      states: [{ key: "active", source: { type: "local", value: 1 } }],
    });
    await vi.waitFor(() => expect(container.querySelector(FILLED)).not.toBeNull());
    expect(queryByRole("img", { name: "Stale" })).toBeNull();
  });

  it("should show the unknown indicator while a channel has no data", async () => {
    const now = TimeStamp.now();
    const core = new SyntheticCore({ rate: Rate.hz(10), start: now, now });
    const [reading] = core.data;
    const { findByRole } = renderNode(
      {
        spec: { type: "builtin", name: "valve" },
        states: [
          {
            key: "active",
            source: { type: "channel", key: reading.key },
          },
        ],
      },
      createCoreWrapper(core),
    );
    await findByRole("img", { name: "Unknown" });
  });

  it("should show no unknown indicator for a state with no source", async () => {
    const { container, queryByRole } = renderNode({
      spec: { type: "builtin", name: "valve" },
      color: COLOR,
      states: [{ key: "active", default: 1 }],
    });
    await vi.waitFor(() => expect(container.querySelector(FILLED)).not.toBeNull());
    expect(queryByRole("img", { name: "Unknown" })).toBeNull();
  });

  it("should show the stale and unknown indicators side by side", async () => {
    vi.useFakeTimers({ toFake: ["setInterval", "clearInterval", "performance"] });
    const now = TimeStamp.now().sub(TimeSpan.minutes(1));
    const core = new SyntheticCore({ rate: Rate.hz(10), start: now, now });
    const [reading] = core.data;
    const { findByRole } = renderNode(
      {
        spec: { type: "builtin", name: "valve" },
        states: [
          { key: "active", source: { type: "channel", key: reading.key } },
          // The synthetic Core has no such channel, so this state never gets data.
          { key: "fault", source: { type: "channel", key: 999_999 } },
        ],
      },
      createCoreWrapper(core),
    );
    await act(
      async () => await vi.waitFor(() => expect(core.streams(reading.key)).toBe(true)),
    );
    await act(async () => core.advance(TimeSpan.seconds(1)));
    const stale = await findByRole("img", { name: "Stale" });
    const unknown = await findByRole("img", { name: "Unknown" });
    expect(unknown.parentElement).toBe(stale.parentElement);
    expect(stale.closest(".pluto-grid__item")?.classList).toContain(
      "lyra--location-bottom",
    );
  });

  it("should show the unknown indicator for a local value that names no entry", async () => {
    const client = createTestClient();
    const { key: enumeration } = await client.enumerations.create({
      name: "Valve",
      entries: [
        { key: "closed", value: 0, name: "Closed" },
        { key: "open", value: 1, name: "Open" },
      ],
    });
    const Wrapper = await createAsyncSynnaxWrapper({
      client,
      additionalRegistry: REGISTRY,
    });
    const { findByRole } = renderNode(
      {
        spec: { type: "builtin", name: "valve" },
        states: [
          {
            key: "active",
            source: { type: "local", value: 5 },
            enumeration,
            match: { type: "exact" },
          },
        ],
      },
      Wrapper,
    );
    await findByRole("img", { name: "Unknown" });
  });

  it("should show no unknown indicator while the enumeration of a state is not loaded", async () => {
    const { container, queryByRole } = renderNode({
      spec: { type: "builtin", name: "valve" },
      states: [
        {
          key: "active",
          source: { type: "local", value: 5 },
          enumeration: "00000000-0000-0000-0000-000000000000",
          match: { type: "exact" },
        },
      ],
    });
    await vi.waitFor(() => expect(container.querySelector("path")).not.toBeNull());
    expect(queryByRole("img", { name: "Unknown" })).toBeNull();
  });

  it("should draw a custom symbol that the Core holds", async () => {
    const { key, Wrapper } = await createCustomSymbol(
      '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10">' +
        '<rect class="body" width="10" height="10" /></svg>',
    );
    const { container } = renderNode({ spec: { type: "custom", key } }, Wrapper);
    await vi.waitFor(() =>
      expect(container.querySelector(".pluto-symbol--custom rect.body")).not.toBeNull(),
    );
  });

  it("should not mark a built-in symbol as custom", async () => {
    const { container } = renderNode({ spec: { type: "builtin", name: "valve" } });
    await vi.waitFor(() =>
      expect(container.querySelector(".pluto-symbol svg")).not.toBeNull(),
    );
    expect(container.querySelector(".pluto-symbol--custom")).toBeNull();
  });

  it("should parse the markup of a custom symbol once while its channel reads", async () => {
    const now = TimeStamp.now();
    const core = new SyntheticCore({ rate: Rate.hz(10), start: now, now });
    const [reading] = core.data;
    const { key, Wrapper } = await createCustomSymbol(
      '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10">' +
        '<rect class="body" width="10" height="10" /></svg>',
      {
        parts: [{ key: "body", name: "Body", selectors: [".body"] }],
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
            key: "on",
            part: "body",
            when: { type: "equals", state: "active", values: [1] },
            fill: { type: "color", value: { type: "fixed", value: "#ff0000" } },
          },
        ],
      },
      [telemTest.createRemoteFactory(core)],
    );
    const parse = vi.spyOn(DOMParser.prototype, "parseFromString");
    const { container } = renderNode(
      {
        spec: { type: "custom", key },
        states: [
          {
            key: "active",
            source: { type: "channel", key: reading.key },
            match: WITHIN,
          },
        ],
      },
      Wrapper,
    );
    await act(
      async () => await vi.waitFor(() => expect(core.streams(reading.key)).toBe(true)),
    );
    await vi.waitFor(() => expect(container.querySelector("rect.body")).not.toBeNull());
    const parsed = parse.mock.calls.length;
    await act(async () => core.advance(TimeSpan.seconds(1)));
    await vi.waitFor(() =>
      expect(container.querySelector("rect.body[fill='#ff0000']")).not.toBeNull(),
    );
    expect(parse.mock.calls.length).toBe(parsed);
  });

  it("should warn for a custom symbol whose markup does not parse", async () => {
    const { key, Wrapper } = await createCustomSymbol("<svg><rect></svg>");
    const { findByText } = renderNode({ spec: { type: "custom", key } }, Wrapper);
    await findByText("Invalid symbol");
  });

  it("should warn when a custom symbol fails to load", async () => {
    const { key, client } = await createCustomSymbol(
      '<svg xmlns="http://www.w3.org/2000/svg"><rect class="body" /></svg>',
    );
    // A user with no policies cannot read the symbol, so its load fails.
    const denied = await createTestClientWithPolicy(client, []);
    const Wrapper = await createAsyncSynnaxWrapper({
      client: denied,
      additionalRegistry: REGISTRY,
    });
    const { findByText } = renderNode({ spec: { type: "custom", key } }, Wrapper);
    await findByText("Failed to load symbol");
  });

  it("should draw its preview at the defaults of its states", async () => {
    const { container } = render(
      <LocalWrapper>
        <Node.REGISTRY.symbol.Preview
          {...schematic.symbolNodeConfigZ.parse({
            variant: "symbol",
            spec: { type: "builtin", name: "valve" },
            color: COLOR,
            states: [
              { key: "active", default: 1, source: { type: "local", value: 0 } },
            ],
          })}
        />
      </LocalWrapper>,
    );
    await vi.waitFor(() => expect(container.querySelector(FILLED)).not.toBeNull());
  });

  it.each([
    ["a built-in symbol that does not exist", { type: "builtin", name: "nope" }],
    ["a missing symbol", { type: "missing", key: "deleted" }],
  ] as const)("should warn for %s", async (_, spec) => {
    const { findByText } = renderNode({ spec });
    await findByText("Missing symbol");
  });

  describe("deleted channel", () => {
    const client = createTestClient();

    // The control chip is hidden, as it needs a schematic's controller.
    const renderValve = async (state: channel.Key, command: channel.Key) => {
      const Wrapper = await createAsyncSynnaxWrapper({
        client,
        additionalRegistry: REGISTRY,
        telemFactories: [],
      });
      return renderNode(
        {
          spec: { type: "builtin", name: "valve" },
          control: { hidden: true },
          states: [{ key: "active", source: { type: "channel", key: state, command } }],
        },
        Wrapper,
      );
    };

    it("should disable and badge a valve whose state channel was deleted", async () => {
      const [state, command] = await createChannels(client, 2);
      await client.channels.delete(state);
      const { container, findByText } = await renderValve(state, command);
      await findByText("Deleted channel");
      expect(queryButton(container)?.disabled).toBe(true);
    });

    it("should disable and badge a valve whose command channel was deleted", async () => {
      const [state, command] = await createChannels(client, 2);
      await client.channels.delete(command);
      const { container, findByText } = await renderValve(state, command);
      await findByText("Deleted channel");
      expect(queryButton(container)?.disabled).toBe(true);
    });

    // The sink records each write, so a key that writes nothing leaves it empty.
    const renderKeyedValve = async (deleted: boolean) => {
      const [state, command] = await createChannels(client, 2);
      if (deleted) await client.channels.delete(command);
      // A valve with no reading asks which value to write.
      const { sinks, factory } = createChannelTelem({ [state]: 1 });
      const Wrapper = await createAsyncSynnaxWrapper({
        client,
        additionalRegistry: REGISTRY,
        telemFactories: [factory],
      });
      const utils = renderNode(
        {
          spec: { type: "builtin", name: "valve" },
          control: { hidden: true },
          states: [{ key: "active", source: { type: "channel", key: state, command } }],
        },
        withKeys(Wrapper, [{ function: 1, node: "s1" }]),
      );
      await act(
        async () => await vi.waitFor(() => expect(sinks.has(command)).toBe(true)),
      );
      return { ...utils, written: () => sinks.get(command)?.values ?? [] };
    };

    it("should write the command channel of a valve when its key goes up", async () => {
      const { container, written } = await renderKeyedValve(false);
      await vi.waitUntil(() => queryButton(container)?.disabled === false);
      pressKey("F1");
      await expect.poll(written).toEqual([0]);
    });

    it("should write nothing for the key of a valve whose command channel was deleted", async () => {
      const { findByText, written } = await renderKeyedValve(true);
      await findByText("Deleted channel");
      expect(fireEvent.keyDown(window, { key: "F1", code: "F1" })).toBe(false);
      fireEvent.keyUp(window, { key: "F1", code: "F1" });
      await act(async () => await sleep.sleep(TimeSpan.milliseconds(300)));
      expect(written()).toEqual([]);
    });

    it("should leave a valve whose channels exist enabled and unbadged", async () => {
      const [state, command] = await createChannels(client, 2);
      const { container, queryByText } = await renderValve(state, command);
      const button = await vi.waitUntil(() => queryButton(container));
      expect(queryByText("Deleted channel")).toBeNull();
      expect(button.disabled).toBe(false);
    });
  });
});

// Copyright 2027 Synnax Labs, Inc.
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
import { id, Rate, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { act, fireEvent, render, waitFor } from "@testing-library/react";
import { ReactFlowProvider } from "@xyflow/react";
import type { FC, PropsWithChildren, ReactElement } from "react";
import { afterEach, assert, describe, expect, it, vi } from "vitest";
import type { z } from "zod";

import { createEntry, createEnumeration } from "@/enumeration/testutil";
import { TestProvider } from "@/schematic/control/testutil";
import { Lens } from "@/schematic/lens";
import { fakeRest, settleAfter } from "@/schematic/lens/testutil";
import { Node } from "@/schematic/node";
import { queryButton } from "@/schematic/node/common/toggle/testutil";
import type { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";
import { click, createControl, SELF } from "@/telem/control/parts/testutil";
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

const LocalWrapper = createSynnaxWrapper({
  client: null,
  additionalRegistry: REGISTRY,
  renderContext: canvasTest.record(),
});

const createCoreWrapper = (core: SyntheticCore): FC<PropsWithChildren> =>
  createSynnaxWrapper({
    client: null,
    additionalRegistry: REGISTRY,
    renderContext: canvasTest.record(),
    telemFactories: [telemTest.createRemoteFactory(core)],
  });

// The light theme of the wrapper shows #abcdef as #a0c2e3.
const COLOR = { type: "fixed" as const, value: "#abcdef" };
const FILLED = "[fill='#a0c2e3']";
const FILLED_SOLID = `.pluto--solid${FILLED}`;
const BODY = ".pluto-valve__body";
/** OPENED is the body of an open valve. The medium tints the body of a shut one too. */
const OPENED = `${BODY}${FILLED}`;
const STROKED = "rgb(160, 194, 227)";
const RED_PAINT = {
  type: "color",
  value: { type: "fixed", value: "#ff0000" },
} as const;

// Every sample of the synthetic Core reads as 1 through this match.
const WITHIN = { type: "within" as const, bounds: { lower: -2, upper: 2 } };

type Config = Omit<z.input<typeof schematic.symbolNodeConfigZ>, "variant">;

const nodeOf = (
  config: Config,
  Wrapper: FC<PropsWithChildren> = LocalWrapper,
  onConfigChange = vi.fn(),
): ReactElement => (
  <Wrapper>
    <ReactFlowProvider>
      {/* The diagram's node holds each symbol, and a readout measures itself in it. */}
      <Mode>
        <div className="react-flow__node">
          <Node.REGISTRY.symbol.Node
            nodeKey="s1"
            selected={false}
            name=""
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
  </Wrapper>
);

const renderNode = (...args: Parameters<typeof nodeOf>) => render(nodeOf(...args));

const createCustomSymbol = async (
  markup: string,
  data: Partial<z.input<typeof schematic.symbol.specZ>> = {},
  telemFactories?: telem.Factory[],
): Promise<{ key: string; client: Synnax; Wrapper: FC<PropsWithChildren> }> => {
  const client = createTestClient();
  const { key } = await client.schematics.symbols.create({
    name: `Custom ${id.create()}`,
    data: { drawing: { type: "svg", markup }, ...data },
  });
  const Wrapper = await createAsyncSynnaxWrapper({
    client,
    additionalRegistry: REGISTRY,
    renderContext: canvasTest.record(),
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
    await vi.waitFor(() => expect(container.querySelector(OPENED)).not.toBeNull());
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

  describe("lens", () => {
    fakeRest();

    const CHANNEL = 5;
    const RATE_CHANNEL = 6;
    const COMMAND = 7;

    const Probe = (): ReactElement => <output>{String(Lens.useFaded("s1"))}</output>;

    // Renders the symbol under a lens, with a sample on each channel in values.
    const renderLens = (
      lens: Lens.Key,
      config: Config,
      values: Record<number, number> = {},
    ) => {
      const { factory } = TelemTest.createChannels(values);
      const Base = createSynnaxWrapper({
        client: null,
        additionalRegistry: REGISTRY,
        renderContext: canvasTest.record(),
        telemFactories: [factory],
      });
      const Wrapper = ({ children }: PropsWithChildren): ReactElement => (
        <Base>
          <Lens.Provider lens={lens}>
            {children}
            <Probe />
          </Lens.Provider>
        </Base>
      );
      return renderNode(config, Wrapper);
    };

    const active = (
      name: string,
      source: z.input<typeof schematic.stateBindingZ>["source"],
    ): Config => ({
      spec: { type: "builtin", name },
      states: [{ key: "active", source }],
    });
    const local = (value: number) => ({ type: "local" as const, value });
    const live = { type: "channel" as const, key: CHANNEL };
    const command: Config["commands"] = [{ key: "activate", channel: COMMAND }];

    it.each<[string, string, number, boolean]>([
      ["an open valve", "valve", 1, false],
      ["a shut valve", "valve", 0, true],
      ["an open normally open valve", "normally_open_solenoid_valve", 0, false],
      ["a shut normally open valve", "normally_open_solenoid_valve", 1, true],
      ["a pump that is on", "pump", 1, false],
      ["a pump that is off", "pump", 0, true],
    ])("should tell the active lens about %s", async (_, name, value, faded) => {
      const { findByText } = renderLens("active", active(name, local(value)));
      await findByText(String(faded));
    });

    it("should not count a pump with only a rate as active", async () => {
      const rate = { type: "channel" as const, key: RATE_CHANNEL };
      const { findByText } = renderLens(
        "active",
        {
          spec: { type: "builtin", name: "pump" },
          states: [
            { key: "active", source: local(0) },
            { key: "rate", source: rate },
          ],
        },
        { [RATE_CHANNEL]: 40 },
      );
      await findByText("true");
    });

    it.each<[string, Lens.Key, boolean]>([
      ["keep", "controls", false],
      ["fade", "active", true],
    ])(
      "should %s a sensor with a reading under the %s lens",
      async (_, lens, faded) => {
        const { findByText } = renderLens(
          lens,
          {
            spec: { type: "builtin", name: "instrument_bubble" },
            states: [{ key: "value", source: live }],
          },
          { [CHANNEL]: 40 },
        );
        await findByText(String(faded));
      },
    );

    it("should keep a sensor whose readout hides under the controls lens", async () => {
      const { getByText } = renderLens(
        "controls",
        {
          spec: { type: "builtin", name: "instrument_bubble" },
          states: [{ key: "value", source: live }],
          readout: { hidden: true },
        },
        { [CHANNEL]: 40 },
      );
      // Data that has yet to arrive also keeps a part bright, for one second.
      await settleAfter(() => {});
      getByText("false");
    });

    it.each([
      [1, true, undefined],
      [2, false, undefined],
      [1, true, 2],
      [2, false, 2],
    ])(
      "should read %d against the default of the drawing, faded %s, node default %s",
      async (sample, faded, nodeDefault) => {
        const { key, Wrapper } = await createCustomSymbol(MARKUP, {
          states: [{ type: "enumeration", key: "active", name: "State", default: 1 }],
        });
        const { findByText } = renderNode(
          {
            spec: { type: "custom", key },
            states: [{ key: "active", source: local(sample), default: nodeDefault }],
          },
          ({ children }) => (
            <Wrapper>
              <Lens.Provider lens="active">
                {children}
                <Probe />
              </Lens.Provider>
            </Wrapper>
          ),
        );
        await findByText(String(faded));
      },
    );

    // A state away from its rest counts as active, so only an entry at rest can fade.
    it.each([
      ["keep a symbol at rest on an entry that is marked abnormal", true],
      ["fade a symbol at rest on an entry that is not", false],
    ])("should %s under the active lens", async (_, abnormal) => {
      const { factory, sources } = TelemTest.createChannels();
      const { key, client, Wrapper } = await createCustomSymbol(
        MARKUP,
        { states: [{ type: "enumeration", key: "mode", name: "Mode" }] },
        [factory],
      );
      const [channel] = await createChannels(client, 1);
      const { key: enumeration } = await createEnumeration(client, [
        createEntry("Interlock", 0, { abnormal }),
        createEntry("Ready", 1),
      ]);
      const source = { type: "channel" as const, key: channel };
      const { getByText } = renderNode(
        {
          spec: { type: "custom", key },
          states: [{ key: "mode", enumeration, source }],
        },
        ({ children }) => (
          <Wrapper>
            <Lens.Provider lens="active">
              {children}
              <Probe />
            </Lens.Provider>
          </Wrapper>
        ),
      );
      await waitFor(() => expect(sources.has(channel)).toBe(true));
      // Data that has yet to arrive also keeps a part bright, for one second.
      await settleAfter(() => sources.get(channel)?.setValue(0));
      getByText(String(!abnormal));
    });

    it("should keep a symbol with no data bright", async () => {
      const { findByText } = renderLens("active", active("valve", live));
      await findByText("false");
    });

    it.each<[string, Partial<Config>, boolean]>([
      ["keep a symbol with a command", { commands: command }, false],
      ["fade a symbol with no command", {}, true],
      ["fade a disabled symbol", { commands: command, disabled: true }, true],
    ])("should %s under the controls lens", async (_, config, faded) => {
      const base = active("valve", live);
      const { findByText } = renderLens(
        "controls",
        { ...base, ...config },
        { [CHANNEL]: 0 },
      );
      await findByText(String(faded));
    });
  });

  it("should close an open valve on a click", async () => {
    const { sinks, factory } = TelemTest.createChannels({ 5: 1 });
    const { container } = renderNode(
      {
        spec: { type: "builtin", name: "valve" },
        color: COLOR,
        states: [{ key: "active", source: { type: "channel", key: 5, command: 7 } }],
      },
      createSynnaxWrapper({
        client: null,
        additionalRegistry: REGISTRY,
        renderContext: canvasTest.record(),
        telemFactories: [factory],
      }),
    );
    const button = queryButton(container);
    assert(button != null);
    await act(async () => await vi.waitFor(() => expect(sinks.has(7)).toBe(true)));
    await vi.waitFor(() => expect(container.querySelector(OPENED)).not.toBeNull());
    fireEvent.click(button);
    await expect.poll(() => sinks.get(7)?.values).toEqual([0]);
  });

  describe("light", () => {
    const STATE = 5;
    const COMMAND = 7;
    const LIGHT = ".pluto-command-light";
    const VALVE: Config = {
      spec: { type: "builtin", name: "valve" },
      states: [
        { key: "active", source: { type: "channel", key: STATE, command: COMMAND } },
      ],
    };

    // Renders a symbol whose channels hold values, and then stops the clock.
    const renderLight = async (
      config: Config = VALVE,
      values: Record<number, number> = { [STATE]: 0, [COMMAND]: 0 },
    ) => {
      const { sinks, sources, factory } = TelemTest.createChannels(values);
      const control = createControl();
      const Base = createSynnaxWrapper({
        client: null,
        additionalRegistry: { ...REGISTRY, ...control.registry },
        renderContext: canvasTest.record(),
        telemFactories: [factory],
      });
      const Wrapper = ({ children }: PropsWithChildren): ReactElement => (
        <Base>
          <TestProvider>{children}</TestProvider>
        </Base>
      );
      const result = renderNode(config, Wrapper);
      const { container } = result;
      await act(async () => await vi.waitFor(() => assert(sinks.has(COMMAND))));
      vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
      return {
        ...result,
        control,
        configure: async (next: Config) => {
          result.rerender(nodeOf(next, Wrapper));
          await act(async () => {});
        },
        light: () => container.querySelector(LIGHT),
        badge: () => result.queryByRole("img", { name: "Not applied" }),
        press: async () => {
          const button = queryButton(container);
          assert(button != null);
          await act(async () => fireEvent.click(button));
        },
        sent: () => sinks.get(COMMAND)?.values,
        report: async (value: number, channel = STATE) =>
          await act(async () => sources.get(channel)?.setValue(value)),
        advance: async (ms: number) =>
          await act(async () => {
            await vi.advanceTimersByTimeAsync(ms);
          }),
      };
    };

    it("should go round a valve from 0.2 seconds after a press until it moves", async () => {
      const s = await renderLight();
      await s.press();
      expect(s.sent()).toEqual([1]);
      await s.advance(199);
      expect(s.light()).toBeNull();
      await s.advance(1);
      expect(s.light()).not.toBeNull();
      await s.advance(1800);
      await s.report(1);
      expect(s.light()).toBeNull();
      await s.advance(10_000);
      expect(s.badge()).toBeNull();
    });

    it("should never show for a valve that moves before 0.2 seconds", async () => {
      const s = await renderLight();
      await s.press();
      await s.advance(150);
      await s.report(1);
      await s.advance(5000);
      expect(s.light()).toBeNull();
      expect(s.badge()).toBeNull();
    });

    it("should give way to a badge after 5 seconds, until the valve moves", async () => {
      const s = await renderLight();
      await s.press();
      await s.advance(4999);
      expect(s.light()).not.toBeNull();
      expect(s.badge()).toBeNull();
      await s.advance(1);
      expect(s.light()).toBeNull();
      expect(s.badge()).not.toBeNull();
      await s.report(1);
      expect(s.badge()).toBeNull();
    });

    it("should show nothing for a command of another writer", async () => {
      const s = await renderLight();
      await s.report(1, COMMAND);
      await s.advance(10_000);
      expect(s.light()).toBeNull();
      expect(s.badge()).toBeNull();
    });

    it("should end when another command follows the press", async () => {
      const s = await renderLight();
      await s.press();
      await s.report(1, COMMAND);
      await s.advance(1000);
      expect(s.light()).not.toBeNull();
      await s.report(0, COMMAND);
      expect(s.light()).toBeNull();
      await s.advance(10_000);
      expect(s.badge()).toBeNull();
    });

    it("should end when another takes control", async () => {
      const s = await renderLight();
      await s.control.hold({ channel: COMMAND, key: SELF });
      await s.press();
      await s.advance(1000);
      expect(s.light()).not.toBeNull();
      await s.control.hold({ channel: COMMAND, key: "sequence" });
      expect(s.light()).toBeNull();
      await s.advance(10_000);
      expect(s.badge()).toBeNull();
    });

    it.each([
      ["command", { key: STATE, command: 9 }],
      ["state", { key: 9, command: COMMAND }],
    ])("should end when a person picks another %s channel", async (_, channels) => {
      const s = await renderLight();
      await s.press();
      await s.advance(5000);
      expect(s.badge()).not.toBeNull();
      await s.configure({
        ...VALVE,
        states: [{ key: "active", source: { type: "channel", ...channels } }],
      });
      expect(s.badge()).toBeNull();
      await s.advance(10_000);
      expect(s.light()).toBeNull();
      expect(s.badge()).toBeNull();
    });

    it("should show nothing for a valve that reports no state", async () => {
      const s = await renderLight({
        ...VALVE,
        states: [{ key: "active", source: { type: "channel", command: COMMAND } }],
      });
      await s.press();
      expect(s.sent()).toEqual([1]);
      await s.advance(10_000);
      expect(s.light()).toBeNull();
      expect(s.badge()).toBeNull();
    });

    it("should forget the press once the symbol leaves the screen", async () => {
      const first = await renderLight();
      await first.press();
      await first.advance(1000);
      first.unmount();
      vi.useRealTimers();
      const second = await renderLight(VALVE, { [STATE]: 0, [COMMAND]: 1 });
      await second.advance(10_000);
      expect(second.light()).toBeNull();
      expect(second.badge()).toBeNull();
    });

    it("should turn the lines of a colored valve gray, and take its color", async () => {
      const s = await renderLight({ ...VALVE, color: COLOR });
      const stroke = () => s.container.querySelector<SVGElement>(BODY)?.style.stroke;
      expect(stroke()).toBe(STROKED);
      await s.press();
      await s.advance(200);
      expect(stroke()).not.toBe(STROKED);
      const light = s.container.querySelector<SVGElement>(LIGHT);
      expect(light?.style.getPropertyValue("--pluto-symbol-color")).toBe(
        "171, 205, 239, 1",
      );
      await s.report(1);
      expect(stroke()).toBe(STROKED);
    });
  });

  it("should write a command with no state to the channel of its binding", async () => {
    const { sinks, factory } = TelemTest.createChannels();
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

  it("should take control of every command channel through one icon", async () => {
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
      name: `Pair ${id.create()}`,
      data: {
        drawing: { type: "svg", markup: MARKUP },
        states: [state("a"), state("b")],
        commands: [open("openA", "a"), open("openB", "b"), open("vent")],
      },
    });
    const control = createControl();
    const Wrapper = await createAsyncSynnaxWrapper({
      client,
      additionalRegistry: { ...symbolNode.REGISTRY, ...control.registry },
      telemFactories: [TelemTest.createChannels().factory],
    });
    const InSchematic = ({ children }: PropsWithChildren): ReactElement => (
      <Wrapper>
        <TestProvider>{children}</TestProvider>
      </Wrapper>
    );
    const [a, b, vent] = await createChannels(client, 3);
    const { container } = renderNode(
      {
        spec: { type: "custom", key },
        states: [
          { key: "a", source: { type: "channel", command: a } },
          { key: "b", source: { type: "channel", command: b } },
        ],
        commands: [{ key: "vent", channel: vent }],
      },
      InSchematic,
    );
    await control.hold({ channel: vent, key: "purge" });
    const icon = await vi.waitUntil(() =>
      container.querySelector<HTMLElement>(".pluto-control-icon"),
    );
    await click(icon);
    expect(control.takes).toEqual([{ channels: [a, b, vent], absolute: false }]);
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
        Wrapper,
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
      const { sources, factory } = TelemTest.createChannels();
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

  it("should stroke the built-in nozzle in the node color", async () => {
    const { container } = renderNode({
      spec: { type: "builtin", name: "nozzle" },
      color: COLOR,
    });
    await vi.waitFor(() =>
      expect(container.querySelector<SVGElement>("path, circle")?.style.stroke).toBe(
        STROKED,
      ),
    );
  });

  it.each([
    ["t_junction", "path.pluto--solid"],
    ["filter", 'path[fill="var(--pluto-gray-l0)"]'],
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

  it("should keep a pump at rest when only Rate is bound", async () => {
    const { container } = renderNode({
      spec: { type: "builtin", name: "pump" },
      color: COLOR,
      states: [{ key: "rate", source: { type: "local", value: 100 } }],
    });
    await vi.waitFor(() => {
      const rotor = container.querySelectorAll<SVGElement>(".pluto-pump__rotor path");
      expect(rotor.length).toBeGreaterThan(0);
      rotor.forEach((el) => expect(el.style.stroke).toBe(STROKED));
    });
  });

  it("should draw the rotor of a running pump in the theme's ink, not its node color", async () => {
    const { container } = renderNode({
      spec: { type: "builtin", name: "pump" },
      color: COLOR,
      states: [{ key: "active", source: { type: "local", value: 1 } }],
    });
    // The light theme shows the white of a running rotor as black.
    await vi.waitFor(() => {
      const rotor = container.querySelectorAll<SVGElement>(".pluto-pump__rotor path");
      expect(rotor.length).toBeGreaterThan(0);
      rotor.forEach((el) => expect(el.style.stroke).toBe("rgb(0, 0, 0)"));
    });
  });

  it("should stroke a valve in the color of its entry in a colored node", async () => {
    const client = createTestClient();
    const { key: enumeration } = await client.enumerations.create({
      name: `Colored valve ${id.create()}`,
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
      expect(container.querySelector<SVGElement>(BODY)?.style.stroke).toBe(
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
    await vi.waitFor(() => expect(container.querySelector(OPENED)).not.toBeNull());
  });

  it.each(["valve", "normally_open_solenoid_valve"])(
    "should not draw a %s with no source and no default of its own as open",
    async (name) => {
      const { container } = renderNode({
        spec: { type: "builtin", name },
        color: COLOR,
        states: [{ key: "active" }],
      });
      await vi.waitFor(() =>
        expect(container.querySelector<SVGElement>(BODY)?.style.stroke).toBe(STROKED),
      );
      expect(container.querySelector(OPENED)).toBeNull();
    },
  );

  it("should draw an unbound normally open valve at its node's default", async () => {
    const { container } = renderNode({
      spec: { type: "builtin", name: "normally_open_solenoid_valve" },
      color: COLOR,
      states: [{ key: "active", default: 0 }],
    });
    await vi.waitFor(() => expect(container.querySelector(OPENED)).not.toBeNull());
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
    expect(container.querySelector(OPENED)).toBeNull();
    await act(async () => core.advance(TimeSpan.seconds(1)));
    await vi.waitFor(() => expect(container.querySelector(OPENED)).not.toBeNull());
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
    await vi.waitFor(() => expect(container.querySelector(OPENED)).not.toBeNull());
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
    await vi.waitFor(() => expect(container.querySelector(OPENED)).not.toBeNull());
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
    expect(stale.closest(".pluto-node-indicator")).not.toBeNull();
  });

  it("should show the unknown indicator for a local value that names no entry", async () => {
    const client = createTestClient();
    const { key: enumeration } = await client.enumerations.create({
      name: `Valve ${id.create()}`,
      entries: [
        { key: "closed", value: 0, name: "Closed" },
        { key: "open", value: 1, name: "Open" },
      ],
    });
    const Wrapper = await createAsyncSynnaxWrapper({
      client,
      additionalRegistry: REGISTRY,
      renderContext: canvasTest.record(),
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

  it("should parse the markup of a valve in a frame once while its channel reads", async () => {
    const now = TimeStamp.now();
    const core = new SyntheticCore({ rate: Rate.hz(10), start: now, now });
    const [reading] = core.data;
    const parse = vi.spyOn(DOMParser.prototype, "parseFromString");
    const { container } = renderNode(
      {
        spec: { type: "builtin", name: "solenoid_valve" },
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
    await vi.waitFor(() => expect(container.querySelector("path")).not.toBeNull());
    const parsed = parse.mock.calls.length;
    await act(async () => core.advance(TimeSpan.seconds(1)));
    await vi.waitFor(() => expect(container.querySelector(OPENED)).not.toBeNull());
    expect(parse.mock.calls.length).toBe(parsed);
  });

  it("should draw a thruster inside the box it had before it drew from code", async () => {
    const { container } = renderNode({ spec: { type: "builtin", name: "thruster" } });
    const frame = await vi.waitUntil(() =>
      container.querySelector<HTMLElement>(".pluto-custom-drawing__frame"),
    );
    expect(frame.style.getPropertyValue("--pluto-custom-drawing-frame-width")).toBe(
      "64.8px",
    );
    expect(frame.style.getPropertyValue("--pluto-custom-drawing-frame-height")).toBe(
      "33.6px",
    );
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
      renderContext: canvasTest.record(),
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
    await vi.waitFor(() => expect(container.querySelector(OPENED)).not.toBeNull());
  });

  it("should draw the preview of a valve with no source in its color", async () => {
    const { container } = render(
      <LocalWrapper>
        <Node.REGISTRY.symbol.Preview
          {...schematic.symbolNodeConfigZ.parse({
            variant: "symbol",
            spec: { type: "builtin", name: "solenoid_valve" },
            color: COLOR,
          })}
        />
      </LocalWrapper>,
    );
    await vi.waitFor(() =>
      expect(container.querySelector<SVGElement>(BODY)?.style.stroke).toBe(STROKED),
    );
    expect(container.querySelector(OPENED)).toBeNull();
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

    // The control icon is hidden, as it needs the control store of a schematic.
    const renderValve = async (state: channel.Key, command: channel.Key) => {
      const Wrapper = await createAsyncSynnaxWrapper({
        client,
        additionalRegistry: REGISTRY,
        renderContext: canvasTest.record(),
        telemFactories: [],
        controlled: true,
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
      const { container, findByRole } = await renderValve(state, command);
      await findByRole("img", { name: "Deleted channel" });
      expect(queryButton(container)?.disabled).toBe(true);
    });

    it("should disable and badge a valve whose command channel was deleted", async () => {
      const [state, command] = await createChannels(client, 2);
      await client.channels.delete(command);
      const { container, findByRole } = await renderValve(state, command);
      await findByRole("img", { name: "Deleted channel" });
      expect(queryButton(container)?.disabled).toBe(true);
    });

    it("should leave a valve whose channels exist enabled and unbadged", async () => {
      const [state, command] = await createChannels(client, 2);
      const { container, queryByRole } = await renderValve(state, command);
      const button = await vi.waitUntil(() => queryButton(container));
      expect(queryByRole("img", { name: "Deleted channel" })).toBeNull();
      expect(button.disabled).toBe(false);
    });
  });
});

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

import { type channel, DataType, schematic } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Haul } from "@synnaxlabs/lyra/haul";
import { computed, renderThemed, resolve } from "@synnaxlabs/lyra/styletest";
import { box, color, id } from "@synnaxlabs/x";
import { act, fireEvent, screen } from "@testing-library/react";
import { ReactFlowProvider } from "@xyflow/react";
import type { ReactElement } from "react";
import { afterEach, assert, describe, expect, it, vi } from "vitest";
import type { z } from "zod";

import { createEntry, createEnumeration } from "@/enumeration/testutil";
import { TestProvider } from "@/schematic/control/testutil";
import { Node } from "@/schematic/node";
import { click, createControl, SELF } from "@/telem/control/parts/testutil";
import { TelemTest } from "@/telem/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { button } from "@/vis/button/aether";
import { input } from "@/vis/input/aether";
import { canvasTest } from "@/vis/render/testutil";
import { setpoint } from "@/vis/setpoint/aether";
import { stateIndicator } from "@/vis/stateIndicator/aether";
import { stringValue } from "@/vis/stringValue/aether";
import { symbolNode } from "@/vis/symbolNode/aether";
import { value } from "@/vis/value/aether";

const COMMAND = 11;
const STATE = 12;
const OTHER = 13;
const LIGHT = ".pluto-command-light";

type Config = z.input<typeof schematic.nodeConfigZ>;

interface Options {
  values?: Record<number, number>;
  texts?: Record<number, string>;
  client?: ReturnType<typeof createTestClient>;
}

// Renders a node in view mode, and then stops the clock.
const setup = async (
  config: Config,
  { values = {}, texts = {}, client }: Options = {},
) => {
  const { factory, sources, textSources } = TelemTest.createChannels(values, texts);
  const control = createControl();
  const Wrapper = await createAsyncSynnaxWrapper({
    client: client ?? null,
    additionalRegistry: {
      ...button.REGISTRY,
      ...input.REGISTRY,
      ...setpoint.REGISTRY,
      ...stateIndicator.REGISTRY,
      ...stringValue.REGISTRY,
      ...symbolNode.REGISTRY,
      ...value.REGISTRY,
      ...control.registry,
    },
    telemFactories: [factory],
    renderContext: canvasTest.record(),
  });
  const element = (config: Config): ReactElement => {
    const parsed = schematic.nodeConfigZ.parse(config);
    const Symbol = Node.REGISTRY[parsed.variant]
      .Node as typeof Node.REGISTRY.button.Node;
    return (
      <Wrapper>
        <ReactFlowProvider>
          <Haul.Provider>
            <TestProvider>
              <div className="react-flow__node" data-id="n1">
                <Symbol
                  nodeKey="n1"
                  name="XV-1"
                  selected={false}
                  onNameChange={vi.fn()}
                  onConfigChange={vi.fn()}
                  config={parsed as schematic.ButtonNodeConfig}
                />
              </div>
            </TestProvider>
          </Haul.Provider>
        </ReactFlowProvider>
      </Wrapper>
    );
  };
  const { container, unmount, rerender } = await renderThemed(element(config));
  await act(async () => {});
  return {
    container,
    unmount,
    configure: async (next: Config) => {
      await rerender(element(next));
      await act(async () => {});
    },
    control,
    find: (selector: string): Element => {
      const el = container.querySelector(selector);
      assert(el != null, `expected ${selector}`);
      return el;
    },
    light: () => container.querySelector(LIGHT),
    badge: () => screen.queryByRole("img", { name: "Not applied" }),
    receive: async (channel: number, sample: number | string) =>
      await act(async () => {
        if (typeof sample === "number") sources.get(channel)?.setValue(sample);
        else textSources.get(channel)?.setValue(sample);
      }),
    stopClock: () => vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] }),
    advance: async (ms: number) =>
      await act(async () => {
        await vi.advanceTimersByTimeAsync(ms);
      }),
  };
};

type Setup = Awaited<ReturnType<typeof setup>>;

const set = async (text: string): Promise<void> => {
  const field = screen.getByRole("textbox");
  act(() => field.focus());
  fireEvent.input(field, { target: { value: text } });
  fireEvent.keyDown(field, { key: "Enter", code: "Enter" });
  // A press on Set takes the focus from the field.
  act(() => field.blur());
  await click(screen.getByText("Set"));
};

interface Case {
  config: Config;
  options: Options;
  /** What the person sends, and what the device reports once it applies it. */
  applied: number | string;
  /** What another command sends after it. */
  other: number | string;
  send: () => Promise<void>;
}

const CHANNELS = { commandChannel: COMMAND, stateChannel: STATE };
const OFF: Options = { values: { [COMMAND]: 0, [STATE]: 0 } };

const CASES: [string, Case][] = [
  [
    "button",
    {
      config: { variant: "button", label: { text: "Purge" }, ...CHANNELS },
      options: OFF,
      applied: 1,
      other: 0,
      send: async () => await click(screen.getByText("Purge")),
    },
  ],
  [
    "setpoint",
    {
      config: { variant: "setpoint", ...CHANNELS },
      options: OFF,
      applied: 40,
      other: 0,
      send: async () => await set("40"),
    },
  ],
  [
    "text input",
    {
      config: { variant: "input", ...CHANNELS },
      options: { texts: { [COMMAND]: "SAFE", [STATE]: "SAFE" } },
      applied: "ARM",
      other: "SAFE",
      send: async () => await set("ARM"),
    },
  ],
];

describe("the wait of a control for its device", () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  describe.each(CASES)("%s", (_, { config, options, applied, other, send }) => {
    const start = async (override: Partial<Config> = {}): Promise<Setup> => {
      const s = await setup({ ...config, ...override } as Config, options);
      s.stopClock();
      return s;
    };

    it("should show from 0.2 seconds after a press until the device responds", async () => {
      const s = await start();
      await send();
      await s.advance(199);
      expect(s.light()).toBeNull();
      await s.advance(1);
      expect(s.light()).not.toBeNull();
      await s.advance(1800);
      await s.receive(STATE, applied);
      expect(s.light()).toBeNull();
      await s.advance(10_000);
      expect(s.badge()).toBeNull();
    });

    it("should never show for a response before 0.2 seconds", async () => {
      const s = await start();
      await send();
      await s.advance(150);
      await s.receive(STATE, applied);
      await s.advance(10_000);
      expect(s.light()).toBeNull();
      expect(s.badge()).toBeNull();
    });

    it("should give way to a badge after 5 seconds, until the value arrives", async () => {
      const s = await start();
      await send();
      await s.advance(5000);
      expect(s.light()).toBeNull();
      expect(s.badge()).not.toBeNull();
      await s.receive(STATE, applied);
      expect(s.badge()).toBeNull();
    });

    it("should go on without a gap for a second press, for 5 seconds more", async () => {
      const s = await start();
      await send();
      await s.advance(3000);
      const light = s.light();
      await send();
      await s.advance(4999);
      expect(s.light()).toBe(light);
      await s.advance(1);
      expect(s.badge()).not.toBeNull();
    });

    it("should not show for a command of another writer", async () => {
      const s = await start();
      await s.receive(COMMAND, applied);
      await s.advance(10_000);
      expect(s.light()).toBeNull();
      expect(s.badge()).toBeNull();
    });

    it("should end when another command follows", async () => {
      const s = await start();
      await send();
      await s.receive(COMMAND, applied);
      await s.advance(1000);
      expect(s.light()).not.toBeNull();
      await s.receive(COMMAND, other);
      expect(s.light()).toBeNull();
      await s.advance(10_000);
      expect(s.badge()).toBeNull();
    });

    it("should end when another takes control", async () => {
      const s = await start();
      await s.control.hold({ channel: COMMAND, key: SELF });
      await send();
      await s.advance(1000);
      expect(s.light()).not.toBeNull();
      await s.control.hold({ channel: COMMAND, key: "sequence" });
      expect(s.light()).toBeNull();
      await s.advance(10_000);
      expect(s.badge()).toBeNull();
    });

    it.each(["commandChannel", "stateChannel"])(
      "should end when a person picks another %s",
      async (channel) => {
        const s = await start();
        await send();
        await s.advance(5000);
        expect(s.badge()).not.toBeNull();
        await s.configure({ ...config, [channel]: OTHER });
        expect(s.badge()).toBeNull();
        await s.advance(10_000);
        expect(s.light()).toBeNull();
        expect(s.badge()).toBeNull();
      },
    );

    it("should not show without a state channel", async () => {
      const s = await start({ stateChannel: 0 });
      await send();
      await s.advance(10_000);
      expect(s.light()).toBeNull();
      expect(s.badge()).toBeNull();
    });

    it("should know nothing of a press from before it was on the screen", async () => {
      const first = await start();
      await send();
      await first.advance(1000);
      await first.unmount();
      vi.useRealTimers();
      const s = await start();
      await s.receive(COMMAND, applied);
      await s.advance(10_000);
      expect(s.light()).toBeNull();
      expect(s.badge()).toBeNull();
    });

    it("should change no size", async () => {
      const s = await start();
      const sizes = () =>
        [...s.container.querySelectorAll("button, input, .pluto-symbol-primitive")].map(
          (el) => box.construct(el),
        );
      await send();
      const before = sizes();
      await s.advance(200);
      expect(s.light()).not.toBeNull();
      expect(sizes()).toEqual(before);
    });
  });

  it("should not show for a button whose state channel is deleted", async () => {
    const client = createTestClient();
    const channels = await client.channels.create(
      ["command", "state"].map((name) => ({
        name: `${name}_${id.create()}`,
        dataType: DataType.FLOAT32,
        virtual: true,
      })),
    );
    const [commandChannel, stateChannel] = channels.map(({ key }) => key);
    await client.channels.delete(stateChannel);
    const s = await setup(
      { variant: "button", label: { text: "Purge" }, commandChannel, stateChannel },
      { client, values: { [commandChannel]: 0, [stateChannel]: 0 } },
    );
    await expect
      .poll(() => screen.queryByRole("img", { name: "Deleted channel" }))
      .not.toBeNull();
    const button = screen.getByRole("button", { name: "Purge" });
    expect(button.getAttribute("aria-disabled")).toBeNull();
    s.stopClock();
    await click(button);
    await s.advance(1000);
    expect(s.light()).toBeNull();
    await s.advance(10_000);
    expect(s.badge()).toBeNull();
  });

  it("should go round a button and not its strip", async () => {
    const [, { config, options, send }] = CASES[0];
    const s = await setup(config, options);
    s.stopClock();
    await send();
    await s.advance(200);
    expect(box.construct(s.light()!)).toEqual(box.construct(s.find("button")));
  });

  it("should show its badge beside the name of the control", async () => {
    const [, { config, options, send }] = CASES[1];
    const s = await setup(config, options);
    s.stopClock();
    await send();
    await s.advance(5000);
    expect(s.badge()?.closest(".pluto-node-indicator")).not.toBeNull();
  });

  const AMBER = { type: "fixed", value: "#ffaa00" } as const;
  const headOf = (s: Setup): string =>
    computed(s.find(`${LIGHT} .pluto--head`), "stroke");

  it("should turn the lines of a colored control gray, and take their color", async () => {
    const s = await setup({ ...CHANNELS, variant: "setpoint", fillColor: AMBER }, OFF);
    s.stopClock();
    const lines = () =>
      [".pluto-command-field__control", ".pluto-symbol-readout-tray"].map((selector) =>
        computed(s.find(selector), "border-bottom-color"),
      );
    const colored = lines();
    await set("40");
    expect(lines()).toEqual(colored);
    await s.advance(200);
    const gray = resolve("var(--pluto-gray-l6)");
    expect(lines()).toEqual([gray, gray]);
    expect(headOf(s)).toBe(colored[0]);
    await s.receive(STATE, 40);
    expect(lines()).toEqual(colored);
  });

  it("should turn the strip of a colored button gray, and contrast with its fill", async () => {
    const [, { config, options, send }] = CASES[0];
    const s = await setup({ ...config, fillColor: AMBER } as Config, options);
    s.stopClock();
    const line = () => computed(s.find(".pluto-symbol-strip"), "border-bottom-color");
    const colored = line();
    await send();
    await s.advance(200);
    expect(line()).toBe(resolve("var(--pluto-gray-l6)"));
    expect(headOf(s)).toBe(computed(s.find("button"), "color"));
    await s.receive(STATE, 1);
    expect(line()).toBe(colored);
  });

  it("should end for a number within 5% of the change, and ignore its noise", async () => {
    const s = await setup({ ...CHANNELS, variant: "setpoint" }, OFF);
    s.stopClock();
    await set("100");
    await s.advance(1000);
    await s.receive(STATE, 60);
    expect(s.light()).not.toBeNull();
    await s.receive(STATE, 96);
    expect(s.light()).toBeNull();
    await s.receive(STATE, 93);
    await s.advance(10_000);
    expect(s.light()).toBeNull();
    expect(s.badge()).toBeNull();
  });

  it("should show no badge for a number that is on its way", async () => {
    const s = await setup({ ...CHANNELS, variant: "setpoint" }, OFF);
    s.stopClock();
    await set("100");
    await s.receive(STATE, 60);
    await s.advance(5000);
    expect(s.light()).toBeNull();
    expect(s.badge()).toBeNull();
  });

  it("should go round the track of a switch", async () => {
    const s = await setup(
      {
        variant: "symbol",
        spec: { type: "builtin", name: "switch" },
        states: [
          { key: "active", source: { type: "channel", key: STATE, command: COMMAND } },
        ],
      },
      OFF,
    );
    s.stopClock();
    await click(s.find("button") as HTMLElement);
    await s.advance(200);
    const head = box.construct(s.find(`${LIGHT} .pluto--head`));
    const track = s.find(".pluto-switch-symbol__track");
    for (const side of [box.left, box.top, box.right, box.bottom])
      expect(Math.abs(side(head) - side(box.construct(track)))).toBeLessThan(1);
    const lines = track.parentElement!.querySelectorAll("rect");
    expect([...lines].map((line) => computed(line, "stroke"))).toEqual([
      resolve("var(--pluto-gray-l6)"),
    ]);
  });

  it("should wait for the option that a person set, until control or a channel goes", async () => {
    const client = createTestClient();
    const channels = await client.channels.create(
      ["command", "state"].map((name) => ({
        name: `${name}_${id.create()}`,
        dataType: DataType.FLOAT32,
        virtual: true,
      })),
    );
    const [commandChannel, stateChannel]: channel.Key[] = channels.map(
      ({ key }) => key,
    );
    const { key: enumeration } = await createEnumeration(client, [
      createEntry("Slow", 1, {
        color: { type: "fixed", value: color.construct("#ffaa00") },
      }),
      createEntry("Fast", 2),
    ]);
    const config = {
      variant: "select",
      commandChannel,
      stateChannel,
      enumeration,
    } as const;
    const values = { [commandChannel]: 1, [stateChannel]: 1 };
    const s = await setup(config, { client, values });
    const field = s.find(".pluto-command-field");
    await expect.poll(() => field.textContent).toContain("Slow");
    await click(field.querySelector(".lyra-dialog__trigger"));
    await click(await screen.findByRole("option", { name: "Fast" }));
    s.stopClock();
    await click(screen.getByText("Set"));
    await s.advance(200);
    expect(s.light()).not.toBeNull();
    await s.advance(4800);
    expect(s.badge()).not.toBeNull();
    await s.receive(stateChannel, 2);
    expect(s.badge()).toBeNull();

    await s.receive(stateChannel, 1);
    const choose = async (): Promise<void> => {
      await click(field.querySelector(".lyra-dialog__trigger"));
      await click(screen.getByRole("option", { name: "Fast" }));
      await click(screen.getByText("Set"));
      await s.advance(5000);
      expect(s.badge()).not.toBeNull();
    };
    await s.control.hold({ channel: commandChannel, key: SELF });
    await choose();
    await s.control.hold({ channel: commandChannel, key: "sequence" });
    expect(s.badge()).toBeNull();
    await s.control.hold({ channel: commandChannel, key: SELF });
    await choose();
    await s.configure({ ...config, commandChannel: stateChannel });
    expect(s.badge()).toBeNull();
  });
});

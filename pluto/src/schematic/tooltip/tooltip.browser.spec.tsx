// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, connection, DataType, schematic } from "@synnaxlabs/client";
import { createTestClient, newCalculatedChannel } from "@synnaxlabs/client/testutil";
import { treatment } from "@synnaxlabs/lyra/styletest";
import { Theming } from "@synnaxlabs/lyra/theming";
import { Tooltip as Base } from "@synnaxlabs/lyra/tooltip";
import { id, sleep, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { render, waitFor, within } from "@testing-library/react";
import type { FC, PropsWithChildren, ReactElement } from "react";
import { beforeAll, describe, expect, it } from "vitest";

import { Node } from "@/schematic/node";
import { Tooltip } from "@/schematic/tooltip";
import { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { latestSample } from "@/vis/latestSample/aether";

const client = createTestClient();

const DELAY = TimeSpan.milliseconds(50);

const ANCHOR_RECT = {
  left: 100,
  top: 100,
  right: 200,
  bottom: 140,
  width: 100,
  height: 40,
  x: 100,
  y: 100,
  toJSON: () => ({}),
} as DOMRect;

const createAnchor = (): HTMLElement => {
  const el = document.createElement("div");
  el.getBoundingClientRect = () => ANCHOR_RECT;
  document.body.appendChild(el);
  return el;
};

const createTimestamp = async (): Promise<channel.Channel> =>
  await client.channels.create({ name: id.create(), dataType: DataType.TIMESTAMP });

const createChannel = async (): Promise<channel.Channel> =>
  await client.channels.create({
    name: id.create(),
    dataType: DataType.FLOAT32,
  });

const createVirtual = async (): Promise<channel.Channel> =>
  await client.channels.create({
    name: id.create(),
    dataType: DataType.FLOAT32,
    virtual: true,
  });

const createCalculated = async (): Promise<channel.Channel> => {
  const source = await createVirtual();
  return await newCalculatedChannel(client, `return ${source.handle} * 2`);
};

const STREAM_VALUE_TYPE = telem.streamChannelValue({ channel: 0 }).type;

// The harness has no worker client, so this stands in for the remote factory and
// reports the sample times a spec sets per channel.
class StampFactory implements telem.Factory {
  type = "remote";
  private readonly stamps = new Map<channel.Key, TimeStamp>();
  private readonly sources = new Map<channel.Key, telemTest.TestSource<number>[]>();

  stamp(key: channel.Key, at: TimeStamp): void {
    this.stamps.set(key, at);
    this.sources.get(key)?.forEach((s) => {
      s.end = at;
      s.setValue(s.value().data + 1);
    });
  }

  create(spec: telem.Spec): telem.Telem | null {
    if (spec.type !== STREAM_VALUE_TYPE) return null;
    const key = spec.props.channel as channel.Key;
    const source = telemTest.source<number>(1);
    source.end = this.stamps.get(key);
    this.sources.set(key, [...(this.sources.get(key) ?? []), source]);
    return source;
  }
}

const getTooltip = (): HTMLElement | null =>
  document.querySelector<HTMLElement>(".pluto-schematic-tooltip");

const findTooltip = async (): Promise<HTMLElement> => {
  await waitFor(() => expect(getTooltip()).not.toBeNull());
  return getTooltip() as HTMLElement;
};

const labelOf = (tooltip: HTMLElement, text: string): HTMLElement =>
  within(tooltip).getByText(text);

const valueOf = (label: HTMLElement): HTMLElement =>
  label.nextElementSibling as HTMLElement;

const dividersOf = (tooltip: HTMLElement): NodeListOf<Element> =>
  tooltip.querySelectorAll(".pluto-schematic-tooltip__divider");

// Gives the panel the channels of its config, as the schematic does.
const Panel = ({
  config,
  ...rest
}: Omit<Tooltip.PanelProps, "stateChannels" | "commandChannels">): ReactElement => (
  <Tooltip.Panel
    {...rest}
    config={config}
    stateChannels={Node.channelsOf(config)}
    commandChannels={Node.useCommandChannels(config)}
  />
);

describe("Tooltip.Panel", () => {
  let Providers: FC<PropsWithChildren>;
  let stamps: StampFactory;
  beforeAll(async () => {
    stamps = new StampFactory();
    Providers = await createAsyncSynnaxWrapper({
      client,
      telemFactories: [stamps],
      additionalRegistry: latestSample.REGISTRY,
    });
  });
  const Wrapper = ({ children }: PropsWithChildren): ReactElement => (
    <Theming.Provider theme={Theming.SYNNAX_LIGHT}>
      <Providers>
        <Base.Config delay={DELAY}>{children}</Base.Config>
      </Providers>
    </Theming.Provider>
  );

  const renderTooltip = (config: Node.Config) =>
    render(<Panel anchor={createAnchor()} config={config} />, {
      wrapper: Wrapper,
    });

  describe("timing", () => {
    it("should stay hidden until the delay passes", async () => {
      renderTooltip(schematic.nodeConfigZ.parse({ variant: "readout" }));
      expect(getTooltip()).toBeNull();
      await findTooltip();
    });

    it("should reopen instantly within the warm window", async () => {
      const config = schematic.nodeConfigZ.parse({ variant: "readout" });
      const { rerender } = renderTooltip(config);
      await findTooltip();
      rerender(<div />);
      expect(getTooltip()).toBeNull();
      rerender(<Panel anchor={createAnchor()} config={config} />);
      expect(getTooltip()).not.toBeNull();
    });
  });

  describe("channel rows", () => {
    it("should name the command and state channels under their role icons", async () => {
      const [command, state] = await Promise.all([createChannel(), createChannel()]);
      renderTooltip(
        schematic.nodeConfigZ.parse({
          variant: "setpoint",
          commandChannel: command.key,
          stateChannel: state.key,
        }),
      );
      const tooltip = await findTooltip();
      const commandLabel = labelOf(tooltip, command.name);
      expect(commandLabel.querySelector(".lyra-icon--control")).not.toBeNull();
      const stateLabel = labelOf(tooltip, state.name);
      expect(stateLabel.querySelector(".lyra-icon--channel")).not.toBeNull();
      expect(within(tooltip).getAllByText("f32")).toHaveLength(2);
    });

    it("should name only the channels that a built-in symbol uses", async () => {
      const [state, command, unused] = await Promise.all([
        createChannel(),
        createChannel(),
        createChannel(),
      ]);
      stamps.stamp(state.key, TimeStamp.now());
      renderTooltip(
        Node.createConfig({
          variant: "symbol",
          spec: { type: "builtin", name: "valve" },
          states: [
            {
              key: "active",
              source: { type: "channel", key: state.key, command: command.key },
            },
          ],
          commands: [{ key: "reset", channel: unused.key }],
        }),
      );
      const tooltip = await findTooltip();
      const icon = (ch: channel.Channel, name: string) =>
        labelOf(tooltip, ch.name).querySelector(`.lyra-icon--${name}`);
      expect(icon(state, "channel")).not.toBeNull();
      expect(icon(command, "control")).not.toBeNull();
      expect(within(tooltip).queryByText(unused.name)).toBeNull();
      await waitFor(() =>
        expect(within(tooltip).getByText("Sample age")).not.toBeNull(),
      );
    });

    it("should name the channel of a command that has no state", async () => {
      const vent = await createChannel();
      const { key } = await client.schematics.symbols.create({
        name: id.create(),
        data: {
          drawing: {
            type: "svg",
            markup: '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 9 9" />',
          },
          commands: [{ key: "vent", name: "Vent", value: { type: "fixed", value: 1 } }],
        },
      });
      renderTooltip(
        Node.createConfig({
          variant: "symbol",
          spec: { type: "custom", key },
          commands: [{ key: "vent", channel: vent.key }],
        }),
      );
      const tooltip = await findTooltip();
      const label = await within(tooltip).findByText(vent.name);
      expect(label.querySelector(".lyra-icon--control")).not.toBeNull();
    });

    it("should mark a deleted channel under its role icon", async () => {
      const [command, state] = await Promise.all([createChannel(), createChannel()]);
      await client.channels.delete(state.key);
      renderTooltip(
        schematic.nodeConfigZ.parse({
          variant: "setpoint",
          commandChannel: command.key,
          stateChannel: state.key,
        }),
      );
      const tooltip = await findTooltip();
      const deleted = labelOf(tooltip, "Deleted channel");
      expect(deleted.querySelector(".lyra-icon--channel")).not.toBeNull();
      expect(within(tooltip).getByText(command.name)).not.toBeNull();
    });

    it("should stay hidden until the channel names have loaded", async () => {
      const ch = await createChannel();
      renderTooltip(Node.createConfig({ variant: "readout", channel: ch.key }));
      const tooltip = await findTooltip();
      expect(within(tooltip).getByText(ch.name)).not.toBeNull();
      expect(within(tooltip).queryByText(String(ch.key))).toBeNull();
    });

    it("should show the tooltip when no channel is set", async () => {
      renderTooltip(Node.createConfig({ variant: "readout" }));
      const tooltip = await findTooltip();
      expect(tooltip.querySelector(".lyra-icon--channel")).toBeNull();
      expect(within(tooltip).getByText("Stale timeout")).not.toBeNull();
    });

    it("should show a plain channel without a kind icon", async () => {
      const ch = await createChannel();
      renderTooltip(Node.createConfig({ variant: "readout", channel: ch.key }));
      const tooltip = await findTooltip();
      const value = valueOf(labelOf(tooltip, ch.name));
      expect(value.textContent).toEqual("f32");
      expect(value.querySelector(".lyra-icon")).toBeNull();
    });

    it("should show a timestamp channel without a kind icon", async () => {
      const ch = await client.channels.create({
        name: id.create(),
        dataType: DataType.TIMESTAMP,
      });
      renderTooltip(Node.createConfig({ variant: "readout", channel: ch.key }));
      const tooltip = await findTooltip();
      const value = valueOf(labelOf(tooltip, ch.name));
      expect(value.querySelector(".lyra-icon")).toBeNull();
    });

    it("should mark a calculated channel with the calculation icon", async () => {
      const calc = await createCalculated();
      renderTooltip(Node.createConfig({ variant: "readout", channel: calc.key }));
      const tooltip = await findTooltip();
      const value = valueOf(labelOf(tooltip, calc.name));
      expect(value.querySelector(".lyra-icon--calculation")).not.toBeNull();
    });

    it("should mark a virtual channel with the virtual icon", async () => {
      const virtual = await createVirtual();
      renderTooltip(Node.createConfig({ variant: "readout", channel: virtual.key }));
      const tooltip = await findTooltip();
      const value = valueOf(labelOf(tooltip, virtual.name));
      expect(value.querySelector(".lyra-icon--virtual")).not.toBeNull();
    });
  });

  describe("field rows", () => {
    it("should label fields in sentence case with their units", async () => {
      renderTooltip(
        schematic.nodeConfigZ.parse({
          variant: "setpoint",
          onClickDelay: TimeSpan.milliseconds(250).nanoseconds,
        }),
      );
      const tooltip = await findTooltip();
      expect(within(tooltip).getByText("On click delay")).not.toBeNull();
      expect(within(tooltip).getByText("250ms")).not.toBeNull();
    });

    it("should draw channels, data types, and settings in the text font", async () => {
      const ch = await createChannel();
      renderTooltip(Node.createConfig({ variant: "readout", channel: ch.key }));
      const tooltip = await findTooltip();
      for (const text of [ch.name, "f32", "30s"])
        expect(treatment(within(tooltip).getByText(text)), text).toBe("prose");
    });

    it("should hide a zero click delay", async () => {
      renderTooltip(schematic.nodeConfigZ.parse({ variant: "button" }));
      const tooltip = await findTooltip();
      expect(within(tooltip).queryByText("On click delay")).toBeNull();
    });

    it("should show a button's mode", async () => {
      renderTooltip(Node.createConfig({ variant: "button" }));
      const tooltip = await findTooltip();
      expect(within(tooltip).getByText("Mode")).not.toBeNull();
      expect(within(tooltip).getByText("fire")).not.toBeNull();
    });

    it.each<[Node.Variant, string[]]>([
      ["button", ["Mode"]],
      ["readout", ["Stale timeout"]],
      ["scale", ["Stale timeout"]],
      ["tank", ["Stale timeout"]],
    ])("should show the %s rows in order", async (variant, labels) => {
      renderTooltip(schematic.nodeConfigZ.parse({ variant }));
      const tooltip = await findTooltip();
      const rendered = within(tooltip)
        .getAllByRole("term")
        .map((el) => el.textContent);
      expect(rendered).toEqual(labels);
    });

    it.each<Node.Variant>(["button", "setpoint", "input", "select"])(
      "should show when the state of a %s goes stale",
      async (variant) => {
        const { key: stateChannel } = await createChannel();
        renderTooltip(schematic.nodeConfigZ.parse({ variant, stateChannel }));
        const tooltip = await findTooltip();
        expect(valueOf(labelOf(tooltip, "Stale timeout")).textContent).toBe("30s");
      },
    );

    it.each<Node.Variant>([
      "setpoint",
      "input",
      "select",
      "box",
      "circle",
      "group_box",
    ])("should render nothing for a %s, which has no rows", async (variant) => {
      renderTooltip(schematic.nodeConfigZ.parse({ variant }));
      await sleep.sleep(TimeSpan.milliseconds(DELAY.milliseconds * 3));
      expect(getTooltip()).toBeNull();
    });
  });

  describe("sample age row", () => {
    const LABEL = "Sample age";
    const findRowValue = async (tooltip: HTMLElement): Promise<string | null> => {
      await waitFor(() =>
        expect(valueOf(labelOf(tooltip, LABEL)).textContent).not.toEqual(""),
      );
      return valueOf(labelOf(tooltip, LABEL)).textContent;
    };

    it("should label the row under the time icon", async () => {
      const ch = await createChannel();
      stamps.stamp(ch.key, TimeStamp.now());
      renderTooltip(Node.createConfig({ variant: "readout", channel: ch.key }));
      const tooltip = await findTooltip();
      await findRowValue(tooltip);
      const label = labelOf(tooltip, LABEL);
      expect(label.querySelector(".lyra-icon--time-outline")).not.toBeNull();
    });

    it("should close the tooltip in its own section", async () => {
      const ch = await createChannel();
      stamps.stamp(ch.key, TimeStamp.now());
      renderTooltip(Node.createConfig({ variant: "readout", channel: ch.key }));
      const tooltip = await findTooltip();
      await findRowValue(tooltip);
      const last = tooltip.lastElementChild as HTMLElement;
      expect(last.contains(labelOf(tooltip, LABEL))).toBe(true);
      expect(last.previousElementSibling).toEqual(dividersOf(tooltip)[1]);
    });

    it("should hide the row and its divider until a sample is known", async () => {
      const ch = await createChannel();
      renderTooltip(Node.createConfig({ variant: "readout", channel: ch.key }));
      const tooltip = await findTooltip();
      expect(within(tooltip).queryByText(LABEL)).toBeNull();
      expect(dividersOf(tooltip)).toHaveLength(1);
      stamps.stamp(ch.key, TimeStamp.now().sub(TimeSpan.hours(2).add(TimeSpan.SECOND)));
      expect(await findRowValue(tooltip)).toEqual("2h");
      expect(dividersOf(tooltip)).toHaveLength(2);
    });

    it("should show the time since the newest sample", async () => {
      const ch = await createChannel();
      stamps.stamp(ch.key, TimeStamp.now().sub(TimeSpan.hours(2)));
      renderTooltip(Node.createConfig({ variant: "readout", channel: ch.key }));
      const tooltip = await findTooltip();
      expect(await findRowValue(tooltip)).toEqual("2h");
    });

    it("should draw the age with tabular digits", async () => {
      const ch = await createChannel();
      stamps.stamp(ch.key, TimeStamp.now().sub(TimeSpan.hours(2)));
      renderTooltip(Node.createConfig({ variant: "readout", channel: ch.key }));
      const tooltip = await findTooltip();
      await findRowValue(tooltip);
      expect(treatment(within(tooltip).getByText("2h"))).toBe("numeric");
    });

    it("should remove the clock skew from the age", async () => {
      // Ten minutes of skew would otherwise read as "2h 10min".
      const clockSkew = TimeSpan.minutes(10);
      const connectionStatus: connection.Status = {
        ...connection.DEFAULT_STATUS,
        variant: "success",
        details: { ...connection.DEFAULT_STATUS.details, clockSkew },
      };
      const Skewed = await createAsyncSynnaxWrapper({
        client,
        telemFactories: [stamps],
        additionalRegistry: latestSample.REGISTRY,
        connectionStatus,
      });
      const ch = await createChannel();
      stamps.stamp(ch.key, TimeStamp.now().sub(clockSkew).sub(TimeSpan.hours(2)));
      render(
        <Panel
          anchor={createAnchor()}
          config={Node.createConfig({ variant: "readout", channel: ch.key })}
        />,
        {
          wrapper: ({ children }) => (
            <Skewed>
              <Base.Config delay={DELAY}>{children}</Base.Config>
            </Skewed>
          ),
        },
      );
      const tooltip = await findTooltip();
      expect(await findRowValue(tooltip)).toEqual("2h");
    });

    it("should follow a sample that arrives while open", async () => {
      const ch = await createChannel();
      renderTooltip(Node.createConfig({ variant: "readout", channel: ch.key }));
      const tooltip = await findTooltip();
      // The row's clock ticks once a second, so the stamp sits past the hour mark.
      stamps.stamp(ch.key, TimeStamp.now().sub(TimeSpan.hours(1).add(TimeSpan.SECOND)));
      expect(await findRowValue(tooltip)).toEqual("1h");
    });

    it("should show one row for a valve with two channels", async () => {
      const [command, state] = await Promise.all([createChannel(), createChannel()]);
      stamps.stamp(command.key, TimeStamp.now());
      stamps.stamp(state.key, TimeStamp.now());
      renderTooltip(
        schematic.nodeConfigZ.parse({
          variant: "setpoint",
          commandChannel: command.key,
          stateChannel: state.key,
        }),
      );
      const tooltip = await findTooltip();
      await findRowValue(tooltip);
      expect(within(tooltip).getAllByText(LABEL)).toHaveLength(1);
    });

    it("should follow the state channel before the command channel", async () => {
      const [command, state] = await Promise.all([createChannel(), createChannel()]);
      stamps.stamp(command.key, TimeStamp.now().sub(TimeSpan.hours(1)));
      stamps.stamp(state.key, TimeStamp.now().sub(TimeSpan.hours(2)));
      renderTooltip(
        schematic.nodeConfigZ.parse({
          variant: "setpoint",
          commandChannel: command.key,
          stateChannel: state.key,
        }),
      );
      const tooltip = await findTooltip();
      expect(await findRowValue(tooltip)).toEqual("2h");
    });

    it("should fall back to the command channel", async () => {
      const command = await createChannel();
      stamps.stamp(
        command.key,
        TimeStamp.now().sub(TimeSpan.hours(1).add(TimeSpan.SECOND)),
      );
      renderTooltip(
        schematic.nodeConfigZ.parse({
          variant: "setpoint",
          commandChannel: command.key,
        }),
      );
      const tooltip = await findTooltip();
      expect(await findRowValue(tooltip)).toEqual("1h");
    });

    it.each<[string, () => Promise<channel.Channel>]>([
      ["a timestamp", createTimestamp],
      ["a virtual", createVirtual],
      ["a calculated", createCalculated],
    ])("should show the row for %s channel", async (_, create) => {
      const ch = await create();
      stamps.stamp(ch.key, TimeStamp.now().sub(TimeSpan.hours(1).add(TimeSpan.SECOND)));
      renderTooltip(Node.createConfig({ variant: "readout", channel: ch.key }));
      const tooltip = await findTooltip();
      expect(await findRowValue(tooltip)).toEqual("1h");
    });

    it("should omit the row when no channel is set", async () => {
      renderTooltip(Node.createConfig({ variant: "readout" }));
      const tooltip = await findTooltip();
      expect(within(tooltip).queryByText(LABEL)).toBeNull();
    });

    describe("config changes while open", () => {
      const createSampled = async (): Promise<channel.Channel> => {
        const ch = await createChannel();
        stamps.stamp(ch.key, TimeStamp.now());
        return ch;
      };

      // Cached, so a swap re-renders the open tooltip instead of remounting it.
      const createCached = async (): Promise<channel.Channel> => {
        const ch = await createChannel();
        await client.channels.retrieve(ch.key);
        return ch;
      };

      const renderSwappable = async (config: Node.Config) => {
        const anchor = createAnchor();
        const { rerender } = render(<Panel anchor={anchor} config={config} />, {
          wrapper: Wrapper,
        });
        const tooltip = await findTooltip();
        await findRowValue(tooltip);
        const label = labelOf(tooltip, LABEL);
        const swap = (next: Node.Config): void => {
          rerender(<Panel anchor={anchor} config={next} />);
          expect(getTooltip()).toBe(tooltip);
        };
        return { tooltip, label, swap };
      };

      it("should follow a new channel", async () => {
        const [a, b] = await Promise.all([createSampled(), createCached()]);
        const { tooltip, label, swap } = await renderSwappable(
          Node.createConfig({ variant: "readout", channel: a.key }),
        );
        swap(Node.createConfig({ variant: "readout", channel: b.key }));
        expect(label.isConnected).toBe(false);
        stamps.stamp(
          b.key,
          TimeStamp.now().sub(TimeSpan.hours(2).add(TimeSpan.SECOND)),
        );
        expect(await findRowValue(tooltip)).toEqual("2h");
      });

      it("should follow a state channel added to a command-only valve", async () => {
        const [command, state] = await Promise.all([createSampled(), createCached()]);
        const { tooltip, label, swap } = await renderSwappable(
          schematic.nodeConfigZ.parse({
            variant: "setpoint",
            commandChannel: command.key,
          }),
        );
        swap(
          schematic.nodeConfigZ.parse({
            variant: "setpoint",
            commandChannel: command.key,
            stateChannel: state.key,
          }),
        );
        expect(label.isConnected).toBe(false);
        stamps.stamp(
          state.key,
          TimeStamp.now().sub(TimeSpan.hours(2).add(TimeSpan.SECOND)),
        );
        expect(await findRowValue(tooltip)).toEqual("2h");
      });

      it("should keep the row when only another field changes", async () => {
        const a = await createSampled();
        const { tooltip, label, swap } = await renderSwappable(
          Node.createConfig({ variant: "readout", channel: a.key }),
        );
        swap(
          Node.createConfig({
            variant: "readout",
            channel: a.key,
            stalenessTimeout: TimeSpan.seconds(10).nanoseconds,
          }),
        );
        expect(labelOf(tooltip, LABEL)).toBe(label);
        expect(valueOf(label).textContent).not.toEqual("");
      });

      it("should drop the row when the channel is cleared", async () => {
        const a = await createSampled();
        const { tooltip, swap } = await renderSwappable(
          Node.createConfig({ variant: "readout", channel: a.key }),
        );
        swap(Node.createConfig({ variant: "readout" }));
        expect(within(tooltip).queryByText(LABEL)).toBeNull();
      });
    });
  });

  describe("header", () => {
    const renderHeader = (config: Node.Config, deletedExplained = false) =>
      render(
        <Panel
          anchor={createAnchor()}
          config={config}
          header={<p>The reason</p>}
          deletedExplained={deletedExplained}
        />,
        { wrapper: Wrapper },
      );

    it("should show above the rows with a divider between", async () => {
      renderHeader(Node.createConfig({ variant: "readout" }));
      const tooltip = await findTooltip();
      expect(tooltip.firstElementChild?.textContent).toEqual("The reason");
      expect(dividersOf(tooltip)).toHaveLength(1);
    });

    it("should wait for no channel", async () => {
      const ch = await createChannel();
      renderHeader(Node.createConfig({ variant: "readout", channel: ch.key }));
      const tooltip = await findTooltip();
      expect(tooltip.textContent).toContain("The reason");
      await waitFor(() => expect(tooltip.textContent).toContain(ch.name));
    });

    it("should show alone when it says that the symbol's one channel is deleted", async () => {
      const ch = await createChannel();
      await client.channels.delete(ch.key);
      renderHeader(Node.createConfig({ variant: "readout", channel: ch.key }), true);
      const tooltip = await findTooltip();
      await waitFor(() => expect(tooltip.textContent).toBe("The reason"));
    });

    it("should still say which of two channels is deleted", async () => {
      const [command, state] = await Promise.all([createChannel(), createChannel()]);
      await client.channels.delete(state.key);
      renderHeader(
        schematic.nodeConfigZ.parse({
          variant: "setpoint",
          commandChannel: command.key,
          stateChannel: state.key,
        }),
        true,
      );
      const tooltip = await findTooltip();
      await within(tooltip).findByText(command.name);
      const deleted = labelOf(tooltip, "Deleted channel");
      expect(deleted.querySelector(".lyra-icon--channel")).not.toBeNull();
    });
  });

  describe("dividers", () => {
    it("should divide channel rows, field rows, and the sample age row", async () => {
      const ch = await createChannel();
      stamps.stamp(ch.key, TimeStamp.now());
      renderTooltip(Node.createConfig({ variant: "readout", channel: ch.key }));
      const tooltip = await findTooltip();
      await waitFor(() => expect(dividersOf(tooltip)).toHaveLength(2));
    });

    it("should omit the divider when there are no channel rows", async () => {
      renderTooltip(Node.createConfig({ variant: "readout" }));
      const tooltip = await findTooltip();
      expect(dividersOf(tooltip)).toHaveLength(0);
    });
  });
});

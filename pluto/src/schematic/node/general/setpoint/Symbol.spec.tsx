// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, schematic } from "@synnaxlabs/client";
import { createTestClient, SyntheticCore } from "@synnaxlabs/client/testutil";
import { id, Rate, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { act, within } from "@testing-library/react";
import type { ReactElement } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";

import type { aether } from "@/aether/aether";
import { readoutTag, renderNode } from "@/schematic/node/fieldtest";
import { Setpoint } from "@/schematic/node/general/setpoint";
import { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";
import { control } from "@/telem/control/aether";
import { createAsyncSynnaxWrapper, createSynnaxWrapper } from "@/testutil";
import { canvasTest } from "@/vis/render/testutil";
import { setpoint } from "@/vis/setpoint/aether";
import { stalenessTest } from "@/vis/staleness/aether/testutil";
import { value } from "@/vis/value/aether";

const NODE_KEY = "s1";

const Wrapper = createSynnaxWrapper({
  client: null,
  additionalRegistry: { ...value.REGISTRY, ...setpoint.REGISTRY },
  telemFactories: [new telemTest.TestFactory()],
  controlled: true,
  renderContext: canvasTest.record(),
});

const createNode = (
  config: Partial<schematic.SetpointNodeConfig> = {},
): ReactElement => (
  <Setpoint.spec.Node
    nodeKey={NODE_KEY}
    selected={false}
    name=""
    onNameChange={vi.fn()}
    onConfigChange={vi.fn()}
    config={schematic.setpointNodeConfigZ.parse({
      variant: "setpoint",
      stateChannel: 7,
      ...config,
    })}
  />
);

describe("Setpoint.Symbol", () => {
  it("should size the readout from the field's size", async () => {
    expect(await readoutTag(Wrapper, createNode({ size: "medium" }))).toBe("P");
    expect(await readoutTag(Wrapper, createNode({ size: "large" }))).toBe("H4");
  });

  // A setpoint with no data stays blank, as a readout with no data does not.
  it("should send an empty placeholder to its readback", async () => {
    const placeholders: string[] = [];
    class Probe extends value.Value {
      override afterUpdate(ctx: aether.Context): void {
        super.afterUpdate(ctx);
        placeholders.push(this.state.placeholder);
      }
    }
    const ProbeWrapper = createSynnaxWrapper({
      client: null,
      additionalRegistry: { [value.Value.TYPE]: Probe, ...setpoint.REGISTRY },
      telemFactories: [new telemTest.TestFactory()],
      controlled: true,
      renderContext: canvasTest.record(),
    });
    await act(async () => {
      renderNode(ProbeWrapper, createNode());
    });
    await vi.waitFor(() => expect(placeholders.length).toBeGreaterThan(0));
    expect(new Set(placeholders)).toEqual(new Set([""]));
  });

  it("should show a float32 command as the number that a person sent", async () => {
    const now = TimeStamp.now();
    const core = new SyntheticCore({ rate: Rate.hz(10), start: now, now });
    const [{ key: commandChannel }] = core.data;
    const FeedWrapper = createSynnaxWrapper({
      client: null,
      additionalRegistry: { ...value.REGISTRY, ...setpoint.REGISTRY },
      telemFactories: [telemTest.createRemoteFactory(core)],
      controlled: true,
      renderContext: canvasTest.record(),
    });
    const { getByRole } = renderNode(FeedWrapper, createNode({ commandChannel }));
    await act(
      async () =>
        await vi.waitFor(() => expect(core.streams(commandChannel)).toBe(true)),
    );
    await act(async () => core.advance(TimeSpan.SECOND));
    const [sent] = core.readLatest([commandChannel], 1).get(commandChannel).series;
    const field = getByRole("textbox");
    await vi.waitFor(() => expect(field).toHaveProperty("value", sent.asString(-1)));
    expect(sent.asString(-1)).not.toBe(String(sent.at(-1)));
  });

  it.each([
    ["its own unit", "bar", "bar"],
    ["the unit of its channel when it names none", "", "psi"],
    ["the unit of its channel when its own does not convert", "°C", "psi"],
  ])("should show and send its command in %s", async (_, units, expected) => {
    const client = createTestClient();
    const { key: channel } = await client.channels.create({
      name: id.create(),
      dataType: DataType.FLOAT64,
      virtual: true,
      unit: "psi",
    });
    let field: Pick<setpoint.Setpoint["state"], "sink" | "source"> | undefined;
    let readback: telem.Spec | undefined;
    class FieldProbe extends setpoint.Setpoint {
      override afterUpdate(ctx: aether.Context): void {
        super.afterUpdate(ctx);
        field = this.state;
      }
    }
    class ReadbackProbe extends value.Value {
      override afterUpdate(ctx: aether.Context): void {
        super.afterUpdate(ctx);
        readback = this.state.telem;
      }
    }
    const UnitWrapper = await createAsyncSynnaxWrapper({
      client,
      additionalRegistry: {
        [value.Value.TYPE]: ReadbackProbe,
        [setpoint.Setpoint.TYPE]: FieldProbe,
      },
      telemFactories: [new telemTest.TestFactory()],
      controlled: true,
      renderContext: canvasTest.record(),
    });
    const { findAllByText } = renderNode(
      UnitWrapper,
      <Setpoint.spec.Node
        nodeKey={NODE_KEY}
        selected={false}
        name=""
        onNameChange={vi.fn()}
        onConfigChange={vi.fn()}
        config={schematic.setpointNodeConfigZ.parse({
          variant: "setpoint",
          commandChannel: channel,
          stateChannel: channel,
          units,
        })}
      />,
    );
    const source = telem.streamChannelValue({ channel, units: expected });
    await vi.waitFor(() => {
      expect(field?.sink).toEqual(
        control.setChannelValue({ channel, units: expected }),
      );
      expect(field?.source).toEqual(
        telem.streamChannelValue({ channel, units: expected, shortest: true }),
      );
      expect(readback).toEqual(source);
    });
    expect((await findAllByText(expected)).length).toBeGreaterThan(0);
  });
});

const StaleWrapper = createSynnaxWrapper({
  client: null,
  additionalRegistry: {
    ...setpoint.REGISTRY,
    ...stalenessTest.createRegistry(value.Value.TYPE, value.Value.z),
  },
  telemFactories: [new telemTest.TestFactory()],
  controlled: true,
  renderContext: canvasTest.record(),
});

describe("Setpoint.Symbol staleness", () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it("should show the stale indicator beside its body without a name", async () => {
    const { findByRole } = renderNode(StaleWrapper, createNode());
    const indicator = await findByRole("img", { name: "Stale" });
    expect(
      indicator.closest(".pluto-drag-handle > .pluto-node-indicator"),
    ).not.toBeNull();
  });

  // The readback beside it reads a channel that sends, so the state channel is the only
  // difference.
  it("should never show the stale indicator with no state channel", async () => {
    // A number streams only while it has room, and jsdom lays nothing out.
    vi.spyOn(HTMLElement.prototype, "offsetWidth", "get").mockReturnValue(80);
    vi.spyOn(Element.prototype, "clientWidth", "get").mockReturnValue(80);
    vi.spyOn(Element.prototype, "clientHeight", "get").mockReturnValue(20);
    vi.spyOn(Element.prototype, "getBoundingClientRect").mockReturnValue(
      new DOMRect(0, 0, 80, 20),
    );
    // Fakes only the sweep's clock, so React and the worker still run on real timers.
    vi.useFakeTimers({ toFake: ["setInterval", "clearInterval", "performance"] });
    // Stamps every sample a minute ago, so a readback is stale once one arrives.
    const now = TimeStamp.now().sub(TimeSpan.minutes(1));
    const core = new SyntheticCore({ rate: Rate.hz(10), start: now, now });
    const FeedWrapper = createSynnaxWrapper({
      client: null,
      additionalRegistry: { ...value.REGISTRY, ...setpoint.REGISTRY },
      telemFactories: [telemTest.createRemoteFactory(core)],
      controlled: true,
      renderContext: canvasTest.record(),
    });
    const node = (nodeKey: string, stateChannel: channel.Key): ReactElement => (
      <div data-testid={nodeKey}>
        <Setpoint.spec.Node
          nodeKey={nodeKey}
          selected={false}
          name=""
          onNameChange={vi.fn()}
          onConfigChange={vi.fn()}
          config={schematic.setpointNodeConfigZ.parse({
            variant: "setpoint",
            stateChannel,
          })}
        />
      </div>
    );
    const [reading] = core.data;
    const { getByTestId } = renderNode(
      FeedWrapper,
      <>
        {node("reading", reading.key)}
        {node("idle", 0)}
      </>,
    );
    await act(
      async () => await vi.waitFor(() => expect(core.streams(reading.key)).toBe(true)),
    );
    await act(async () => core.advance(TimeSpan.seconds(1)));
    await within(getByTestId("reading")).findByRole("img", { name: "Stale" });
    await act(async () => {
      vi.advanceTimersByTime(TimeSpan.minutes(1).milliseconds);
    });
    expect(
      within(getByTestId("idle")).queryByRole("img", { name: "Stale" }),
    ).toBeNull();
  });
});

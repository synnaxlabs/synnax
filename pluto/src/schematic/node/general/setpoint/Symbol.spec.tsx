// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, schematic } from "@synnaxlabs/client";
import { SyntheticCore } from "@synnaxlabs/client/testutil";
import { Rate, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { act, within } from "@testing-library/react";
import type { ReactElement } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";

import type { aether } from "@/aether/aether";
import { readoutTag, renderNode } from "@/schematic/node/fieldtest";
import { Setpoint } from "@/schematic/node/general/setpoint";
import { telemTest } from "@/telem/aether/testutil";
import { createSynnaxWrapper } from "@/testutil";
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

describe("Setpoint.Symbol number", () => {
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
    await act(async () => core.advance(TimeSpan.seconds(1)));
    const [sent] = core.readLatest([commandChannel], 1).get(commandChannel).series;
    await vi.waitFor(() =>
      expect(getByRole<HTMLInputElement>("textbox").value).toBe(sent.asString(-1)),
    );
    expect(sent.asString(-1)).not.toBe(String(sent.at(-1)));
  });
});

describe("Setpoint.Symbol staleness", () => {
  afterEach(() => vi.useRealTimers());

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

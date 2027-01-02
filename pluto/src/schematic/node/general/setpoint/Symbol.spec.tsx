// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, schematic } from "@synnaxlabs/client";
import { createTestClient, SyntheticCore } from "@synnaxlabs/client/testutil";
import { id, Rate, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { act } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";

import type { aether } from "@/aether/aether";
import { readoutTag, renderNode } from "@/schematic/node/fieldtest";
import { Setpoint } from "@/schematic/node/general/setpoint";
import { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";
import { control } from "@/telem/control/aether";
import { createAsyncSynnaxWrapper, createSynnaxWrapper } from "@/testutil";
import { readout } from "@/vis/readout/aether";
import { canvasTest } from "@/vis/render/testutil";
import { setpoint } from "@/vis/setpoint/aether";
import { stalenessTest } from "@/vis/staleness/aether/testutil";

const NODE_KEY = "s1";

const Wrapper = createSynnaxWrapper({
  client: null,
  additionalRegistry: { ...readout.REGISTRY, ...setpoint.REGISTRY },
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

  // With no data the reported value stays blank, as a readout does not.
  it("should send an empty placeholder to its readback", async () => {
    const placeholders: string[] = [];
    class Probe extends readout.Numeric {
      override afterUpdate(ctx: aether.Context): void {
        super.afterUpdate(ctx);
        placeholders.push(this.state.placeholder);
      }
    }
    const ProbeWrapper = createSynnaxWrapper({
      client: null,
      additionalRegistry: { [readout.Numeric.TYPE]: Probe, ...setpoint.REGISTRY },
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
      additionalRegistry: { ...readout.REGISTRY, ...setpoint.REGISTRY },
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
    class ReadbackProbe extends readout.Numeric {
      override afterUpdate(ctx: aether.Context): void {
        super.afterUpdate(ctx);
        readback = this.state.telem;
      }
    }
    const UnitWrapper = await createAsyncSynnaxWrapper({
      client,
      additionalRegistry: {
        [readout.Numeric.TYPE]: ReadbackProbe,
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
    ...stalenessTest.createRegistry(readout.Numeric.TYPE, readout.Numeric.z),
  },
  telemFactories: [new telemTest.TestFactory()],
  controlled: true,
  renderContext: canvasTest.record(),
});

describe("Setpoint.Symbol staleness", () => {
  it("should show the stale indicator beside its body without a name", async () => {
    const { findByRole } = renderNode(StaleWrapper, createNode());
    const indicator = await findByRole("img", { name: "Stale" });
    expect(
      indicator.closest(".pluto-drag-handle > .pluto-node-indicator"),
    ).not.toBeNull();
  });
});

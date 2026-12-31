// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import {
  createTestClient,
  newVirtualChannel,
  SyntheticCore,
} from "@synnaxlabs/client/testutil";
import type { Component } from "@synnaxlabs/lyra/component";
import { Rate, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { waitFor } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";

import { createEntry, createEnumeration } from "@/enumeration/testutil";
import { Lens } from "@/schematic/lens";
import { fakeRest, settleAfter } from "@/schematic/lens/testutil";
import { readoutTag, renderNode } from "@/schematic/node/fieldtest";
import { Select } from "@/schematic/node/general/select";
import { telemTest } from "@/telem/aether/testutil";
import { TelemTest } from "@/telem/testutil";
import { createAsyncSynnaxWrapper, createSynnaxWrapper } from "@/testutil";
import { canvasTest } from "@/vis/render/testutil";
import { setpoint } from "@/vis/setpoint/aether";
import { stalenessTest } from "@/vis/staleness/aether/testutil";
import { stateIndicator } from "@/vis/stateIndicator/aether";

const NODE_KEY = "c1";

const Wrapper = createSynnaxWrapper({
  client: null,
  additionalRegistry: { ...stateIndicator.REGISTRY, ...setpoint.REGISTRY },
  telemFactories: [new telemTest.TestFactory()],
  controlled: true,
  renderContext: canvasTest.record(),
});

const createNode = (
  size?: Component.Size,
  config: Partial<schematic.SelectNodeConfig> = {},
): ReactElement => (
  <Select.spec.Node
    nodeKey={NODE_KEY}
    selected={false}
    name=""
    onNameChange={vi.fn()}
    onConfigChange={vi.fn()}
    config={schematic.selectNodeConfigZ.parse({
      variant: "select",
      stateChannel: 7,
      size,
      ...config,
    })}
  />
);

describe("Select.Symbol", () => {
  it("should size the readout from the field's size", async () => {
    expect(await readoutTag(Wrapper, createNode("medium"))).toBe("P");
    expect(await readoutTag(Wrapper, createNode("large"))).toBe("H4");
  });
});

const StaleWrapper = createSynnaxWrapper({
  client: null,
  additionalRegistry: {
    ...setpoint.REGISTRY,
    ...stalenessTest.createRegistry(
      stateIndicator.StateIndicator.TYPE,
      stateIndicator.stateZ,
    ),
  },
  telemFactories: [new telemTest.TestFactory()],
  controlled: true,
  renderContext: canvasTest.record(),
});

describe("Select.Symbol with a live state", () => {
  fakeRest();

  const client = createTestClient();
  const Probe = (): ReactElement => <output>{String(Lens.useFaded(NODE_KEY))}</output>;

  /** Renders a select under the active lens, and sends it a sample. */
  const renderSample = async (sample: number) => {
    const { key: enumeration } = await createEnumeration(client, [
      createEntry("Primed", 1),
      createEntry("Fault", 2, { abnormal: true }),
    ]);
    const { key: stateChannel } = await newVirtualChannel(client);
    const { factory, sources } = TelemTest.createChannels();
    const LiveWrapper = await createAsyncSynnaxWrapper({
      client,
      additionalRegistry: { ...stateIndicator.REGISTRY, ...setpoint.REGISTRY },
      telemFactories: [factory],
      controlled: true,
      renderContext: canvasTest.record(),
    });
    const result = renderNode(
      ({ children }) => (
        <LiveWrapper>
          <Lens.Provider lens="active">
            {children}
            <Probe />
          </Lens.Provider>
        </LiveWrapper>
      ),
      createNode(undefined, { stateChannel, enumeration }),
    );
    await waitFor(() => expect(sources.has(stateChannel)).toBe(true));
    // A select fades one second after its first sample ends the wait for data.
    await settleAfter(() => sources.get(stateChannel)?.setValue(sample));
    return result;
  };

  it.each([
    ["keep a reading on an entry that is marked abnormal", 2, false],
    ["fade a reading on an entry that is not", 1, true],
    ["keep a reading that names no entry", 3, false],
  ])("should %s under the active lens", async (_, sample, faded) => {
    const { getByText } = await renderSample(sample);
    getByText(String(faded));
  });

  it.each(["commandChannel", "stateChannel"] as const)(
    "should show the option that a float32 names on the %s",
    async (field) => {
      const now = TimeStamp.now();
      const core = new SyntheticCore({ rate: Rate.hz(10), start: now, now });
      const [{ key }] = core.data;
      core.advance(TimeSpan.SECOND);
      const [sample] = core.readLatest([key], 1).get(key).series;
      const { key: enumeration } = await createEnumeration(client, [
        createEntry("Primed", Number(sample.asString(-1))),
      ]);
      const FeedWrapper = await createAsyncSynnaxWrapper({
        client,
        additionalRegistry: { ...stateIndicator.REGISTRY, ...setpoint.REGISTRY },
        telemFactories: [telemTest.createRemoteFactory(core)],
        controlled: true,
        renderContext: canvasTest.record(),
      });
      const channels = { commandChannel: 0, stateChannel: 0, [field]: key };
      const node = createNode(undefined, { ...channels, enumeration });
      const { findByText } = renderNode(FeedWrapper, node);
      expect(await findByText("Primed")).toBeTruthy();
    },
  );

  it.each([
    ["show", 3, 1],
    ["not show", 1, 0],
  ])("should %s the unknown badge for the value %i", async (_, sample, count) => {
    const { queryAllByRole } = await renderSample(sample);
    expect(queryAllByRole("img", { name: "Unknown" })).toHaveLength(count);
  });
});

describe("Select.Symbol staleness", () => {
  it("should show the stale indicator beside its body without a name", async () => {
    const { findByRole } = renderNode(StaleWrapper, createNode());
    const indicator = await findByRole("img", { name: "Stale" });
    expect(
      indicator.closest(".pluto-drag-handle > .pluto-node-indicator"),
    ).not.toBeNull();
  });
});

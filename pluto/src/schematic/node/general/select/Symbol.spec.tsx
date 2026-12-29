// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { createTestClient, newVirtualChannel } from "@synnaxlabs/client/testutil";
import type { Component } from "@synnaxlabs/lyra/component";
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

describe("Select.Symbol under the active lens", () => {
  fakeRest();

  const client = createTestClient();
  const Probe = (): ReactElement => <output>{String(Lens.useFaded(NODE_KEY))}</output>;

  it.each([
    ["keep a reading on an entry that is marked abnormal", 2, false],
    ["fade a reading on an entry that is not", 1, true],
  ])("should %s", async (_, sample, faded) => {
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
    const { getByText } = renderNode(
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
    getByText(String(faded));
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

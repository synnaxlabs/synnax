// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  access,
  type channel,
  DataType,
  framer,
  schematic,
  type Synnax as Client,
  user,
} from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
} from "@synnaxlabs/client/testutil";
import { id, sleep, TimeSpan, uuid } from "@synnaxlabs/x";
import { act, render, waitFor } from "@testing-library/react";
import { ReactFlowProvider } from "@xyflow/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";
import type { z } from "zod";

import { CSS } from "@/css";
import {
  createEntry,
  createEnumeration as createEnumerationOf,
} from "@/enumeration/testutil";
import { Lens } from "@/schematic/lens";
import { Readout } from "@/schematic/node/general/readout";
import { createChannelTelem } from "@/schematic/node/testutil";
import { createAsyncSynnaxWrapper, createSynnaxWrapper } from "@/testutil";
import { bandStrip } from "@/vis/bandStrip/aether";
import { canvasTest } from "@/vis/render/testutil";
import { stalenessTest } from "@/vis/staleness/aether/testutil";
import { stateIndicator } from "@/vis/stateIndicator/aether";
import { stringValue } from "@/vis/stringValue/aether";
import { value } from "@/vis/value/aether";

type Config = Omit<z.input<typeof schematic.readoutNodeConfigZ>, "variant">;

const client = createTestClient();

const createChannel = async (dataType = DataType.FLOAT32): Promise<channel.Channel> =>
  await client.channels.create({
    name: `readout_${id.create()}`,
    dataType,
    virtual: true,
  });

const createEnumeration = async (): Promise<string> =>
  (
    await client.enumerations.create({
      name: `readout_${id.create()}`,
      entries: [{ key: id.create(), name: "Primed", value: 1 }],
    })
  ).key;

const Node = ({ config }: { config: Config }): ReactElement => (
  <ReactFlowProvider>
    <Readout.spec.Node
      nodeKey="r1"
      selected={false}
      name=""
      onNameChange={vi.fn()}
      onConfigChange={vi.fn()}
      config={schematic.readoutNodeConfigZ.parse({ variant: "readout", ...config })}
    />
  </ReactFlowProvider>
);

const renderNode = async (
  config: Config,
  as: Client = client,
): Promise<ReturnType<typeof render>> => {
  const Wrapper = await createAsyncSynnaxWrapper({
    client: as,
    additionalRegistry: {
      ...value.REGISTRY,
      ...stringValue.REGISTRY,
      ...stateIndicator.REGISTRY,
    },
    telemFactories: [],
    renderContext: canvasTest.record(),
  });
  return render(
    <Wrapper>
      <Node config={config} />
    </Wrapper>,
  );
};

describe("Readout under the active lens", () => {
  const BANDS = [
    { key: "low", threshold: 0, color: "#00ff00", normal: true },
    { key: "high", threshold: 50, color: "#ff0000" },
  ];

  const Probe = (): ReactElement => <output>{String(Lens.useFaded("r1"))}</output>;

  it.each<[string, number | undefined, boolean]>([
    ["keep a value in a band that is not normal", 75, false],
    ["fade a value in a normal band", 25, true],
    ["keep a readout with no sample yet", undefined, false],
  ])("should %s", async (_, sample, faded) => {
    const { key } = await createChannel();
    const { factory, sources } = createChannelTelem();
    const Wrapper = await createAsyncSynnaxWrapper({
      client,
      additionalRegistry: { ...value.REGISTRY, ...bandStrip.REGISTRY },
      telemFactories: [factory],
      renderContext: canvasTest.record(),
    });
    const { findByText, getByText } = render(
      <Wrapper>
        <Lens.Provider lens="active">
          <Node config={{ channel: key, redline: { bands: BANDS } }} />
          <Probe />
        </Lens.Provider>
      </Wrapper>,
    );
    await waitFor(() => expect(sources.has(key)).toBe(true));
    if (sample != null) act(() => sources.get(key)?.setValue(sample));
    if (faded) {
      await findByText("true");
      return;
    }
    // A readout fades one second after its first sample ends the wait for data.
    await sleep.sleep(TimeSpan.milliseconds(1200));
    getByText("false");
  });
});

describe("Readout of a name under the active lens", () => {
  const Probe = (): ReactElement => <output>{String(Lens.useFaded("r1"))}</output>;

  it.each([
    ["keep an entry that is marked abnormal", 2, false],
    ["fade an entry that is not", 1, true],
  ])("should %s", async (_, sample, faded) => {
    const { key } = await createChannel(DataType.UINT8);
    const { key: enumeration } = await createEnumerationOf(client, [
      createEntry("Primed", 1),
      createEntry("Fault", 2, { abnormal: true }),
    ]);
    const { factory, sources } = createChannelTelem();
    const Wrapper = await createAsyncSynnaxWrapper({
      client,
      additionalRegistry: stateIndicator.REGISTRY,
      telemFactories: [factory],
      renderContext: canvasTest.record(),
    });
    const { getByText } = render(
      <Wrapper>
        <Lens.Provider lens="active">
          <Node config={{ channel: key, enumeration }} />
          <Probe />
        </Lens.Provider>
      </Wrapper>,
    );
    await waitFor(() => expect(sources.has(key)).toBe(true));
    // A readout fades one second after its first sample ends the wait for data.
    await act(async () => {
      sources.get(key)?.setValue(sample);
      await sleep.sleep(TimeSpan.milliseconds(1500));
    });
    getByText(sample === 1 ? "Primed" : "Fault");
    getByText(String(faded));
  });
});

describe("Readout under the controls lens", () => {
  const Probe = (): ReactElement => <output>{String(Lens.useFaded("r1"))}</output>;

  it.each<[string, DataType, () => Promise<Config>]>([
    ["a number", DataType.FLOAT32, async () => ({})],
    ["text", DataType.STRING, async () => ({})],
    [
      "a name",
      DataType.UINT8,
      async () => ({ enumeration: await createEnumeration() }),
    ],
  ])("should keep %s bright", async (_, dataType, createConfig) => {
    const { key } = await createChannel(dataType);
    const config = await createConfig();
    const { factory, sources, textSources } = createChannelTelem();
    const Wrapper = await createAsyncSynnaxWrapper({
      client,
      additionalRegistry: {
        ...value.REGISTRY,
        ...stringValue.REGISTRY,
        ...stateIndicator.REGISTRY,
      },
      telemFactories: [factory],
      renderContext: canvasTest.record(),
    });
    const { getByText } = render(
      <Wrapper>
        <Lens.Provider lens="controls">
          <Node config={{ channel: key, ...config }} />
          <Probe />
        </Lens.Provider>
      </Wrapper>,
    );
    await waitFor(() => expect(sources.has(key) || textSources.has(key)).toBe(true));
    // Data that has yet to arrive also keeps a part bright, for one second.
    await act(async () => {
      sources.get(key)?.setValue(1);
      textSources.get(key)?.setValue("Chilldown");
      await sleep.sleep(TimeSpan.milliseconds(1500));
    });
    getByText("false");
  });
});

describe("Readout lost channel", () => {
  it.each<[string, DataType, () => Promise<Config>]>([
    ["a number", DataType.FLOAT32, async () => ({})],
    ["text", DataType.STRING, async () => ({})],
    [
      "a name",
      DataType.UINT8,
      async () => ({ enumeration: await createEnumeration() }),
    ],
  ])(
    "should show only the deleted badge, below the box, for %s",
    async (_, dataType, createConfig) => {
      const ch = await createChannel(dataType);
      await client.channels.delete(ch.key);
      const { findByText, queryByRole } = await renderNode({
        channel: ch.key,
        ...(await createConfig()),
      });
      const text = await findByText("Deleted channel");
      expect(text.closest(".lyra-badge")).not.toBeNull();
      expect(text.closest(`.${CSS.BE("grid", "item")}`)).not.toBeNull();
      expect(text.closest(`.${CSS.BE("readout", "content")}`)).toBeNull();
      expect(queryByRole("img", { name: "Unknown" })).toBeNull();
    },
  );

  it("should say nothing until the Core deletes its channel", async () => {
    const ch = await createChannel();
    const { container, findByText, queryByText } = await renderNode({
      channel: ch.key,
    });
    await waitFor(() =>
      expect(
        container.querySelector(`.${CSS.BE("readout", "content")}`),
      ).not.toBeNull(),
    );
    expect(queryByText("Deleted channel")).toBeNull();
    await client.channels.delete(ch.key);
    expect(await findByText("Deleted channel")).toBeTruthy();
  });

  it("should show only the unknown badge for a channel the user cannot read", async () => {
    const ch = await createChannel();
    const viewer = await createTestClientWithPolicy(client, {
      name: id.create(),
      objects: [
        framer.TYPE_RESOURCE_ID,
        user.TYPE_RESOURCE_ID,
        access.role.TYPE_RESOURCE_ID,
        access.policy.TYPE_RESOURCE_ID,
      ],
      actions: ["retrieve"],
    });
    const { findByRole, queryByText } = await renderNode({ channel: ch.key }, viewer);
    expect(await findByRole("img", { name: "Unknown" })).toBeTruthy();
    expect(queryByText("Deleted channel")).toBeNull();
  });
});

describe("Readout staleness", () => {
  const Wrapper = createSynnaxWrapper({
    client: null,
    additionalRegistry: {
      ...stalenessTest.createRegistry(value.Value.TYPE, value.Value.z),
      ...stalenessTest.createRegistry(
        stateIndicator.StateIndicator.TYPE,
        stateIndicator.stateZ,
      ),
    },
    telemFactories: [],
  });

  it.each<[string, Config]>([
    ["a number", { channel: 1 }],
    ["a name", { channel: 1, enumeration: uuid.create() }],
  ])(
    "should show the stale indicator on the corner of the box for %s",
    async (_, config) => {
      const { findByRole } = render(
        <Wrapper>
          <Node config={config} />
        </Wrapper>,
      );
      const indicator = await findByRole("img", { name: "Stale" });
      expect(
        indicator.closest(".pluto-drag-handle > .pluto-badge-corner"),
      ).not.toBeNull();
    },
  );
});

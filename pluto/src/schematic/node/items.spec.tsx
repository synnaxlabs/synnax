// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, schematic } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Haul } from "@synnaxlabs/lyra/haul";
import { render, waitFor } from "@testing-library/react";
import { ReactFlowProvider } from "@xyflow/react";
import { beforeAll, describe, expect, it } from "vitest";

import { Node } from "@/schematic/node";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { button } from "@/vis/button/aether";
import { gauge } from "@/vis/gauge/aether";
import { input } from "@/vis/input/aether";
import { canvasTest } from "@/vis/render/testutil";
import { scale } from "@/vis/scale/aether";
import { setpoint } from "@/vis/setpoint/aether";
import { stateIndicator } from "@/vis/stateIndicator/aether";
import { stringValue } from "@/vis/stringValue/aether";
import { symbolNode } from "@/vis/symbolNode/aether";
import { value } from "@/vis/value/aether";

type Wrapper = Awaited<ReturnType<typeof createAsyncSynnaxWrapper>>;

const createConfig = (variant: Node.Variant, fields: object = {}): Node.Config =>
  schematic.nodeConfigZ.parse({
    variant,
    spec: { type: "builtin", name: "gate_valve" },
    ...fields,
  });

const VARIANTS = schematic.nodeConfigTypeZ.options.filter((v) =>
  Node.isLabeled(createConfig(v)),
);

const KINDS = {
  label: ".pluto-symbol__label-item",
  readout: ".pluto-symbol__readout",
  control: ".pluto-control-icon, .pluto-control-icon__room",
};

const kindOf = (item: Element): string | undefined =>
  Object.entries(KINDS).find(([, selector]) => item.matches(selector))?.[0];

// The items that the symbol draws on the top, in order.
const drawnIn = (container: HTMLElement): Array<string | undefined> =>
  [...container.querySelectorAll(".pluto-grid__item.lyra--location-top > *")]
    .map(kindOf)
    .filter((kind) => kind != null);

describe("Schematic.Node.itemsOf", () => {
  const client = createTestClient();
  let Wrapper: Wrapper;
  let command: channel.Key;
  let gone: channel.Key;
  beforeAll(async () => {
    Wrapper = await createAsyncSynnaxWrapper({
      client,
      additionalRegistry: {
        ...button.REGISTRY,
        ...gauge.REGISTRY,
        ...input.REGISTRY,
        ...scale.REGISTRY,
        ...setpoint.REGISTRY,
        ...stateIndicator.REGISTRY,
        ...stringValue.REGISTRY,
        ...symbolNode.REGISTRY,
        ...value.REGISTRY,
      },
      renderContext: canvasTest.record(),
      telemFactories: [],
      controlled: true,
    });
    const create = async (name: string): Promise<channel.Key> => {
      const { key } = await client.channels.create({
        name: `${name}_${Math.random().toString(36).slice(2)}`,
        dataType: "float64",
        virtual: true,
      });
      return key;
    };
    command = await create("items_command");
    gone = await create("items_gone");
    await client.channels.delete(gone);
  });

  interface Case {
    name?: string;
    fields?: object;
    channel?: channel.Key;
  }

  // Every item but the label is listed on the top, so the label takes its default place
  // among them.
  const expectSame = async (
    variant: Node.Variant,
    { name = "Vent", fields = {}, channel = command }: Case = {},
  ): Promise<string[]> => {
    const config = createConfig(variant, {
      channel,
      commandChannel: channel,
      stateChannel: channel,
      states: [
        { key: "active", source: { type: "channel", key: channel, command: channel } },
      ],
      places: {
        items: [
          { item: "readout", side: "top" },
          { item: "control", side: "top" },
        ],
      },
      ...fields,
    });
    if (!Node.isLabeled(config)) throw new Error(`${variant} has no label`);
    const Symbol = Node.resolveSpec(variant).Node;
    const { container, unmount } = render(
      <Wrapper>
        <ReactFlowProvider>
          <Haul.Provider>
            <Symbol
              nodeKey="n"
              name={name}
              selected={false}
              config={config}
              onNameChange={() => {}}
              onConfigChange={() => {}}
            />
          </Haul.Provider>
        </ReactFlowProvider>
      </Wrapper>,
    );
    const items = Node.itemsOf(config, {
      specOf: () => undefined,
      name,
      deleted: new Set([gone]),
    });
    const sides = Node.Places.arrange(
      items,
      config.places,
      Node.Places.frameOf(config),
      Node.insideOf(config).holds,
    );
    const expected = sides.top.items.map(({ item }) => item.itemKey);
    await waitFor(() => expect(expected).toEqual(drawnIn(container)));
    unmount();
    return expected;
  };

  it.each(VARIANTS)("should give the items that a %s draws, in order", async (v) => {
    await expectSame(v);
  });

  it.each(VARIANTS)("should leave out the empty name of a %s", async (v) => {
    expect(await expectSame(v, { name: "" })).not.toContain("label");
  });

  it.each(VARIANTS)(
    "should leave out the control icon of a %s whose channel is deleted",
    async (v) => {
      expect(await expectSame(v, { channel: gone })).not.toContain("control");
    },
  );

  it.each(VARIANTS)("should give the items that a disabled %s draws", async (v) => {
    await expectSame(v, { fields: { disabled: true } });
  });
});

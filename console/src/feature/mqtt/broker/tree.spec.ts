// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { mqtt } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { MQTT } from "@/feature/mqtt";
import { createRack, createTypedBroker } from "@/feature/mqtt/testutil";
import { Tree } from "@/platform/tree";
import {
  createHostItems,
  createResource,
  findTreeRow,
  HOST_ID,
  renderLiveTree,
} from "@/platform/tree/testutil";

const client = createTestClient();

describe("MQTT broker tree item", async () => {
  const rack = await createRack(client);
  const renderBrokerTree = async (): Promise<mqtt.broker.Broker> => {
    const broker = await createTypedBroker(client, rack.key);
    await renderLiveTree({
      client,
      root: HOST_ID,
      items: {
        ...createHostItems((c) => [
          Tree.createSource(
            c.mqtt.brokers,
            { where: { rack: { eq: rack.key } } },
            Tree.toResource("mqtt_broker"),
          ),
        ]),
        ...MQTT.Broker.TREE_ITEMS,
      },
    });
    return broker;
  };

  it("should list the broker on the rack", async () => {
    const broker = await renderBrokerTree();
    expect(await findTreeRow(broker.name)).not.toBeNull();
  });

  it("should show the host of the broker", async () => {
    const broker = await renderBrokerTree();
    const row = await findTreeRow(broker.name);
    await waitFor(() => expect(row.textContent).toContain(broker.address.host));
  });

  it("should show a rename from another client", async () => {
    const broker = await renderBrokerTree();
    await findTreeRow(broker.name);
    const renamed = uniqueName("renamed");
    await createTestClient().mqtt.brokers.dispatch(
      broker.key,
      mqtt.broker.set({ path: ["name"], value: renamed }),
    );
    await waitFor(async () => expect(await findTreeRow(renamed)).not.toBeNull());
  });

  it("should preview a dragged broker with its type name", () => {
    render(
      MQTT.Broker.TREE_ITEMS.mqtt_broker.haulPreview({
        resource: createResource(mqtt.broker.resourceID(uuid.create()), "Broker A"),
        client,
        count: 1,
        resolveColor: () => undefined,
      }),
    );
    expect(screen.getByText("Broker A")).toBeTruthy();
    expect(screen.getByText("MQTT broker")).toBeTruthy();
  });
});

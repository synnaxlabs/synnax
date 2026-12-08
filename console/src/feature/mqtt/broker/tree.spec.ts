// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { mqtt } from "@synnaxlabs/client";
import { waitFor } from "@testing-library/react";
import { expect, it } from "vitest";

import { MQTT } from "@/feature/mqtt";
import { createRack, createTypedBroker } from "@/feature/mqtt/testutil";
import { Tree } from "@/platform/tree";
import { describeResourceItem, findTreeRow } from "@/platform/tree/testutil";

describeResourceItem("MQTT broker tree item", {
  noun: "broker",
  typeName: "MQTT broker",
  items: MQTT.Broker.TREE_ITEMS,
  resourceID: mqtt.broker.resourceID,
  createRack,
  create: async (client, rack) => await createTypedBroker(client, rack),
  source: (c, rack) =>
    Tree.createSource(
      c.mqtt.brokers,
      { where: { rack: { eq: rack } } },
      Tree.toResource("mqtt_broker"),
    ),
  rename: async (client, key, name) =>
    await client.mqtt.brokers.dispatch(
      key,
      mqtt.broker.set({ path: ["name"], value: name }),
    ),
  group: {
    member: MQTT.Broker.GROUP_MEMBER,
    move: async (client, key, group) =>
      await client.mqtt.brokers.dispatch(
        key,
        mqtt.broker.set({ path: ["group"], value: group }),
      ),
  },
  extra: (renderTree) => {
    it("should show the host of the broker", async () => {
      const broker = await renderTree();
      const row = await findTreeRow(broker.name);
      await waitFor(() => expect(row.textContent).toContain(broker.address.host));
    });
  },
});

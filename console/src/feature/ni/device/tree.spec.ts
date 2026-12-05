// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ni } from "@synnaxlabs/client";
import { id } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";

import { NI } from "@/feature/ni";
import { Tree } from "@/platform/tree";
import { describeResourceItem } from "@/platform/tree/testutil";

describeResourceItem("NI device tree item", {
  noun: "device",
  typeName: "NI device",
  items: NI.Device.TREE_ITEMS,
  resourceID: ni.device.resourceID,
  createRack: async (client) =>
    await client.racks.create({ name: uniqueName("ni_rack") }),
  create: async (client, rack) =>
    await client.ni.devices.create({
      rack,
      name: uniqueName("ni_dev"),
      resourceName: id.create(),
      model: "PXIe-4300",
    }),
  source: (c, rack) =>
    Tree.createSource(
      c.ni.devices,
      { where: { rack: { eq: rack } } },
      Tree.toResource("ni_device"),
    ),
  rename: async (client, key, name) =>
    await client.ni.devices.dispatch(
      key,
      ni.device.set({ path: ["name"], value: name }),
    ),
});

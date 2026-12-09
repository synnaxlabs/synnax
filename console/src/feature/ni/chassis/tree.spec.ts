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

describeResourceItem("NI chassis tree item", {
  noun: "chassis",
  typeName: "NI chassis",
  items: NI.Chassis.TREE_ITEMS,
  resourceID: ni.chassis.resourceID,
  createRack: async (client) =>
    await client.racks.create({ name: uniqueName("ni_rack") }),
  create: async (client, rack) =>
    await client.ni.chassis.create({
      rack,
      name: uniqueName("ni_chassis"),
      resourceName: id.create(),
      model: "cDAQ-9178",
    }),
  source: (c, rack) =>
    Tree.createSource(
      c.ni.chassis,
      { where: { rack: { eq: rack } } },
      Tree.toResource("ni_chassis"),
    ),
  rename: async (client, key, name) =>
    await client.ni.chassis.dispatch(
      key,
      ni.chassis.set({ path: ["name"], value: name }),
    ),
});

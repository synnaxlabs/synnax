// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { sift } from "@synnaxlabs/client";
import { waitFor } from "@testing-library/react";
import { expect, it } from "vitest";

import { Sift } from "@/feature/sift";
import { createEnvironment, createRack } from "@/feature/sift/testutil";
import { Tree } from "@/platform/tree";
import { describeResourceItem, findTreeRow } from "@/platform/tree/testutil";

describeResourceItem("Sift environment tree item", {
  noun: "environment",
  typeName: "Sift environment",
  items: Sift.Environment.TREE_ITEMS,
  resourceID: sift.environment.resourceID,
  createRack,
  create: async (client, rack) => await createEnvironment(client, rack),
  source: (c, rack) =>
    Tree.createSource(
      c.sift.environments,
      { where: { rack: { eq: rack } } },
      Tree.toResource("sift_environment"),
    ),
  rename: async (client, key, name) =>
    await client.sift.environments.dispatch(
      key,
      sift.environment.set({ path: ["name"], value: name }),
    ),
  group: {
    member: Sift.Environment.GROUP_MEMBER,
    move: async (client, key, group) =>
      await client.sift.environments.dispatch(
        key,
        sift.environment.set({ path: ["group"], value: group }),
      ),
  },
  extra: (renderTree) => {
    it("should show the host of the environment", async () => {
      const env = await renderTree();
      const row = await findTreeRow(env.name);
      await waitFor(() => expect(row.textContent).toContain(env.address.host));
    });
  },
});

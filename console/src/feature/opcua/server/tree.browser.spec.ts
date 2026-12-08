// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { OPCUA } from "@/feature/opcua";
import { Tree } from "@/platform/tree";
import {
  createHostItems,
  findTreeRow,
  HOST_ID,
  renderLiveTree,
} from "@/platform/tree/testutil";

const client = createTestClient();

describe("OPC UA server tree row", () => {
  it("should show the endpoint of the server without its scheme", async () => {
    const rack = await client.racks.create({ name: uniqueName("opcua_rack") });
    const server = await client.opcua.servers.create({
      rack: rack.key,
      name: uniqueName("opcua_server"),
      connection: { endpoint: "opc.tcp://10.0.0.5:4840" },
    });
    await renderLiveTree({
      client,
      root: HOST_ID,
      items: {
        ...createHostItems((c) => [
          Tree.createSource(
            c.opcua.servers,
            { where: { key: { eq: server.key } } },
            Tree.toResource("opcua_server"),
          ),
        ]),
        ...OPCUA.Server.TREE_ITEMS,
      },
    });
    const row = await findTreeRow(server.name);
    await waitFor(() => expect(row.textContent).toContain("10.0.0.5:4840"));
    expect(row.textContent).not.toContain("opc.tcp://");
  });
});

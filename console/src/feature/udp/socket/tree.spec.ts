// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { udp } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { assertDefined } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { UDP } from "@/feature/udp";
import { createRack, createTypedSocket } from "@/feature/udp/testutil";
import { Tree } from "@/platform/tree";
import {
  createResource,
  describeResourceItem,
  renderTreeContextMenu,
} from "@/platform/tree/testutil";

describeResourceItem("UDP socket tree item", {
  noun: "socket",
  typeName: "UDP socket",
  items: UDP.Socket.TREE_ITEMS,
  resourceID: udp.socket.resourceID,
  createRack,
  create: async (client, rack) => await createTypedSocket(client, rack),
  source: (c, rack) =>
    Tree.createSource(
      c.udp.sockets,
      { where: { rack: { eq: rack } } },
      Tree.toResource("udp_socket"),
    ),
  rename: async (client, key, name) =>
    await client.udp.sockets.dispatch(
      key,
      udp.socket.set({ path: ["name"], value: name }),
    ),
  group: {
    member: UDP.Socket.GROUP_MEMBER,
    move: async (client, key, group) =>
      await client.udp.sockets.dispatch(
        key,
        udp.socket.set({ path: ["group"], value: group }),
      ),
  },
});

describe("UDP socket tree context menu", () => {
  it("should copy the socket as JSON", async () => {
    const client = createTestClient();
    const writeText = stubClipboardWriteText();
    const rack = await createRack(client);
    const record = await createTypedSocket(client, rack.key);
    const { ContextMenu } = UDP.Socket.TREE_ITEMS.udp_socket;
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: [createResource(udp.socket.resourceID(record.key), record.name)],
    });
    fireEvent.click(await screen.findByText("Copy as JSON"));
    await waitFor(() => expect(writeText).toHaveBeenCalledOnce());
    expect(JSON.parse(String(writeText.mock.calls[0][0]))).toMatchObject({
      key: record.key,
      name: record.name,
    });
  });
});

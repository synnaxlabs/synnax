// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { UDP } from "@/feature/udp";
import { createRack, createSocket } from "@/feature/udp/testutil";
import { renderLinkedModal } from "@/testutil";

const client = createTestClient();

describe("UDP.Socket.useLink", () => {
  it("should let the tree copy a link to a socket", () => {
    expect(UDP.TREE_ITEMS.udp_socket.linkable).toBe(true);
  });

  it("should open the connect form of the linked socket", async () => {
    const rack = await createRack(client);
    const socket = await createSocket(client, rack.key);
    await renderLinkedModal(UDP.Socket.useLink, client, socket.key);
    expect(await screen.findByDisplayValue(socket.name)).toBeTruthy();
  });
});

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { act, render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { UDP } from "@/feature/udp";
import { createRack, createTypedSocket } from "@/feature/udp/testutil";
import { createConsoleWrapper, renderLinkHook } from "@/testutil";

const client = createTestClient();

describe("UDP.Socket.useLink", () => {
  it("should let the tree copy a link to a socket", () => {
    expect(UDP.Socket.TREE_ITEMS.udp_socket.linkable).toBe(true);
  });

  it("should open the connect form of the linked socket", async () => {
    const rack = await createRack(client);
    const socket = await createTypedSocket(client, rack.key);
    const { handler, modals } = await renderLinkHook(UDP.Socket.useLink);
    await handler({ client, key: socket.key });
    const [entry] = modals.getState();
    expect(entry).toBeDefined();
    const { wrapper } = await createConsoleWrapper({ client });
    await act(async () => {
      render(
        <Dialog.Frame variant="modal" visible>
          {entry.render()}
        </Dialog.Frame>,
        { wrapper },
      );
    });
    expect(await screen.findByDisplayValue(socket.name)).toBeTruthy();
  });
});

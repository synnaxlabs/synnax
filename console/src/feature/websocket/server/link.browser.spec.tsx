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
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { WebSocket } from "@/feature/websocket";
import { createServer } from "@/feature/websocket/testutil";
import { createConsoleWrapper, renderLinkHook } from "@/testutil";

const client = createTestClient();

describe("WebSocket.Server.useLink", () => {
  it("should let the tree copy a link to a server", () => {
    expect(WebSocket.TREE_ITEMS.websocket_server.linkable).toBe(true);
  });

  it("should open the connect form of the linked server", async () => {
    const rack = await client.racks.create({ name: uniqueName("websocket_rack") });
    const server = await createServer(client, rack.key);
    const { handler, modals } = await renderLinkHook(WebSocket.Server.useLink);
    await handler({ client, key: server.key });
    expect(modals.getState()).toHaveLength(1);
    const [entry] = modals.getState();
    const { wrapper } = await createConsoleWrapper({ client });
    await act(async () => {
      render(
        <Dialog.Frame variant="modal" visible>
          {entry.render()}
        </Dialog.Frame>,
        { wrapper },
      );
    });
    expect(await screen.findByDisplayValue("127.0.0.1")).toBeTruthy();
  });
});

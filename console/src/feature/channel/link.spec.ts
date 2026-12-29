// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, NotFoundError } from "@synnaxlabs/client";
import { createPanelProject, createTestClient } from "@synnaxlabs/client/testutil";
import { describe, expect, it } from "vitest";

import { Channel } from "@/feature/channel";
import { createVirtualChannel } from "@/feature/channel/testutil";
import {
  renderLinkHook,
  resolveFocusedTab,
  resolvePendingOpen,
  selectTestProject,
} from "@/testutil";

const client = createTestClient();

describe("Channel.useLink", () => {
  it("should open the page of the channel as a tab", async () => {
    const ch = await createVirtualChannel(client);
    const { handler, store } = await renderLinkHook(Channel.useLink, { client });
    await selectTestProject(store, client);
    await handler({ client, key: String(ch.key) });
    const tab = await resolveFocusedTab(store, client);
    if (tab.variant !== "resource") throw new Error("expected a resource tab");
    expect(tab.resource).toEqual(channel.resourceID(ch.key));
  });

  it("should open the page of the channel in the project of the channel", async () => {
    const project = await createPanelProject(client);
    const ch = await createVirtualChannel(client, project);
    const { handler, store } = await renderLinkHook(Channel.useLink, { client });
    await selectTestProject(store, client);
    await handler({ client, key: String(ch.key) });
    expect(await resolvePendingOpen(store)).toEqual({
      project,
      resource: channel.resourceID(ch.key),
    });
  });

  it("should reject a link to a deleted channel", async () => {
    const ch = await createVirtualChannel(client);
    await client.channels.delete(ch.key);
    const { handler, store } = await renderLinkHook(Channel.useLink, { client });
    await selectTestProject(store, client);
    await expect(handler({ client, key: String(ch.key) })).rejects.toSatisfy((e) =>
      NotFoundError.matches(e),
    );
  });
});

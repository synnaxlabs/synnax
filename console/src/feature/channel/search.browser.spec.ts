// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, type Synnax } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Channel } from "@/feature/channel";
import { createTestCalculatedChannel } from "@/platform/channel/testutil";
import { renderPane } from "@/platform/search/testutil";
import { createResource } from "@/platform/tree/testutil";
import { createTestClientWithGrants } from "@/testutil";

const client = createTestClient();

// The pane of a calculated channel colors its expression, which needs Monaco.
const renderCalculatedPane = async (as: Synnax = client): Promise<void> => {
  const ch = await createTestCalculatedChannel(client);
  await renderPane({
    client: as,
    listItem: Channel.SEARCH_LIST_ITEMS.channel,
    item: createResource(channel.resourceID(ch.key), ch.name),
  });
};

describe("channel/search pane", () => {
  it("should edit the calculation of a calculated channel in place of a rename", async () => {
    await renderCalculatedPane();
    expect(await screen.findByText("Edit calculation")).toBeTruthy();
    expect(screen.queryByText("Rename")).toBeNull();
  });

  it("should not edit the calculation without update access", async () => {
    await renderCalculatedPane(
      await createTestClientWithGrants(client, {
        retrieve: [channel.TYPE_RESOURCE_ID],
      }),
    );
    expect(await screen.findByText("Calculated")).toBeTruthy();
    expect(screen.queryByText("Edit calculation")).toBeNull();
  });
});

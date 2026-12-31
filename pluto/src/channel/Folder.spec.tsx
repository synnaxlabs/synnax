// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import {
  createChannelGroup,
  createTestClient,
  newVirtualChannel,
} from "@synnaxlabs/client/testutil";
import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Channel } from "@/channel";
import { createAsyncSynnaxWrapper } from "@/testutil";

const FOLDER_CLASS = "pluto-channel__folder";

describe("Channel.Folder", () => {
  const client = createTestClient();

  const retrieveWithPaths = async (
    ...keys: channel.Key[]
  ): Promise<channel.Channel[]> =>
    await client.channels.retrieve({ where: { key: { in: keys } }, includePath: true });

  it("should show the folders of the channel's path, joined as the path joins them", async () => {
    const outer = await createChannelGroup(client);
    const inner = await createChannelGroup(client, outer);
    const [ch] = await retrieveWithPaths((await newVirtualChannel(client, inner)).key);
    render(<Channel.Folder channel={ch} />, {
      wrapper: await createAsyncSynnaxWrapper({ client }),
    });
    const folder = screen.getByText(`${outer.handle}.${inner.handle}`, { exact: true });
    expect(folder.classList).toContain(FOLDER_CLASS);
  });

  it("should read the path of a channel that came without it", async () => {
    const folder = await createChannelGroup(client);
    const ch = await newVirtualChannel(client, folder);
    expect(ch.path).toBeUndefined();
    render(<Channel.Folder channel={ch} />, {
      wrapper: await createAsyncSynnaxWrapper({ client }),
    });
    const shown = await screen.findByText(folder.handle, { exact: true });
    expect(shown.classList).toContain(FOLDER_CLASS);
  });

  it("should show nothing for a channel at the top", async () => {
    const [top] = await retrieveWithPaths((await newVirtualChannel(client)).key);
    expect(top.path).toBe(top.handle);
    const { container } = render(<Channel.Folder channel={top} />, {
      wrapper: await createAsyncSynnaxWrapper({ client }),
    });
    expect(container.querySelector(`.${FOLDER_CLASS}`)).toBeNull();
  });
});

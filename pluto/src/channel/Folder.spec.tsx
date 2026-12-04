// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, group } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Channel } from "@/channel";
import { createAsyncSynnaxWrapper } from "@/testutil";

const FOLDER_CLASS = "pluto-channel__folder";

describe("Channel.Folder", () => {
  const client = createTestClient();

  const createFolder = async (parent?: group.Group): Promise<group.Group> =>
    await client.groups.create(
      parent == null
        ? { name: id.create(), scope: "channel" }
        : { name: id.create(), parent: group.resourceID(parent.key) },
    );

  const createChannel = async (folder?: group.Group): Promise<channel.Channel> =>
    await client.channels.create({
      name: `folder_${id.create()}`,
      dataType: DataType.FLOAT32,
      virtual: true,
      group: folder?.key,
    });

  const retrieveWithPaths = async (
    ...keys: channel.Key[]
  ): Promise<channel.Channel[]> =>
    await client.channels.retrieve({ where: { key: { in: keys } }, includePath: true });

  it("should show the folders of the channel's path, joined as the path joins them", async () => {
    const outer = await createFolder();
    const inner = await createFolder(outer);
    const [ch] = await retrieveWithPaths((await createChannel(inner)).key);
    render(<Channel.Folder channel={ch} />, {
      wrapper: await createAsyncSynnaxWrapper({ client }),
    });
    const folder = screen.getByText(`${outer.name}.${inner.name}`, { exact: true });
    expect(folder.classList).toContain(FOLDER_CLASS);
  });

  it("should read the path of a channel that came without it", async () => {
    const folder = await createFolder();
    const ch = await createChannel(folder);
    expect(ch.path).toBeUndefined();
    render(<Channel.Folder channel={ch} />, {
      wrapper: await createAsyncSynnaxWrapper({ client }),
    });
    const shown = await screen.findByText(folder.name, { exact: true });
    expect(shown.classList).toContain(FOLDER_CLASS);
  });

  it("should show nothing for a channel at the top", async () => {
    const [top] = await retrieveWithPaths((await createChannel()).key);
    expect(top.path).toBe(top.name);
    const { container } = render(<Channel.Folder channel={top} />, {
      wrapper: await createAsyncSynnaxWrapper({ client }),
    });
    expect(container.querySelector(`.${FOLDER_CLASS}`)).toBeNull();
  });
});

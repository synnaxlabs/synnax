// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { id } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import type { channel } from "@/channel";
import type { group } from "@/group";
import { impact } from "@/impact";
import type { Synnax } from "@/index";
import {
  createChannelGroup,
  createRequestHold,
  createTestClient,
  holdChanges,
  holdResponses,
  newVirtualChannel,
  waitForCacheCurrent,
} from "@/testutil";

const channelOf = async (client: Synnax, key: channel.Key) => {
  const { name, group } = await client.channels.retrieve(key);
  return { name, group };
};

const groupOf = async (client: Synnax, key: group.Key) => {
  const { name, parent } = await client.groups.retrieve({ key });
  return { name, parent };
};

interface Edit {
  /** The change that the client applies. */
  change: impact.Change;
  /** The change of the other client that puts the old value back. */
  undo: impact.Change;
  /** Reads the record that both change. */
  read: (client: Synnax) => Promise<unknown>;
}

const EDITS: Array<[string, (client: Synnax) => Promise<Edit>]> = [
  [
    "a channel rename",
    async (client) => {
      const { key, name } = await newVirtualChannel(client);
      return {
        change: impact.renameChannel(key, id.create()),
        undo: impact.renameChannel(key, name),
        read: async (c) => await channelOf(c, key),
      };
    },
  ],
  [
    "a channel move",
    async (client) => {
      const folder = await createChannelGroup(client);
      const { key } = await newVirtualChannel(client);
      return {
        change: impact.moveChannels([key], folder.key),
        undo: impact.moveChannels([key]),
        read: async (c) => await channelOf(c, key),
      };
    },
  ],
  [
    "a folder rename",
    async (client) => {
      const { key, name } = await createChannelGroup(client);
      return {
        change: impact.renameGroup(key, id.create()),
        undo: impact.renameGroup(key, name),
        read: async (c) => await groupOf(c, key),
      };
    },
  ],
  [
    "a folder move",
    async (client) => {
      const parent = await createChannelGroup(client);
      const { key } = await createChannelGroup(client);
      return {
        change: impact.moveGroups([key], parent.key),
        undo: impact.moveGroups([key]),
        read: async (c) => await groupOf(c, key),
      };
    },
  ],
];

describe("impact cache check", () => {
  it.each(EDITS)(
    "should keep a later undo of %s by another client",
    async (_, edit) => {
      const client = createTestClient();
      await waitForCacheCurrent(client);
      const { change, undo, read } = await edit(client);
      const before = await read(client);
      const response = holdResponses(
        client,
        "/impact/apply",
        "transport",
        "unaryNoRetry",
      );
      const applied = client.impact.apply(change);
      await expect.poll(async () => await read(client)).not.toEqual(before);
      await response.responded;
      await createTestClient().impact.apply(undo);
      await expect.poll(async () => await read(client)).toEqual(before);
      response.release();
      await applied;
      expect(await read(client)).toEqual(before);
      expect(await read(createTestClient())).toEqual(before);
    },
  );

  it("should show a rename that the Core commits after another client once its frame lands", async () => {
    const request = createRequestHold((target) => target.endsWith("/impact/apply"));
    const client = createTestClient({ middleware: [request.middleware] });
    const { engage: hold, release } = holdChanges(client);
    await waitForCacheCurrent(client);
    const ch = await newVirtualChannel(client);
    const [earlier, name] = [id.create(), id.create()];
    request.engage();
    const applied = client.impact.apply(impact.renameChannel(ch.key, name));
    await createTestClient().impact.apply(impact.renameChannel(ch.key, earlier));
    await expect
      .poll(async () => (await channelOf(client, ch.key)).name)
      .toEqual(earlier);
    hold();
    request.release();
    await applied;
    expect((await channelOf(createTestClient(), ch.key)).name).toEqual(name);
    release();
    await expect.poll(async () => (await channelOf(client, ch.key)).name).toEqual(name);
  });

  it("should move a channel out of nested folders when the outer one is not cached", async () => {
    const other = createTestClient();
    const parent = await createChannelGroup(other);
    const outer = await createChannelGroup(other, parent);
    const inner = await createChannelGroup(other, outer);
    const ch = await newVirtualChannel(other, inner);
    const client = createTestClient();
    const { engage: hold } = holdChanges(client);
    await waitForCacheCurrent(client);
    expect((await channelOf(client, ch.key)).group).toEqual(inner.key);
    await groupOf(client, inner.key);
    hold();
    expect(client.groups.store.has(outer.key)).toBe(false);
    await client.impact.apply(impact.ungroupGroups([inner.key, outer.key]));
    expect((await channelOf(createTestClient(), ch.key)).group).toEqual(parent.key);
    expect((await channelOf(client, ch.key)).group).toEqual(parent.key);
  });
});

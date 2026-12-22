// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, id } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import type { channel } from "@/channel";
import { group } from "@/group";
import { impact } from "@/impact";
import { NotFoundError, PlanChangedError, type Synnax } from "@/index";
import {
  createChannelGroup,
  createRequestHold,
  createTestClient,
  holdChanges,
  holdResponses,
  newVirtualChannel,
  waitForCacheCurrent,
} from "@/testutil";

/** Returns a client whose cache learns of no change once hold is called. */
const createHeldClient = async (params?: Parameters<typeof createTestClient>[0]) => {
  const client = createTestClient(params);
  const { engage: hold } = holdChanges(client);
  await waitForCacheCurrent(client);
  return { client, hold };
};

const holdApply = (client: Synnax) =>
  holdResponses(client, "/impact/apply", "transport", "unaryNoRetry");

const groupOf = async (client: Synnax, key: channel.Key) =>
  (await client.channels.retrieve(key)).group;

const parentOf = async (client: Synnax, key: group.Key) =>
  (await client.groups.retrieve({ key })).parent;

describe("impact cache", () => {
  it("should show an ungrouped channel in the parent beside its folders", async () => {
    const { client, hold } = await createHeldClient();
    const parent = await createChannelGroup(client);
    const folder = await createChannelGroup(client, parent);
    const child = await createChannelGroup(client, folder);
    const ch = await newVirtualChannel(client, folder);
    hold();
    await client.impact.apply(impact.ungroupGroups([folder.key]));
    const children = await client.groups.retrieve({
      parents: [group.resourceID(parent.key)],
    });
    expect(children.map(({ key }) => key)).toEqual([child.key]);
    expect(await groupOf(client, ch.key)).toEqual(parent.key);
  });

  it("should move the members of nested folders out of the outermost one", async () => {
    const { client, hold } = await createHeldClient();
    const parent = await createChannelGroup(client);
    const outer = await createChannelGroup(client, parent);
    const inner = await createChannelGroup(client, outer);
    const child = await createChannelGroup(client, inner);
    const ch = await newVirtualChannel(client, inner);
    hold();
    await client.impact.apply(impact.ungroupGroups([inner.key, outer.key]));
    for (const reader of [client, createTestClient()]) {
      expect(await groupOf(reader, ch.key)).toEqual(parent.key);
      expect(await parentOf(reader, child.key)).toEqual(group.resourceID(parent.key));
    }
    await expect(client.groups.retrieve({ key: inner.key })).rejects.toThrow(
      NotFoundError,
    );
  });

  it("should move the members of a top folder out of any folder", async () => {
    const { client, hold } = await createHeldClient();
    const folder = await createChannelGroup(client);
    const child = await createChannelGroup(client, folder);
    const ch = await newVirtualChannel(client, folder);
    hold();
    await client.impact.apply(impact.ungroupGroups([folder.key]));
    expect(await groupOf(client, ch.key)).toBeUndefined();
    expect(await parentOf(client, child.key)).toBeUndefined();
  });

  it("should move and rename channels and folders before the stream does", async () => {
    const { client, hold } = await createHeldClient();
    const parent = await createChannelGroup(client);
    const folder = await createChannelGroup(client);
    const ch = await newVirtualChannel(client);
    const names = { channel: id.create(), folder: id.create() };
    hold();
    await client.impact.apply(impact.moveChannels([ch.key], folder.key));
    await client.impact.apply(impact.renameChannel(ch.key, names.channel));
    await client.impact.apply(impact.moveGroups([folder.key], parent.key));
    await client.impact.apply(impact.renameGroup(folder.key, names.folder));
    expect(await groupOf(client, ch.key)).toEqual(folder.key);
    expect((await client.channels.retrieve(ch.key)).name).toEqual(names.channel);
    expect(await client.groups.retrieve({ key: folder.key })).toMatchObject({
      name: names.folder,
      parent: group.resourceID(parent.key),
    });
    await client.impact.apply(impact.moveChannels([ch.key]));
    await client.impact.apply(impact.moveGroups([folder.key]));
    expect(await groupOf(client, ch.key)).toBeUndefined();
    expect(await parentOf(client, folder.key)).toBeUndefined();
  });

  it("should make the edits of a channel rename before the stream does", async () => {
    const { client, hold } = await createHeldClient();
    const ch = await newVirtualChannel(client);
    const name = id.create();
    hold();
    await client.impact.apply(
      impact.renameChannel(ch.key, name, {
        description: "Inlet pressure",
        dataType: DataType.FLOAT32,
      }),
    );
    const edited = await client.channels.retrieve(ch.key);
    expect(edited.name).toEqual(name);
    expect(edited.description).toEqual("Inlet pressure");
    expect(edited.dataType.equals(DataType.FLOAT32)).toBe(true);
    // An empty description removes it, and an absent edit leaves its field.
    await client.impact.apply(
      impact.renameChannel(ch.key, id.create(), { description: "" }),
    );
    const cleared = await client.channels.retrieve(ch.key);
    expect(cleared.description).toEqual("");
    expect(cleared.dataType.equals(DataType.FLOAT32)).toBe(true);
  });

  it("should drop deleted channels and folders before the stream does", async () => {
    const { client, hold } = await createHeldClient();
    const folder = await createChannelGroup(client);
    const ch = await newVirtualChannel(client);
    hold();
    await client.impact.apply(impact.deleteChannels([ch.key]));
    await client.impact.apply(impact.deleteGroups([folder.key]));
    await expect(client.channels.retrieve(ch.key)).rejects.toThrow(NotFoundError);
    await expect(client.groups.retrieve({ key: folder.key })).rejects.toThrow(
      NotFoundError,
    );
  });

  it("should keep the records when the Core refuses the apply", async () => {
    const { client, hold } = await createHeldClient();
    const outer = await createChannelGroup(client);
    const inner = await createChannelGroup(client, outer);
    const ch = await newVirtualChannel(client, inner);
    hold();
    const change = impact.ungroupGroups([outer.key, inner.key]);
    await expect(client.impact.apply(change, { token: "stale" })).rejects.toThrow(
      PlanChangedError,
    );
    expect(await groupOf(client, ch.key)).toEqual(inner.key);
    expect(await parentOf(client, inner.key)).toEqual(group.resourceID(outer.key));
    expect(await client.groups.retrieve({ key: outer.key })).toEqual(outer);
  });

  it("should show no change until the Core answers", async () => {
    const { client, hold } = await createHeldClient();
    const ch = await newVirtualChannel(client);
    const name = id.create();
    const nameOf = async () => (await client.channels.retrieve(ch.key)).name;
    const response = holdApply(client);
    hold();
    const applied = client.impact.apply(impact.renameChannel(ch.key, name));
    await response.responded;
    expect(await nameOf()).toEqual(ch.name);
    response.release();
    await applied;
    expect(await nameOf()).toEqual(name);
  });

  it("should keep another field that a read changes before the Core commits", async () => {
    const request = createRequestHold((target) => target.endsWith("/impact/apply"));
    const { client, hold } = await createHeldClient({
      middleware: [request.middleware],
    });
    const folder = await createChannelGroup(client);
    const ch = await newVirtualChannel(client);
    hold();
    request.engage();
    const applied = client.impact.apply(impact.moveChannels([ch.key], folder.key));
    const name = id.create();
    await createTestClient().channels.rename(ch.key, name);
    await client.channels.store.retrieve([ch.key], { refresh: true });
    request.release();
    await applied;
    const { name: shown, group: into } = await client.channels.retrieve(ch.key);
    expect({ name: shown, group: into }).toEqual({ name, group: folder.key });
  });

  it("should keep a later change of another client", async () => {
    const { client } = await createHeldClient();
    const ch = await newVirtualChannel(client);
    const response = holdApply(client);
    const applied = client.impact.apply(impact.renameChannel(ch.key, id.create()));
    await response.responded;
    const later = id.create();
    await createTestClient().channels.rename(ch.key, later);
    const nameOf = async () => (await client.channels.retrieve(ch.key)).name;
    await expect.poll(nameOf).toEqual(later);
    response.release();
    await applied;
    expect(await nameOf()).toEqual(later);
  });
});

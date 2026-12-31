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
import { project } from "@/project";
import {
  createChannelGroup,
  createRequestHold,
  createTestClient,
  holdChanges,
  holdResponses,
  newVirtualChannel,
  waitForCacheCurrent,
} from "@/testutil";

/** Returns a client whose cache learns of no change from hold until release. */
const createHeldClient = async (params?: Parameters<typeof createTestClient>[0]) => {
  const client = createTestClient(params);
  const { engage: hold, release } = holdChanges(client);
  await waitForCacheCurrent(client);
  return { client, hold, release };
};

const holdApply = (client: Synnax) =>
  holdResponses(client, "/impact/apply", "transport", "unaryNoRetry");

/** Creates a channel whose handle the Core makes from its name. */
const createNamedChannel = async (client: Synnax) =>
  await client.channels.create({
    name: `Outlet ${id.create()}`,
    dataType: DataType.FLOAT32,
    virtual: true,
  });

const groupOf = async (client: Synnax, key: channel.Key) =>
  (await client.channels.retrieve(key)).group;

const parentOf = async (client: Synnax, key: group.Key) =>
  (await client.groups.retrieve({ key })).parent;

const placeOf = async (client: Synnax, key: channel.Key) => {
  const { handle, group, project } = await client.channels.retrieve(key);
  return { handle, group, project };
};

const folderOf = async (client: Synnax, key: group.Key) => {
  const { handle, parent } = await client.groups.retrieve({ key });
  return { handle, parent };
};

interface Edit {
  /** The change that the client applies. */
  change: impact.Change;
  /**
   * The change that another client makes after it. A rename gives a third name, which
   * shows a cache that goes back to the old record. A move goes back, which shows a
   * cache that takes a record with its old value as not changed.
   */
  later: impact.Change;
  /** Reads the record that both change. */
  read: (client: Synnax) => Promise<unknown>;
}

const EDITS: Array<[string, (client: Synnax) => Promise<Edit>]> = [
  [
    "a channel rename",
    async (client) => {
      const { key } = await newVirtualChannel(client);
      return {
        change: impact.editChannel(key, { handle: id.create() }),
        later: impact.editChannel(key, { handle: id.create() }),
        read: async (c) => await placeOf(c, key),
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
        later: impact.moveChannels([key]),
        read: async (c) => await placeOf(c, key),
      };
    },
  ],
  [
    "a folder rename",
    async (client) => {
      const { key } = await createChannelGroup(client);
      return {
        change: impact.editGroup(key, { handle: id.create().toLowerCase() }),
        later: impact.editGroup(key, { handle: id.create().toLowerCase() }),
        read: async (c) => await folderOf(c, key),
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
        later: impact.moveGroups([key]),
        read: async (c) => await folderOf(c, key),
      };
    },
  ],
  [
    "a channel move to a project",
    async (client) => {
      const { key } = await newVirtualChannel(client);
      const proj = await client.projects.create({ name: id.create() });
      return {
        change: impact.moveToTier({ channels: [key], project: proj.key }),
        later: impact.moveToTier({ channels: [key] }),
        read: async (c) => await placeOf(c, key),
      };
    },
  ],
  [
    "a folder move to a project",
    async (client) => {
      const { key } = await createChannelGroup(client);
      const proj = await client.projects.create({ name: id.create() });
      return {
        change: impact.moveToTier({ groups: [key], project: proj.key }),
        later: impact.moveToTier({ groups: [key] }),
        read: async (c) => await folderOf(c, key),
      };
    },
  ],
];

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

  it("should move channels and folders and change their handles before the stream does", async () => {
    const { client, hold } = await createHeldClient();
    const parent = await createChannelGroup(client);
    const folder = await createChannelGroup(client);
    const ch = await newVirtualChannel(client);
    const handles = { channel: id.create(), folder: id.create().toLowerCase() };
    hold();
    await client.impact.apply(impact.moveChannels([ch.key], folder.key));
    await client.impact.apply(impact.editChannel(ch.key, { handle: handles.channel }));
    await client.impact.apply(impact.moveGroups([folder.key], parent.key));
    await client.impact.apply(impact.editGroup(folder.key, { handle: handles.folder }));
    expect(await groupOf(client, ch.key)).toEqual(folder.key);
    expect((await client.channels.retrieve(ch.key)).handle).toEqual(handles.channel);
    expect(await client.groups.retrieve({ key: folder.key })).toMatchObject({
      handle: handles.folder,
      parent: group.resourceID(parent.key),
    });
    await client.impact.apply(impact.moveChannels([ch.key]));
    await client.impact.apply(impact.moveGroups([folder.key]));
    expect(await groupOf(client, ch.key)).toBeUndefined();
    expect(await parentOf(client, folder.key)).toBeUndefined();
  });

  it("should move channels and folders between tiers before the stream does", async () => {
    const { client, hold } = await createHeldClient();
    const { key: proj } = await client.projects.create({ name: id.create() });
    const folder = await createChannelGroup(client);
    const { key } = await newVirtualChannel(client);
    const move = { channels: [key], groups: [folder.key] };
    hold();
    await client.impact.apply(impact.moveToTier({ ...move, project: proj }));
    expect((await client.channels.retrieve(key)).project).toEqual(proj);
    expect(await parentOf(client, folder.key)).toEqual(project.resourceID(proj));
    await client.impact.apply(impact.moveToTier(move));
    expect((await client.channels.retrieve(key)).project).toBeUndefined();
    expect(await parentOf(client, folder.key)).toBeUndefined();
  });

  it("should make the edits of a new channel handle before the stream does", async () => {
    const { client, hold } = await createHeldClient();
    const ch = await newVirtualChannel(client);
    const handle = id.create();
    hold();
    await client.impact.apply(
      impact.editChannel(ch.key, {
        handle,
        name: "Inlet pressure",
        description: "Upstream of the filter",
        dataType: DataType.FLOAT32,
      }),
    );
    const edited = await client.channels.retrieve(ch.key);
    expect(edited.handle).toEqual(handle);
    expect(edited.name).toEqual("Inlet pressure");
    expect(edited.description).toEqual("Upstream of the filter");
    expect(edited.dataType.equals(DataType.FLOAT32)).toBe(true);
    // An empty text removes it, and an absent edit leaves its field.
    await client.impact.apply(
      impact.editChannel(ch.key, { handle: id.create(), name: "", description: "" }),
    );
    const cleared = await client.channels.retrieve(ch.key);
    expect(cleared.name).toEqual("");
    expect(cleared.description).toEqual("");
    expect(cleared.dataType.equals(DataType.FLOAT32)).toBe(true);
  });

  it("should show the handles that new names give before the stream does", async () => {
    const { client, hold } = await createHeldClient();
    const ch = await createNamedChannel(client);
    const folder = await client.groups.create({
      name: `Tank ${id.create()}`,
      scope: "channel",
    });
    const suffix = id.create();
    hold();
    await client.impact.apply(impact.editChannel(ch.key, { name: `Inlet ${suffix}` }));
    await client.impact.apply(impact.editGroup(folder.key, { name: `Pad ${suffix}` }));
    expect(await client.channels.retrieve(ch.key)).toMatchObject({
      name: `Inlet ${suffix}`,
      handle: `inlet_${suffix}`.toLowerCase(),
    });
    expect(await client.groups.retrieve({ key: folder.key })).toMatchObject({
      name: `Pad ${suffix}`,
      handle: `pad_${suffix}`.toLowerCase(),
    });
  });

  it("should keep the handle of a channel in the cache when the new one is taken", async () => {
    const { client, hold } = await createHeldClient();
    const holder = await createNamedChannel(client);
    const ch = await createNamedChannel(client);
    hold();
    await client.impact.apply(impact.editChannel(ch.key, { name: holder.name }));
    expect(await client.channels.retrieve(ch.key)).toMatchObject({
      name: holder.name,
      handle: ch.handle,
    });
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
    const handle = id.create();
    const handleOf = async () => (await client.channels.retrieve(ch.key)).handle;
    const response = holdApply(client);
    hold();
    const applied = client.impact.apply(impact.editChannel(ch.key, { handle }));
    await response.responded;
    expect(await handleOf()).toEqual(ch.handle);
    response.release();
    await applied;
    expect(await handleOf()).toEqual(handle);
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

  it.each(EDITS)("should keep a change of another client after %s", async (_, edit) => {
    const { client } = await createHeldClient();
    const { change, later, read } = await edit(client);
    const before = await read(client);
    const response = holdApply(client);
    const applied = client.impact.apply(change);
    await expect.poll(async () => await read(client)).not.toEqual(before);
    await response.responded;
    const other = createTestClient();
    await other.impact.apply(later);
    const expected = await read(other);
    await expect.poll(async () => await read(client)).toEqual(expected);
    response.release();
    await applied;
    expect(await read(client)).toEqual(expected);
    expect(await read(createTestClient())).toEqual(expected);
  });

  it("should show a rename that the Core commits after another client once its frame lands", async () => {
    const request = createRequestHold((target) => target.endsWith("/impact/apply"));
    const { client, hold, release } = await createHeldClient({
      middleware: [request.middleware],
    });
    const ch = await newVirtualChannel(client);
    const [earlier, name] = [id.create(), id.create()];
    request.engage();
    const applied = client.impact.apply(impact.editChannel(ch.key, { handle: name }));
    await createTestClient().impact.apply(
      impact.editChannel(ch.key, { handle: earlier }),
    );
    await expect
      .poll(async () => (await placeOf(client, ch.key)).handle)
      .toEqual(earlier);
    hold();
    request.release();
    await applied;
    expect((await placeOf(createTestClient(), ch.key)).handle).toEqual(name);
    release();
    await expect.poll(async () => (await placeOf(client, ch.key)).handle).toEqual(name);
  });

  it("should move a channel out of nested folders when the outer one is not cached", async () => {
    const other = createTestClient();
    const parent = await createChannelGroup(other);
    const outer = await createChannelGroup(other, parent);
    const inner = await createChannelGroup(other, outer);
    const ch = await newVirtualChannel(other, inner);
    const { client, hold } = await createHeldClient();
    expect(await groupOf(client, ch.key)).toEqual(inner.key);
    await folderOf(client, inner.key);
    hold();
    expect(client.groups.store.has(outer.key)).toBe(false);
    await client.impact.apply(impact.ungroupGroups([inner.key, outer.key]));
    expect(await groupOf(createTestClient(), ch.key)).toEqual(parent.key);
    expect(await groupOf(client, ch.key)).toEqual(parent.key);
  });
});

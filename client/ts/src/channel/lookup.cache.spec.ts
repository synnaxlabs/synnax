// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { readFileSync } from "node:fs";

import { DataType, id } from "@synnaxlabs/x";
import { beforeAll, describe, expect, it, vi } from "vitest";
import { z } from "zod";

import { channel } from "@/channel";
import { group } from "@/group";
import {
  DisconnectedError,
  NotFoundError,
  PathError,
  type Synnax,
  ValidationError,
} from "@/index";
import { task } from "@/task";
import {
  createTestClient,
  failRequests,
  holdRequests,
  requestsTo,
  spyOnSend,
  waitForStreamLive,
} from "@/testutil";

const remote = createTestClient();

// The Core's path spec runs the same cases.
const VECTORS_URL = new URL(
  "../../../../core/testdata/paths/vectors.json",
  import.meta.url,
);

const vectorsZ = z.object({
  cases: z
    .object({
      name: z.string(),
      folders: z.string().array(),
      channel: z.string(),
      path: z.string(),
    })
    .array(),
});

const { cases } = vectorsZ.parse(JSON.parse(readFileSync(VECTORS_URL, "utf-8")));

/** @returns a client whose change stream is live. */
const createLiveClient = async (
  params?: Parameters<typeof createTestClient>[0],
): Promise<Synnax> => {
  const c = createTestClient(params);
  await waitForStreamLive(c.connection);
  return c;
};

/** @returns how many channel retrieves the spied client sent. */
const retrieves = (send: ReturnType<typeof spyOnSend>): number =>
  requestsTo(send, "/channel/retrieve").length;

/** Waits until the client holds each folder above the folder, which a lookup reads. */
const waitForFolders = async (c: Synnax, folder?: group.Group): Promise<void> => {
  if (folder == null) return;
  await expect.poll(() => c.groups.getCachedPath(folder.key)).toBeDefined();
};

const createFolder = async (c: Synnax, parent?: group.Group): Promise<group.Group> =>
  await c.groups.create(
    parent == null
      ? { name: id.create(), scope: "channel" }
      : { name: id.create(), parent: group.resourceID(parent.key) },
  );

const createChannel = async (
  c: Synnax,
  name: string = `ch_${id.create()}`,
  folder?: group.Group,
): Promise<channel.Channel> =>
  await c.channels.create({
    name,
    dataType: DataType.FLOAT32,
    virtual: true,
    group: folder?.key,
  });

describe("channel lookup cache", () => {
  beforeAll(async () => await waitForStreamLive(remote.connection));

  it.each(cases)(
    "should look up $name from the cache once the Core answers it",
    async ({ folders, channel: name, path }) => {
      // A case with no folders makes its channel at the top.
      const top = folders.length === 0 ? undefined : await createFolder(remote);
      let parent = top;
      for (const folder of folders)
        parent = await remote.groups.create({
          name: folder,
          parent: group.resourceID((parent as group.Group).key),
        });
      const suffix = `_${id.create()}`;
      const ch = await createChannel(remote, `${name}${suffix}`, parent);
      const full = `${top == null ? "" : `${top.name}.`}${path}${suffix}`;
      // The change stream told this client of no folder and no channel.
      const local = await createLiveClient();
      const send = spyOnSend(local);
      const [first] = await local.channels.lookUp([full]);
      expect(first.key).toEqual(ch.key);
      expect(retrieves(send)).toEqual(1);
      await waitForFolders(local, parent);
      send.mockClear();
      const [again] = await local.channels.lookUp([full], { includePath: true });
      expect(again.key).toEqual(ch.key);
      expect(again.path).toEqual(full);
      expect(retrieves(send)).toEqual(0);
    },
  );

  it("should look up a top-level channel that the client created with no request", async () => {
    const local = await createLiveClient();
    const ch = await createChannel(local);
    const send = spyOnSend(local);
    const found = await local.channels.lookUp([ch.name, ch.key, String(ch.key)]);
    expect(found.map(({ key }) => key)).toEqual([ch.key, ch.key, ch.key]);
    expect((await local.channels.retrieve(ch.name)).key).toEqual(ch.key);
    expect(retrieves(send)).toEqual(0);
  });

  it("should look up text of digits with zeros before them as a cached key", async () => {
    const local = await createLiveClient();
    const ch = await createChannel(local);
    const send = spyOnSend(local);
    const [found] = await local.channels.lookUp([`00${ch.key}`]);
    expect(found.key).toEqual(ch.key);
    expect(retrieves(send)).toEqual(0);
  });

  it("should send text of digits past the key range to the Core, which reads it as a path", async () => {
    const local = await createLiveClient();
    const send = spyOnSend(local);
    await expect(local.channels.lookUp(["4294967296"])).rejects.toThrow(
      new NotFoundError("4294967296 does not exist"),
    );
    expect(retrieves(send)).toEqual(1);
  });

  it("should look up text in another normal form from the cache", async () => {
    const local = await createLiveClient();
    const suffix = id.create();
    const folder = await local.groups.create({
      name: `Caf\u00E9_${suffix}`,
      scope: "channel",
    });
    // A channel name holds only letters, digits, and underscores, so only a folder name
    // can hold a letter with a mark.
    const ch = await createChannel(local, undefined, folder);
    await local.channels.lookUp([`Caf\u00E9_${suffix}.${ch.name}`]);
    const send = spyOnSend(local);
    const [found] = await local.channels.lookUp([`Cafe\u0301_${suffix}.${ch.name}`]);
    expect(found.key).toEqual(ch.key);
    expect(retrieves(send)).toEqual(0);
  });

  it("should send a path through a folder that the client does not hold to the Core once", async () => {
    const folder = await createFolder(remote);
    const ch = await createChannel(remote, undefined, folder);
    const path = `${folder.name}.${ch.name}`;
    // This client holds the channel, but not its folder.
    const local = await createLiveClient();
    await local.channels.retrieve(ch.key);
    const send = spyOnSend(local);
    await local.channels.lookUp([path]);
    expect(retrieves(send)).toEqual(1);
    await waitForFolders(local, folder);
    send.mockClear();
    const [found] = await local.channels.lookUp([path]);
    expect(found.key).toEqual(ch.key);
    expect(retrieves(send)).toEqual(0);
  });

  it("should send a cached key with no known path to the Core when the lookup asks for paths", async () => {
    const folder = await createFolder(remote);
    const ch = await createChannel(remote, undefined, folder);
    // This client holds the channel, but no path that the Core sent for it.
    const local = await createLiveClient();
    await local.channels.retrieve(ch.key);
    const top = await createChannel(local);
    const send = spyOnSend(local);
    const [, found] = await local.channels.lookUp([top.name, ch.key], {
      includePath: true,
    });
    expect(found.path).toEqual(`${folder.name}.${ch.name}`);
    expect(retrieves(send)).toEqual(1);
    await waitForFolders(local, folder);
  });

  it("should report no failed read of the folders while the client is offline", async () => {
    const folder = await createFolder(remote);
    const ch = await createChannel(remote, undefined, folder);
    const path = `${folder.name}.${ch.name}`;
    const onInternalError = vi.fn();
    const local = await createLiveClient({ onInternalError });
    let offline = true;
    let failed = 0;
    failRequests(
      local,
      (target) => {
        if (!offline || target !== "/group/retrieve") return false;
        failed++;
        return true;
      },
      new DisconnectedError("offline"),
    );
    await local.channels.lookUp([path]);
    await expect.poll(() => failed).toBeGreaterThan(0);
    offline = false;
    // The client holds no folder, so this lookup goes to the Core, and the failed read
    // settles during that request.
    await local.channels.lookUp([path]);
    await waitForFolders(local, folder);
    expect(onInternalError).not.toHaveBeenCalled();
  });

  it("should send each lookup to the Core when the client has no change stream", async () => {
    const local = createTestClient({ cache: false });
    const ch = await createChannel(local);
    const send = spyOnSend(local);
    await local.channels.lookUp([ch.name]);
    await local.channels.lookUp([ch.name]);
    expect(retrieves(send)).toEqual(2);
  });

  it("should keep the answer of the Core when the read of the folders fails", async () => {
    const folder = await createFolder(remote);
    const ch = await createChannel(remote, undefined, folder);
    const path = `${folder.name}.${ch.name}`;
    const onInternalError = vi.fn();
    const local = await createLiveClient({ onInternalError });
    const refused = new Error("refused");
    failRequests(local, "/group/retrieve", refused);
    const [found] = await local.channels.lookUp([path], { includePath: true });
    expect(found.key).toEqual(ch.key);
    expect(found.path).toEqual(path);
    await expect
      .poll(() => onInternalError.mock.calls.map(([err]) => err))
      .toContainEqual(
        new Error("failed to read the folders of channel paths", { cause: refused }),
      );
  });

  it("should send a lookup to the Core when two cached channels match it", async () => {
    const local = await createLiveClient();
    const ch = await createChannel(local);
    const other = await createChannel(local);
    // A Core with no name rule can hold two channels of one name, and a cache that lags
    // can too.
    local.channels.store.set([
      new channel.Channel({ ...other.payload, name: ch.name }),
    ]);
    const send = spyOnSend(local);
    const [found] = await local.channels.lookUp([ch.name]);
    expect(found.key).toEqual(ch.key);
    expect(retrieves(send)).toEqual(1);
  });

  it("should send every lookup in order to the Core when one lookup misses", async () => {
    // The change stream never tells the client of a channel made before it connects.
    const missed = await createChannel(remote);
    const local = await createLiveClient();
    const cached = await createChannel(local);
    const send = spyOnSend(local);
    const lookups = [cached.name, missed.name, cached.key];
    const found = await local.channels.lookUp(lookups);
    expect(found.map(({ key }) => key)).toEqual([cached.key, missed.key, cached.key]);
    expect(requestsTo(send, "/channel/retrieve")).toEqual([
      {
        where: {
          or: [
            { path: { eq: cached.name } },
            { path: { eq: missed.name } },
            { key: { eq: cached.key } },
          ],
        },
        strict: true,
        includePath: true,
      },
    ]);
  });

  describe("edits that the Core has not applied", () => {
    it("should send a name that a pending rename gives to the Core", async () => {
      // The change stream never tells the client of a channel made before it connects.
      const other = await createChannel(remote);
      const local = await createLiveClient();
      const ch = await createChannel(local);
      const hold = holdRequests(local, "/channel/dispatch");
      const renaming = local.channels.rename(ch.key, other.name);
      await expect
        .poll(() => local.channels.store.get(ch.key)?.name)
        .toEqual(other.name);
      const send = spyOnSend(local);
      const [found] = await local.channels.lookUp([other.name]);
      expect(found.key).toEqual(other.key);
      expect(retrieves(send)).toEqual(1);
      hold.release();
      await expect(renaming).rejects.toThrow(
        new PathError(
          ["0", "name"],
          new ValidationError(`channel with name '${other.name}' already exists`),
        ),
      );
    });

    it("should send a path that a pending folder rename gives to the Core", async () => {
      const folder = await createFolder(remote);
      const ch = await createChannel(remote, undefined, folder);
      const path = `${folder.name}.${ch.name}`;
      const local = await createLiveClient();
      await local.channels.lookUp([path]);
      await waitForFolders(local, folder);
      const hold = holdRequests(local, "/group/dispatch");
      const renamed = id.create();
      const renaming = local.groups.rename(folder.key, renamed);
      await expect
        .poll(() => local.groups.store.get(folder.key)?.name)
        .toEqual(renamed);
      const send = spyOnSend(local);
      const moved = `${renamed}.${ch.name}`;
      await expect(local.channels.lookUp([moved])).rejects.toThrow(
        new NotFoundError(`${moved} does not exist. Did you mean ${path}?`),
      );
      expect(retrieves(send)).toEqual(1);
      hold.release();
      await renaming;
    });
  });

  describe("change events", () => {
    /**
     * Makes a channel in a folder with the remote client, and looks it up once with a
     * new client, which reads the folder after the Core answers.
     */
    const createLookedUp = async () => {
      const folder = await createFolder(remote);
      const ch = await createChannel(remote, undefined, folder);
      const local = await createLiveClient();
      const path = `${folder.name}.${ch.name}`;
      expect((await local.channels.lookUp([path]))[0].key).toEqual(ch.key);
      await waitForFolders(local, folder);
      return { local, folder, ch, path };
    };

    it("should look up a renamed channel by its new path and not its old one", async () => {
      const { local, folder, ch, path } = await createLookedUp();
      const renamed = `ch_${id.create()}`;
      await remote.channels.rename(ch.key, renamed);
      await expect.poll(() => local.channels.store.get(ch.key)?.name).toEqual(renamed);
      const send = spyOnSend(local);
      const [found] = await local.channels.lookUp([`${folder.name}.${renamed}`]);
      expect(found.key).toEqual(ch.key);
      expect(retrieves(send)).toEqual(0);
      await expect(local.channels.lookUp([path])).rejects.toThrow(
        new NotFoundError(`${path} does not exist`),
      );
      expect(retrieves(send)).toEqual(1);
    });

    it("should send the old path of a channel moved to another folder to the Core, where it fails", async () => {
      const { local, ch, path } = await createLookedUp();
      const into = await createFolder(remote);
      const moved = `${into.name}.${ch.name}`;
      await remote.batch.send(remote.channels.setGroupRequest(ch.key, into.key));
      await expect
        .poll(() => local.channels.store.get(ch.key)?.group)
        .toEqual(into.key);
      const send = spyOnSend(local);
      await expect(local.channels.lookUp([path])).rejects.toThrow(
        new NotFoundError(`${path} does not exist. Did you mean ${moved}?`),
      );
      expect(retrieves(send)).toEqual(1);
      expect((await local.channels.lookUp([moved]))[0].key).toEqual(ch.key);
      await waitForFolders(local, into);
      send.mockClear();
      const [found] = await local.channels.lookUp([moved]);
      expect(found.key).toEqual(ch.key);
      expect(retrieves(send)).toEqual(0);
    });

    it("should send the old path of a renamed folder to the Core, where it fails", async () => {
      const { local, folder, ch, path } = await createLookedUp();
      const renamed = id.create();
      await remote.groups.rename(folder.key, renamed);
      await expect
        .poll(() => local.groups.store.get(folder.key)?.name)
        .toEqual(renamed);
      const send = spyOnSend(local);
      await expect(local.channels.lookUp([path])).rejects.toThrow(
        new NotFoundError(
          `${path} does not exist. Did you mean ${renamed}.${ch.name}?`,
        ),
      );
      expect(retrieves(send)).toEqual(1);
      send.mockClear();
      const [found] = await local.channels.lookUp([`${renamed}.${ch.name}`]);
      expect(found.key).toEqual(ch.key);
      expect(retrieves(send)).toEqual(0);
    });

    it("should send the old path of a moved folder to the Core, where it fails", async () => {
      const { local, folder, ch, path } = await createLookedUp();
      const into = await createFolder(remote);
      const moved = `${into.name}.${path}`;
      await remote.groups.setParent(folder.key, group.resourceID(into.key));
      await expect
        .poll(() => local.groups.store.get(folder.key)?.parent?.key)
        .toEqual(into.key);
      const send = spyOnSend(local);
      await expect(local.channels.lookUp([path])).rejects.toThrow(
        new NotFoundError(`${path} does not exist. Did you mean ${moved}?`),
      );
      expect(retrieves(send)).toEqual(1);
      expect((await local.channels.lookUp([moved]))[0].key).toEqual(ch.key);
      await waitForFolders(local, folder);
      send.mockClear();
      const [found] = await local.channels.lookUp([moved]);
      expect(found.key).toEqual(ch.key);
      expect(retrieves(send)).toEqual(0);
    });

    it("should send the path of a deleted channel to the Core, where it fails", async () => {
      const { local, ch, path } = await createLookedUp();
      await remote.channels.delete(ch.key);
      await expect.poll(() => local.channels.store.has(ch.key)).toBe(false);
      const send = spyOnSend(local);
      await expect(local.channels.lookUp([path])).rejects.toThrow(
        new NotFoundError(`${path} does not exist`),
      );
      expect(retrieves(send)).toEqual(1);
    });
  });

  describe("streams", () => {
    it("should open a writer to the task command channel again with no lookup", async () => {
      const local = await createLiveClient();
      await (await local.openWriter(task.COMMAND_CHANNEL_NAME)).close();
      const send = spyOnSend(local);
      await (await local.openWriter(task.COMMAND_CHANNEL_NAME)).close();
      expect(retrieves(send)).toEqual(0);
    });

    it("should open a streamer on a path again with no lookup", async () => {
      const folder = await createFolder(remote);
      const ch = await createChannel(remote, undefined, folder);
      const path = `${folder.name}.${ch.name}`;
      const local = await createLiveClient();
      (await local.openStreamer([path])).close();
      await waitForFolders(local, folder);
      const send = spyOnSend(local);
      const streamer = await local.openStreamer([path]);
      streamer.close();
      expect(retrieves(send)).toEqual(0);
    });
  });
});

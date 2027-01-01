// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, id } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { beforeAll, describe, expect, it, vi } from "vitest";

import { channel } from "@/channel";
import { group } from "@/group";
import {
  DisconnectedError,
  InternalError,
  NotFoundError,
  PathError,
  type Synnax,
  ValidationError,
} from "@/index";
import { task } from "@/task";
import {
  countRequests,
  createTestClient,
  failRequests,
  holdRequests,
  RECONCILE_RETRY,
  type RequestCount,
  requestsTo,
  spyOnSend,
  waitForCacheCurrent,
  waitForStreamLive,
} from "@/testutil";

const remote = createTestClient();

/** @returns a client whose cache is current. */
const createCurrentClient = async (
  params?: Parameters<typeof createTestClient>[0],
): Promise<Synnax> => {
  const c = createTestClient(params);
  await waitForStreamLive(c.connection);
  await waitForCacheCurrent(c);
  return c;
};

/** The keys of the channels that this file creates. */
const created = new Set<channel.Key>();

/**
 * @returns the channel retrieves in the count that can name a channel of this file. The
 * client fetches a channel that it does not hold when another spec file renames or
 * moves it, so a retrieve of only other keys does not count.
 */
const ownRetrieves = (count: RequestCount): unknown[] =>
  count.to("/channel/retrieve").filter((req) => {
    const named = channel.retrieveRequestZ.parse(req).where?.key?.in;
    return named == null || named.some((key) => created.has(key));
  });

/** @returns how many retrieves in the count can name a channel of this file. */
const retrieves = (count: RequestCount): number => ownRetrieves(count).length;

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
): Promise<channel.Channel> => {
  const ch = await c.channels.create({
    name,
    dataType: DataType.FLOAT32,
    virtual: true,
    group: folder?.key,
  });
  created.add(ch.key);
  return ch;
};

describe("channel lookup cache", { retry: RECONCILE_RETRY }, () => {
  beforeAll(async () => await waitForStreamLive(remote.connection));

  it("should look up a top-level channel that the client created with no request", async () => {
    const local = await createCurrentClient();
    const ch = await createChannel(local);
    const count = await countRequests(local);
    const found = await local.channels.lookUp([ch.handle, ch.key, ch.handle]);
    expect(found.map(({ key }) => key)).toEqual([ch.key, ch.key, ch.key]);
    expect((await local.channels.retrieve(ch.handle)).key).toEqual(ch.key);
    expect(retrieves(count)).toEqual(0);
  });

  it("should look up a path in any case, from the Core and from the cache", async () => {
    const folder = await createFolder(remote);
    const ch = await createChannel(remote, undefined, folder);
    const path = `${folder.handle}.${ch.handle}`.toUpperCase();
    const local = await createCurrentClient();
    const keysOf = async () => [
      (await local.channels.retrieve(path)).key,
      ...(await local.channels.retrieve([path])).map(({ key }) => key),
      ...(await local.channels.lookUp([path])).map(({ key }) => key),
    ];
    expect(await keysOf()).toEqual([ch.key, ch.key, ch.key]);
    await waitForFolders(local, folder);
    const count = await countRequests(local);
    expect(await keysOf()).toEqual([ch.key, ch.key, ch.key]);
    expect(retrieves(count)).toEqual(0);
  });

  it("should send text of digits to the Core as a path, also the text of a cached key", async () => {
    const local = await createCurrentClient();
    const ch = await createChannel(local);
    const count = await countRequests(local);
    await expect(local.channels.lookUp([String(ch.key)])).rejects.toThrow(
      new NotFoundError(`channel ${ch.key} does not exist`),
    );
    expect(retrieves(count)).toEqual(1);
  });

  it("should send a path through a folder that the client does not hold to the Core once", async () => {
    const folder = await createFolder(remote);
    const ch = await createChannel(remote, undefined, folder);
    const path = `${folder.handle}.${ch.handle}`;
    // This client holds the channel, but not its folder.
    const local = await createCurrentClient();
    await local.channels.retrieve(ch.key);
    const count = await countRequests(local);
    await local.channels.lookUp([path]);
    expect(retrieves(count)).toEqual(1);
    await waitForFolders(local, folder);
    await count.clear();
    const found = mustAt(await local.channels.lookUp([path]), 0);
    expect(found.key).toEqual(ch.key);
    expect(retrieves(count)).toEqual(0);
  });

  it("should send a cached key with no known path to the Core when the lookup asks for paths", async () => {
    const folder = await createFolder(remote);
    const ch = await createChannel(remote, undefined, folder);
    // This client holds the channel, but no path that the Core sent for it.
    const local = await createCurrentClient();
    await local.channels.retrieve(ch.key);
    const top = await createChannel(local);
    const count = await countRequests(local);
    const found = mustAt(
      await local.channels.lookUp([top.handle, ch.key], { includePath: true }),
      1,
    );
    expect(found.path).toEqual(`${folder.handle}.${ch.handle}`);
    expect(retrieves(count)).toEqual(1);
    await waitForFolders(local, folder);
  });

  it("should report no failed read of the folders while the client is offline", async () => {
    const folder = await createFolder(remote);
    const ch = await createChannel(remote, undefined, folder);
    const path = `${folder.handle}.${ch.handle}`;
    const onInternalError = vi.fn();
    const local = await createCurrentClient({ onInternalError });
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
    await local.channels.lookUp([ch.handle]);
    await local.channels.lookUp([ch.handle]);
    expect(requestsTo(send, "/channel/retrieve")).toHaveLength(2);
  });

  it("should send a path that the Core has not sent for its channel to the Core once", async () => {
    const folder = await createFolder(remote);
    const first = await createChannel(remote, undefined, folder);
    const second = await createChannel(remote, undefined, folder);
    const local = await createCurrentClient();
    await local.channels.lookUp([`${folder.handle}.${first.handle}`]);
    await waitForFolders(local, folder);
    // The client holds the folder, and holds the second channel only by its key.
    await local.channels.retrieve(second.key);
    const count = await countRequests(local);
    const path = `${folder.handle}.${second.handle}`;
    await local.channels.lookUp([path]);
    expect(retrieves(count)).toEqual(1);
    await count.clear();
    const found = mustAt(await local.channels.lookUp([path]), 0);
    expect(found.key).toEqual(second.key);
    expect(retrieves(count)).toEqual(0);
  });

  it("should keep the answer of the Core when the read of the folders fails", async () => {
    const folder = await createFolder(remote);
    const ch = await createChannel(remote, undefined, folder);
    const path = `${folder.handle}.${ch.handle}`;
    const onInternalError = vi.fn();
    const local = await createCurrentClient({ onInternalError });
    const refused = new Error("refused");
    failRequests(local, "/group/retrieve", refused);
    const found = mustAt(await local.channels.lookUp([path], { includePath: true }), 0);
    expect(found.key).toEqual(ch.key);
    expect(found.path).toEqual(path);
    await expect
      .poll(() => onInternalError.mock.calls.map(([err]) => err))
      .toContainEqual(
        expect.objectContaining({
          message: "Failed to load some records",
          subject: "Channels",
          cause: new Error("failed to read the folders of channel paths", {
            cause: refused,
          }),
        }),
      );
    const reported = onInternalError.mock.calls
      .map(([err]) => err)
      .find((err) => err.message === "Failed to load some records");
    expect(InternalError.matches(reported)).toBe(true);
  });

  it("should send a lookup to the Core when two cached channels match it", async () => {
    const local = await createCurrentClient();
    const ch = await createChannel(local);
    const other = await createChannel(local);
    const count = await countRequests(local);
    // A cache that lags can hold two channels of one handle.
    local.channels.store.set([
      new channel.Channel({ ...other.payload, handle: ch.handle }),
    ]);
    const found = mustAt(await local.channels.lookUp([ch.handle]), 0);
    expect(found.key).toEqual(ch.key);
    expect(retrieves(count)).toEqual(1);
  });

  it("should send every lookup in order to the Core when one lookup misses", async () => {
    // The change stream never tells the client of a channel made before it connects.
    const missed = await createChannel(remote);
    const local = await createCurrentClient();
    const cached = await createChannel(local);
    const count = await countRequests(local);
    const lookups = [cached.handle, missed.handle, cached.key];
    const found = await local.channels.lookUp(lookups);
    expect(found.map(({ key }) => key)).toEqual([cached.key, missed.key, cached.key]);
    expect(ownRetrieves(count)).toEqual([
      {
        where: {
          or: [
            { path: { eq: cached.handle } },
            { path: { eq: missed.handle } },
            { key: { eq: cached.key } },
          ],
        },
        strict: true,
        includePath: true,
      },
    ]);
  });

  describe("lists", () => {
    it("should retrieve a list of paths that the Core answered again with no request", async () => {
      const folder = await createFolder(remote);
      const first = await createChannel(remote, undefined, folder);
      const second = await createChannel(remote, undefined, folder);
      const top = await createChannel(remote);
      const local = await createCurrentClient();
      const paths = [
        `${folder.handle}.${first.handle}`,
        top.handle,
        `${folder.handle}.${second.handle}`,
      ];
      const count = await countRequests(local);
      const fromCore = await local.channels.retrieve(paths);
      expect(fromCore.map(({ key }) => key)).toEqual([first.key, top.key, second.key]);
      expect(retrieves(count)).toEqual(1);
      await waitForFolders(local, folder);
      await count.clear();
      const cached = await local.channels.retrieve(paths);
      expect(cached.map(({ payload }) => payload)).toEqual(
        fromCore.map(({ payload }) => payload),
      );
      expect(retrieves(count)).toEqual(0);
    });

    it("should return each channel once, at the first lookup that finds it", async () => {
      const folder = await createFolder(remote);
      const first = await createChannel(remote, undefined, folder);
      const top = await createChannel(remote);
      const last = await createChannel(remote, undefined, folder);
      // The Core does not keep the order of the lookups.
      const lookups = [
        `${folder.handle}.${first.handle}`,
        last.key,
        top.handle,
        `${folder.handle}.${first.handle}`,
        `${folder.handle}.${last.handle}`,
        top.handle,
      ];
      const want = [first.key, last.key, top.key];
      const keysOf = async (c: Synnax) =>
        (await c.channels.retrieve(lookups)).map(({ key }) => key);
      expect(await keysOf(createTestClient({ cache: false }))).toEqual(want);
      const local = await createCurrentClient();
      expect(await keysOf(local)).toEqual(want);
      await waitForFolders(local, folder);
      const count = await countRequests(local);
      expect(await keysOf(local)).toEqual(want);
      expect(retrieves(count)).toEqual(0);
    });

    it("should send the whole list to the Core when a path misses the cache", async () => {
      const missed = await createChannel(remote);
      const local = await createCurrentClient();
      const cached = await createChannel(local);
      const absent = `ch_${id.create()}`;
      const count = await countRequests(local);
      const found = await local.channels.retrieve([
        cached.handle,
        missed.handle,
        absent,
      ]);
      expect(found.map(({ key }) => key)).toEqual([cached.key, missed.key]);
      expect(ownRetrieves(count)).toEqual([
        {
          where: { path: { in: [cached.handle, missed.handle, absent] } },
          includePath: true,
        },
      ]);
    });

    it("should send the whole list to the Core when two cached channels match a path", async () => {
      const local = await createCurrentClient();
      const ch = await createChannel(local);
      const other = await createChannel(local);
      const top = await createChannel(local);
      const count = await countRequests(local);
      local.channels.store.set([
        new channel.Channel({ ...other.payload, handle: ch.handle }),
      ]);
      const found = await local.channels.retrieve([top.handle, ch.handle]);
      expect(found.map(({ key }) => key)).toEqual([top.key, ch.key]);
      expect(retrieves(count)).toEqual(1);
    });

    it("should send the whole list to the Core when a pending rename gives a name", async () => {
      const other = await createChannel(remote);
      const local = await createCurrentClient();
      const ch = await createChannel(local);
      const top = await createChannel(local);
      const hold = holdRequests(local, "/channel/dispatch");
      const renaming = local.channels.dispatch(
        ch.key,
        channel.set({ path: ["handle"], value: other.handle }),
      );
      await expect
        .poll(() => local.channels.store.get(ch.key)?.handle)
        .toEqual(other.handle);
      const count = await countRequests(local);
      const found = await local.channels.retrieve([top.handle, other.handle]);
      expect(found.map(({ key }) => key)).toEqual([top.key, other.key]);
      expect(retrieves(count)).toEqual(1);
      hold.release();
      await expect(renaming).rejects.toThrow(
        new PathError(
          ["0", "handle"],
          new ValidationError(
            `a channel with the handle ${other.handle} already exists`,
          ),
        ),
      );
    });

    it("should send each list to the Core when the client has no change stream", async () => {
      const local = createTestClient({ cache: false });
      const ch = await createChannel(local);
      const send = spyOnSend(local);
      await local.channels.retrieve([ch.handle]);
      await local.channels.retrieve([ch.handle]);
      expect(requestsTo(send, "/channel/retrieve")).toHaveLength(2);
    });
  });

  describe("edits that the Core has not applied", () => {
    it("should send a name that a pending rename gives to the Core", async () => {
      const other = await createChannel(remote);
      const local = await createCurrentClient();
      const ch = await createChannel(local);
      const hold = holdRequests(local, "/channel/dispatch");
      const renaming = local.channels.dispatch(
        ch.key,
        channel.set({ path: ["handle"], value: other.handle }),
      );
      await expect
        .poll(() => local.channels.store.get(ch.key)?.handle)
        .toEqual(other.handle);
      const count = await countRequests(local);
      const found = mustAt(await local.channels.lookUp([other.handle]), 0);
      expect(found.key).toEqual(other.key);
      expect(retrieves(count)).toEqual(1);
      hold.release();
      await expect(renaming).rejects.toThrow(
        new PathError(
          ["0", "handle"],
          new ValidationError(
            `a channel with the handle ${other.handle} already exists`,
          ),
        ),
      );
    });

    it("should send a path that a pending folder rename gives to the Core", async () => {
      const folder = await createFolder(remote);
      const ch = await createChannel(remote, undefined, folder);
      const path = `${folder.handle}.${ch.handle}`;
      const local = await createCurrentClient();
      await local.channels.lookUp([path]);
      await waitForFolders(local, folder);
      const hold = holdRequests(local, "/group/dispatch");
      const renamed = id.create().toLowerCase();
      const renaming = local.groups.dispatch(
        folder.key,
        group.set({ path: ["handle"], value: renamed }),
      );
      await expect
        .poll(() => local.groups.store.get(folder.key)?.handle)
        .toEqual(renamed);
      const count = await countRequests(local);
      const moved = `${renamed}.${ch.handle}`;
      await expect(local.channels.lookUp([moved])).rejects.toThrow(
        new NotFoundError(`channel ${moved} does not exist. Did you mean ${path}?`),
      );
      expect(retrieves(count)).toEqual(1);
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
      const local = await createCurrentClient();
      const path = `${folder.handle}.${ch.handle}`;
      expect(mustAt(await local.channels.lookUp([path]), 0).key).toEqual(ch.key);
      await waitForFolders(local, folder);
      return { local, folder, ch, path };
    };

    it("should look up a renamed channel by its new path and not its old one", async () => {
      const { local, folder, ch, path } = await createLookedUp();
      const renamed = `ch_${id.create()}`;
      await remote.channels.dispatch(
        ch.key,
        channel.set({ path: ["handle"], value: renamed }),
      );
      await expect
        .poll(() => local.channels.store.get(ch.key)?.handle)
        .toEqual(renamed);
      const count = await countRequests(local);
      const found = mustAt(
        await local.channels.lookUp([`${folder.handle}.${renamed}`]),
        0,
      );
      expect(found.key).toEqual(ch.key);
      expect(retrieves(count)).toEqual(0);
      await expect(local.channels.lookUp([path])).rejects.toThrow(
        new NotFoundError(`channel ${path} does not exist`),
      );
      expect(retrieves(count)).toEqual(1);
    });

    it("should send the old path of a channel moved to another folder to the Core, where it fails", async () => {
      const { local, ch, path } = await createLookedUp();
      const into = await createFolder(remote);
      const moved = `${into.handle}.${ch.handle}`;
      await remote.batch.send(remote.channels.setGroupRequest(ch.key, into.key));
      await expect
        .poll(() => local.channels.store.get(ch.key)?.group)
        .toEqual(into.key);
      const count = await countRequests(local);
      await expect(local.channels.lookUp([path])).rejects.toThrow(
        new NotFoundError(`channel ${path} does not exist. Did you mean ${moved}?`),
      );
      expect(retrieves(count)).toEqual(1);
      expect(mustAt(await local.channels.lookUp([moved]), 0).key).toEqual(ch.key);
      await waitForFolders(local, into);
      await count.clear();
      const found = mustAt(await local.channels.lookUp([moved]), 0);
      expect(found.key).toEqual(ch.key);
      expect(retrieves(count)).toEqual(0);
    });

    it("should send the old path of a renamed folder to the Core, where it fails", async () => {
      const { local, folder, ch, path } = await createLookedUp();
      const renamed = id.create().toLowerCase();
      await remote.groups.dispatch(
        folder.key,
        group.set({ path: ["handle"], value: renamed }),
      );
      await expect
        .poll(() => local.groups.store.get(folder.key)?.handle)
        .toEqual(renamed);
      const count = await countRequests(local);
      await expect(local.channels.lookUp([path])).rejects.toThrow(
        new NotFoundError(
          `channel ${path} does not exist. Did you mean ${renamed}.${ch.handle}?`,
        ),
      );
      expect(retrieves(count)).toEqual(1);
      await count.clear();
      const found = mustAt(await local.channels.lookUp([`${renamed}.${ch.handle}`]), 0);
      expect(found.key).toEqual(ch.key);
      expect(retrieves(count)).toEqual(0);
    });

    it("should send the old path of a moved folder to the Core, where it fails", async () => {
      const { local, folder, ch, path } = await createLookedUp();
      const into = await createFolder(remote);
      const moved = `${into.handle}.${path}`;
      await remote.groups.setParent(folder.key, group.resourceID(into.key));
      await expect
        .poll(() => local.groups.store.get(folder.key)?.parent?.key)
        .toEqual(into.key);
      const count = await countRequests(local);
      await expect(local.channels.lookUp([path])).rejects.toThrow(
        new NotFoundError(`channel ${path} does not exist. Did you mean ${moved}?`),
      );
      expect(retrieves(count)).toEqual(1);
      expect(mustAt(await local.channels.lookUp([moved]), 0).key).toEqual(ch.key);
      await waitForFolders(local, folder);
      await count.clear();
      const found = mustAt(await local.channels.lookUp([moved]), 0);
      expect(found.key).toEqual(ch.key);
      expect(retrieves(count)).toEqual(0);
    });

    it("should send the path of a deleted channel to the Core, where it fails", async () => {
      const { local, ch, path } = await createLookedUp();
      await remote.channels.delete(ch.key);
      await expect.poll(() => local.channels.store.has(ch.key)).toBe(false);
      const count = await countRequests(local);
      await expect(local.channels.lookUp([path])).rejects.toThrow(
        new NotFoundError(`channel ${path} does not exist`),
      );
      expect(retrieves(count)).toEqual(1);
    });
  });

  describe("streams", () => {
    it("should open a writer to the task command channel again with no lookup", async () => {
      const local = await createCurrentClient();
      await (await local.openWriter(task.COMMAND_CHANNEL_NAME)).close();
      const count = await countRequests(local);
      await (await local.openWriter(task.COMMAND_CHANNEL_NAME)).close();
      expect(retrieves(count)).toEqual(0);
    });

    it("should open a streamer on a path again with no lookup", async () => {
      const folder = await createFolder(remote);
      const ch = await createChannel(remote, undefined, folder);
      const path = `${folder.handle}.${ch.handle}`;
      const local = await createCurrentClient();
      (await local.openStreamer([path])).close();
      await waitForFolders(local, folder);
      const count = await countRequests(local);
      const streamer = await local.openStreamer([path]);
      streamer.close();
      expect(retrieves(count)).toEqual(0);
    });
  });
});

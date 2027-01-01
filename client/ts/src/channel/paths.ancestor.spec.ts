// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Middleware } from "@synnaxlabs/freighter";
import { sleep, TimeSpan } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { beforeAll, describe, expect, it, onTestFinished, vi } from "vitest";

import type { channel } from "@/channel";
import { connectLater, createPathFixtures } from "@/channel/testutil";
import { group } from "@/group";
import type { Synnax } from "@/index";
import { createTestClient, delayResponses } from "@/testutil";

const remote = createTestClient();
const { createFolder, createChannel } = createPathFixtures(remote);

const watchPath = async (
  key: channel.Key,
  as: Synnax,
): Promise<() => string | undefined> => {
  const live = as.channels.watch({ where: { key: { in: [key] } }, includePath: true });
  let latest: channel.Channel[] = [];
  onTestFinished(live.onChange((w) => (latest = w?.records ?? [])));
  await live.retrieve();
  return () => latest.find((ch) => ch.key === key)?.path;
};

describe("channel paths under a folder the client has not read", () => {
  beforeAll(async () => await remote.connect());

  it("should show the path after another client moves the channel's folder under it", async () => {
    const [outer, folder] = await Promise.all([createFolder(), createFolder()]);
    const ch = await createChannel(folder);
    const later = await connectLater();
    const path = await watchPath(ch.key, later);
    expect(path()).toEqual(`${folder.handle}.${ch.handle}`);
    await remote.groups.setParent(folder.key, group.resourceID(outer.key));
    const core = await connectLater();
    const fresh = mustAt(
      await core.channels.retrieve({
        where: { key: { in: [ch.key] } },
        includePath: true,
      }),
      0,
    );
    expect(fresh.path).toEqual(`${outer.handle}.${folder.handle}.${ch.handle}`);
    await expect.poll(path).toEqual(`${outer.handle}.${folder.handle}.${ch.handle}`);
  });

  it("should show the path after this client moves the channel's folder under it", async () => {
    const [outer, folder] = await Promise.all([createFolder(), createFolder()]);
    const ch = await createChannel(folder);
    const later = await connectLater();
    const path = await watchPath(ch.key, later);
    await later.groups.setParent(folder.key, group.resourceID(outer.key));
    await expect.poll(path).toEqual(`${outer.handle}.${folder.handle}.${ch.handle}`);
  });

  it("should show the path when this client's move commits during a read of the folders above it", async () => {
    const [outer, folder] = await Promise.all([createFolder(), createFolder()]);
    const ch = await createChannel(folder);
    // The read of the folders above starts before the move commits and ends after
    // the echo of the move.
    const order: Middleware = async (ctx, next) => {
      if (ctx.target.endsWith("/batch")) await sleep.sleep(TimeSpan.milliseconds(200));
      return await next(ctx);
    };
    const later = createTestClient({ middleware: [order] });
    await later.connect();
    delayResponses(
      later,
      (_, req) => (req as group.RetrieveRequest).where?.ancestorsOf != null,
      TimeSpan.milliseconds(800),
    );
    const path = await watchPath(ch.key, later);
    await later.groups.setParent(folder.key, group.resourceID(outer.key));
    await expect.poll(path).toEqual(`${outer.handle}.${folder.handle}.${ch.handle}`);
  });

  it("should show the path when a fetch of the folder holds this client's move before its echo", async () => {
    const [outer, folder] = await Promise.all([createFolder(), createFolder()]);
    const ch = await createChannel(folder);
    let committed: () => void = () => {};
    const commit = new Promise<void>((resolve) => (committed = resolve));
    // The move commits after the read of the folders above starts.
    const order: Middleware = async (ctx, next) => {
      if (!ctx.target.endsWith("/batch")) return await next(ctx);
      await sleep.sleep(TimeSpan.milliseconds(200));
      const res = await next(ctx);
      committed();
      return res;
    };
    const later = createTestClient({ middleware: [order] });
    onTestFinished(async () => await later.close());
    let held = false;
    let release: () => void = () => {};
    const released = new Promise<void>((resolve) => (release = resolve));
    const open = later.openStreamer.bind(later);
    vi.spyOn(later, "openStreamer").mockImplementation(async (cfg) => {
      const streamer = await open(cfg);
      const read = streamer.read.bind(streamer);
      streamer.read = async () => {
        const frame = await read();
        if (held) await released;
        return frame;
      };
      return streamer;
    });
    await later.connect();
    delayResponses(
      later,
      (_, req) => (req as group.RetrieveRequest).where?.ancestorsOf != null,
      TimeSpan.milliseconds(800),
    );
    const path = await watchPath(ch.key, later);
    held = true;
    const moved = later.groups.setParent(folder.key, group.resourceID(outer.key));
    await commit;
    await later.groups.store.retrieve([folder.key], { refresh: true });
    held = false;
    release();
    await moved;
    await expect.poll(path).toEqual(`${outer.handle}.${folder.handle}.${ch.handle}`);
  });
});

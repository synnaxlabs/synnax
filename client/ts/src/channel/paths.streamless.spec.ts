// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { id, sleep, TimeSpan } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { describe, expect, it, onTestFinished } from "vitest";

import { createPathFixtures, readsAncestors } from "@/channel/testutil";
import { group } from "@/group";
import { createTestClient, requestsTo, spyOnSend } from "@/testutil";

const remote = createTestClient();
const { createChannel, createFolder } = createPathFixtures(remote);

/** Longer than the trip to the Core. */
const SETTLE = TimeSpan.milliseconds(800);

describe("channel paths on a client with no change stream", () => {
  it("should return the path that the Core gives after another client renames a folder", async () => {
    const folder = await createFolder();
    const ch = await createChannel(folder);
    const bare = createTestClient({ cache: false });
    const request = { where: { key: { in: [ch.key] } }, includePath: true };
    const before = mustAt(await bare.channels.retrieve(request), 0);
    expect(before.path).toEqual(`${folder.handle}.${ch.handle}`);
    const renamed = id.create().toLowerCase();
    await remote.groups.dispatch(
      folder.key,
      group.set({ path: ["handle"], value: renamed }),
    );
    const after = mustAt(await bare.channels.retrieve(request), 0);
    expect(after.path).toEqual(`${renamed}.${ch.handle}`);
  });

  // Has another client move a folder that holds a channel, after a client without a
  // cache read the channel's path.
  const moveFolder = async () => {
    const [from, to] = await Promise.all([createFolder(), createFolder()]);
    const inner = await createFolder(from);
    const ch = await createChannel(inner);
    const bare = createTestClient({ cache: false });
    const request = { where: { key: { in: [ch.key] } }, includePath: true };
    await bare.channels.retrieve(request);
    await remote.groups.setParent(inner.key, group.resourceID(to.key));
    return { to, inner, ch, bare, request };
  };

  it("should return the path that the Core gives after another client moves a folder", async () => {
    const { to, inner, ch, bare, request } = await moveFolder();
    const after = mustAt(await bare.channels.retrieve(request), 0);
    expect(after.path).toEqual(`${to.handle}.${inner.handle}.${ch.handle}`);
  });

  it("should read the folders above a moved folder once", async () => {
    const { inner, bare, request } = await moveFolder();
    const send = spyOnSend(bare);
    onTestFinished(() => send.mockRestore());
    await bare.channels.retrieve(request);
    await sleep.sleep(SETTLE);
    const reads = requestsTo(send, "/group/retrieve").filter(
      (req) => readsAncestors(req) && JSON.stringify(req).includes(inner.key),
    );
    expect(reads).toHaveLength(1);
  });
});

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { mustAt } from "@synnaxlabs/x/testutil";
import { describe, expect, it, onTestFinished } from "vitest";

import { channel } from "@/channel";
import { createPathFixtures, createRetrievePolicy } from "@/channel/testutil";
import { framer } from "@/framer";
import { group } from "@/group";
import {
  createEmptyRole,
  createTestClient,
  createTestClientAs,
  createTestUser,
} from "@/testutil";

const root = createTestClient();
const { createChannel, createFolder } = createPathFixtures(root);

describe("channel paths after the caller loses a folder", () => {
  it("should leave the path absent once the caller cannot retrieve a folder on it", async () => {
    const folder = await createFolder();
    const ch = await createChannel(folder);
    const role = await createEmptyRole(root);
    const folderPolicy = mustAt(
      await root.access.policies.create([
        createRetrievePolicy(role, "channel", [channel.resourceID(ch.key)]),
        createRetrievePolicy(role, "folder", [group.resourceID(folder.key)]),
      ]),
      1,
    );
    const { username, password } = await createTestUser(root, { role: role.key });
    const restricted = createTestClientAs(username, password);
    const request = { where: { key: { in: [ch.key] } }, includePath: true };
    const before = mustAt(await restricted.channels.retrieve(request), 0);
    expect(before.path).toEqual(`${folder.handle}.${ch.handle}`);
    await root.access.policies.delete(folderPolicy.key);
    const fresh = createTestClientAs(username, password);
    const core = mustAt(await fresh.channels.retrieve(request), 0);
    expect(core.path).toBeUndefined();
    const after = mustAt(await restricted.channels.retrieve(request), 0);
    expect(after.path).toBeUndefined();
  });

  it("should drop the path from each watched answer once a fetch finds it absent", async () => {
    const folder = await createFolder();
    const [ch, top] = await Promise.all([createChannel(folder), createChannel()]);
    const role = await createEmptyRole(root);
    const folderPolicy = mustAt(
      await root.access.policies.create([
        // Opens the change stream.
        createRetrievePolicy(role, "stream", [
          channel.TYPE_RESOURCE_ID,
          framer.TYPE_RESOURCE_ID,
        ]),
        createRetrievePolicy(role, "folder", [group.resourceID(folder.key)]),
      ]),
      1,
    );
    const { username, password } = await createTestUser(root, { role: role.key });
    const restricted = createTestClientAs(username, password);
    onTestFinished(async () => await restricted.close());
    await restricted.connect();
    const watchPath = async (keys: channel.Key[]) => {
      const live = restricted.channels.watch({
        where: { key: { in: keys } },
        includePath: true,
      });
      let latest: channel.Channel[] = [];
      onTestFinished(live.onChange((w) => (latest = w?.records ?? [])));
      ({ records: latest } = await live.retrieve());
      return () => latest.find(({ key }) => key === ch.key)?.path;
    };
    const one = await watchPath([ch.key]);
    const both = await watchPath([ch.key, top.key]);
    const path = `${folder.handle}.${ch.handle}`;
    expect([one(), both()]).toEqual([path, path]);
    await root.access.policies.delete(folderPolicy.key);
    const fetched = mustAt(
      await restricted.channels.retrieve({
        where: { key: { in: [ch.key] } },
        includePath: true,
      }),
      0,
    );
    expect(fetched.path).toBeUndefined();
    await expect.poll(one).toBeUndefined();
    await expect.poll(both).toBeUndefined();
  });
});

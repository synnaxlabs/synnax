// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, id } from "@synnaxlabs/x";
import { describe, expect, it, onTestFinished } from "vitest";

import { channel } from "@/channel";
import { framer } from "@/framer";
import { group } from "@/group";
import {
  createEmptyRole,
  createTestClient,
  createTestClientAs,
  createTestUser,
} from "@/testutil";

const root = createTestClient();

describe("channel paths after the caller loses a folder", () => {
  it("should leave the path absent once the caller cannot retrieve a folder on it", async () => {
    const folder = await root.groups.create({ name: id.create(), scope: "channel" });
    const ch = await root.channels.create({
      name: `path_${id.create()}`,
      dataType: DataType.FLOAT32,
      virtual: true,
      group: folder.key,
    });
    const role = await createEmptyRole(root);
    const [, folderPolicy] = await root.access.policies.create([
      {
        name: "channel",
        role: role.key,
        objects: [channel.resourceID(ch.key)],
        actions: ["retrieve"],
      },
      {
        name: "folder",
        role: role.key,
        objects: [group.resourceID(folder.key)],
        actions: ["retrieve"],
      },
    ]);
    const { username, password } = await createTestUser(root, { role: role.key });
    const restricted = createTestClientAs(username, password);
    const request = { where: { key: { in: [ch.key] } }, includePath: true };
    const [before] = await restricted.channels.retrieve(request);
    expect(before.path).toEqual(`${folder.name}.${ch.name}`);
    await root.access.policies.delete(folderPolicy.key);
    const fresh = createTestClientAs(username, password);
    const [core] = await fresh.channels.retrieve(request);
    expect(core.path).toBeUndefined();
    const [after] = await restricted.channels.retrieve(request);
    expect(after.path).toBeUndefined();
  });

  it("should drop the path from each watched answer once a fetch finds it absent", async () => {
    const folder = await root.groups.create({ name: id.create(), scope: "channel" });
    const [ch, top] = await Promise.all(
      [folder.key, undefined].map(
        async (g) =>
          await root.channels.create({
            name: `path_${id.create()}`,
            dataType: DataType.FLOAT32,
            virtual: true,
            group: g,
          }),
      ),
    );
    const role = await createEmptyRole(root);
    const [, folderPolicy] = await root.access.policies.create([
      {
        // Opens the change stream.
        name: "stream",
        role: role.key,
        objects: [channel.TYPE_RESOURCE_ID, framer.TYPE_RESOURCE_ID],
        actions: ["retrieve"],
      },
      {
        name: "folder",
        role: role.key,
        objects: [group.resourceID(folder.key)],
        actions: ["retrieve"],
      },
    ]);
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
    const path = `${folder.name}.${ch.name}`;
    expect([one(), both()]).toEqual([path, path]);
    await root.access.policies.delete(folderPolicy.key);
    const [fetched] = await restricted.channels.retrieve({
      where: { key: { in: [ch.key] } },
      includePath: true,
    });
    expect(fetched.path).toBeUndefined();
    await expect.poll(one).toBeUndefined();
    await expect.poll(both).toBeUndefined();
  });
});

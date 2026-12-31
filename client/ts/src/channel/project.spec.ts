// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, id, TimeRange, TimeStamp } from "@synnaxlabs/x";
import { beforeAll, describe, expect, it } from "vitest";

import type { channel } from "@/channel";
import type { group } from "@/group";
import { impact } from "@/impact";
import { MultipleFoundError, NotFoundError, ValidationError } from "@/index";
import { project } from "@/project";
import {
  countRequests,
  createTestClient,
  newStoredChannel,
  RECONCILE_RETRY,
  waitForCacheCurrent,
  waitForStreamLive,
} from "@/testutil";

const client = createTestClient();

const virtual = (name: string): channel.New => ({
  name,
  dataType: DataType.FLOAT32,
  virtual: true,
});

/** Creates a channel in a new folder, at the top of the project when one is given. */
const createAt = async (
  folder: string,
  name: string,
  parent?: project.Project,
): Promise<channel.Channel> => {
  const { key: group } = await client.groups.create({
    name: folder,
    scope: "channel",
    parent: parent == null ? undefined : project.resourceID(parent.key),
  });
  return await client.channels.create({ ...virtual(name), group });
};

const createInFolder = async (): Promise<{ ch: channel.Channel; path: string }> => {
  const [folder, name] = [id.create().toLowerCase(), `ch_${id.create()}`];
  return { ch: await createAt(folder, name), path: `${folder}.${name}` };
};

describe("a channel lookup in a project", () => {
  let proj: project.Project;
  beforeAll(async () => {
    proj = await client.projects.create({ name: `Stand ${id.create()}` });
  });

  describe("channels", () => {
    it("should find a Core-wide path in a project named by key, name, or object", async () => {
      const { ch, path } = await createInFolder();
      for (const project of [proj.key, proj.name, proj]) {
        expect((await client.channels.retrieve(path, { project })).key).toEqual(ch.key);
        const listed = await client.channels.retrieve([path], { project });
        expect(listed.map(({ key }) => key)).toEqual([ch.key]);
        const [found] = await client.channels.lookUp([path], { project });
        expect(found.key).toEqual(ch.key);
      }
    });

    it("should find a Core-wide path by a filter in a project", async () => {
      const { ch, path } = await createInFolder();
      const found = await client.channels.retrieve({
        where: { path: { eq: path } },
        project: proj.key,
      });
      expect(found.map(({ key }) => key)).toEqual([ch.key]);
    });

    it("should refuse a project given as an option of a query", async () => {
      await expect(
        client.channels.retrieve(
          { where: { path: { eq: "pressure.pt_01" } } },
          { project: proj.key },
        ),
      ).rejects.toThrow(ValidationError);
    });

    it("should reject an aborted read of a path", async () => {
      const { path } = await createInFolder();
      const reason = new Error("aborted");
      const opts = { project: proj.key, signal: AbortSignal.abort(reason) };
      await expect(client.channels.retrieve(path, opts)).rejects.toBe(reason);
      await expect(client.channels.retrieve([path], opts)).rejects.toBe(reason);
    });

    it("should delete a Core-wide path in a project", async () => {
      const { ch, path } = await createInFolder();
      await client.channels.delete(path, { project: proj.key });
      await expect(client.channels.retrieve(ch.key)).rejects.toThrow(NotFoundError);
    });

    it("should not read the project of a lookup by key", async () => {
      const { ch } = await createInFolder();
      const project = id.create();
      expect((await client.channels.retrieve(ch.key, { project })).key).toEqual(ch.key);
      const listed = await client.channels.retrieve([ch.key], { project });
      expect(listed.map(({ key }) => key)).toEqual([ch.key]);
      await client.channels.delete(ch.key, { project });
    });

    it(
      "should look up a cached path with no request in a project that the client holds",
      { retry: RECONCILE_RETRY },
      async () => {
        const local = createTestClient();
        await waitForStreamLive(local.connection);
        await waitForCacheCurrent(local);
        const ch = await local.channels.create({
          name: `ch_${id.create()}`,
          dataType: DataType.FLOAT32,
          virtual: true,
        });
        const { key: project } = await local.projects.create({ name: id.create() });
        const count = await countRequests(local);
        const [found] = await local.channels.lookUp([ch.handle], { project });
        expect(found.key).toEqual(ch.key);
        const named = count
          .to("/channel/retrieve")
          .filter((req) => JSON.stringify(req).includes(ch.handle));
        expect(named).toHaveLength(0);
      },
    );
  });

  describe("channels of two projects", () => {
    const suffix = id.create().toLowerCase();
    const [pressure, facility] = [`pressure_${suffix}`, `facility_${suffix}`];
    const path = `${pressure}.pt_01`;
    let stand3: project.Project;
    let stand4: project.Project;
    let in3: channel.Channel;
    let in4: channel.Channel;
    let inGlobal: channel.Channel;
    beforeAll(async () => {
      stand3 = await client.projects.create({ name: `stand_3_${id.create()}` });
      stand4 = await client.projects.create({ name: `stand_4_${id.create()}` });
      in3 = await createAt(pressure, "pt_01", stand3);
      in4 = await createAt(pressure, "pt_01", stand4);
      inGlobal = await createAt(facility, "pt_01");
    });

    it("should find a different channel at each path", async () => {
      const at3 = await client.channels.retrieve(path, { project: stand3 });
      const at4 = await client.channels.retrieve(path, { project: stand4 });
      const wide = await client.channels.retrieve(`${facility}.pt_01`);
      expect([at3.key, at4.key, wide.key]).toEqual([in3.key, in4.key, inGlobal.key]);
      expect(new Set([in3.key, in4.key, inGlobal.key]).size).toEqual(3);
    });

    it("should return the project of each channel", async () => {
      const keys = [in3.key, in4.key, inGlobal.key];
      const found = await createTestClient().channels.retrieve(keys);
      expect(found.map((ch) => ch.project)).toEqual([
        stand3.key,
        stand4.key,
        undefined,
      ]);
    });

    it("should refuse a path in two projects when no project is given", async () => {
      await expect(client.channels.retrieve(path)).rejects.toThrow(MultipleFoundError);
    });

    it("should refuse a global folder of a handle that a project holds", async () => {
      await expect(
        client.groups.create({ name: "Stand", handle: pressure, scope: "channel" }),
      ).rejects.toThrow(
        /a group with the handle .* already exists in the project stand_/,
      );
    });

    it("should create a channel at the top of a project", async () => {
      const name = `ch_${id.create()}`;
      const ch = await client.channels.create({
        ...virtual(name),
        project: stand3.key,
      });
      expect(ch.project).toEqual(stand3.key);
      const found = await client.channels.retrieve(name, { project: stand3 });
      expect(found.key).toEqual(ch.key);
      await expect(client.channels.retrieve(name, { project: stand4 })).rejects.toThrow(
        NotFoundError,
      );
    });

    it("should look up each cached path in its own project", async () => {
      for (const [project, ch] of [
        [stand3, in3],
        [stand4, in4],
      ] as const) {
        const [found] = await client.channels.lookUp([path], { project });
        expect(found.key).toEqual(ch.key);
      }
    });

    it("should make the output of a calculation at the top of a project", async () => {
      const name = `calc_${id.create()}`;
      const { output } = await client.calculations.create({
        name,
        expression: `return ${path} * 2`,
        project: stand3.key,
      });
      const found = await client.channels.retrieve(name, { project: stand3 });
      expect(found.key).toEqual(output);
      expect(found.project).toEqual(stand3.key);
    });

    it("should keep a live list of the channels of a project", async () => {
      await waitForStreamLive(client.connection);
      const list = client.channels.watch({ where: { projects: [stand4.key] } });
      const off = list.onChange(() => {});
      try {
        await list.retrieve();
        const keys = () => (list.getCached()?.records ?? []).map(({ key }) => key);
        await expect.poll(keys).toEqual([in4.key]);
        const other = createTestClient();
        const ch = await other.channels.create({
          ...virtual(`ch_${id.create()}`),
          project: stand4.key,
        });
        await expect.poll(keys).toContain(ch.key);
        await other.channels.delete(ch.key);
        await expect.poll(keys).toEqual([in4.key]);
      } finally {
        off();
      }
    });

    it("should keep live lists of the global channels and of the ones in a project", async () => {
      await waitForStreamLive(client.connection);
      const ch = await client.channels.create(virtual(`ch_${id.create()}`));
      const lists = [true, false].map((global) =>
        client.channels.watch({ where: { handle: { in: [ch.handle] }, global } }),
      );
      const offs = lists.map((list) => list.onChange(() => {}));
      const keys = () =>
        lists.map((l) => (l.getCached()?.records ?? []).map(({ key }) => key));
      try {
        await Promise.all(lists.map(async (list) => await list.retrieve()));
        await expect.poll(keys).toEqual([[ch.key], []]);
        await createTestClient().impact.apply(
          impact.moveToTier({ channels: [ch.key], project: stand4.key }),
        );
        await expect.poll(keys).toEqual([[], [ch.key]]);
      } finally {
        offs.forEach((off) => off());
      }
    });
  });

  describe("a cached channel", () => {
    let folder: group.Group;
    beforeAll(async () => {
      folder = await client.groups.create({
        name: `folder_${id.create()}`,
        scope: "channel",
        parent: project.resourceID(proj.key),
      });
    });

    // Only the stream brings a write to the reader, which never retrieves the channel.
    const openReader = async (): Promise<(key: channel.Key) => channel.Channel> => {
      const reader = createTestClient();
      await reader.connect();
      await waitForCacheCurrent(reader);
      return (key) => {
        const ch = reader.channels.store.get(key);
        if (ch == null) throw new Error(`channel ${key} is not cached`);
        return ch;
      };
    };

    it("should hold the project that another client creates it in", async () => {
      const cached = await openReader();
      const ch = await client.channels.create({
        ...virtual(`ch_${id.create()}`),
        project: proj.key,
      });
      await expect.poll(() => cached(ch.key).project).toEqual(proj.key);
    });

    it("should follow a move by another client into a project and out of it", async () => {
      const cached = await openReader();
      const wide = await client.groups.create({
        name: `folder_${id.create()}`,
        scope: "channel",
      });
      const ch = await client.channels.create({
        ...virtual(`ch_${id.create()}`),
        group: wide.key,
      });
      await expect.poll(() => cached(ch.key).group).toEqual(wide.key);
      expect(cached(ch.key).project).toBeUndefined();
      await client.batch.send(client.channels.setGroupRequest(ch.key, folder.key));
      await expect.poll(() => cached(ch.key).project).toEqual(proj.key);
      await client.batch.send(client.channels.setGroupRequest(ch.key, wide.key));
      await expect.poll(() => cached(ch.key).project).toBeUndefined();
    });

    it("should follow a move of its folder into a project", async () => {
      const cached = await openReader();
      const { key: moved } = await client.groups.create({
        name: `folder_${id.create()}`,
        scope: "channel",
      });
      const ch = await client.channels.create({ ...virtual("pt_01"), group: moved });
      await expect.poll(() => cached(ch.key).group).toEqual(moved);
      await client.groups.setParent(moved, project.resourceID(proj.key));
      await expect.poll(() => cached(ch.key).project).toEqual(proj.key);
    });

    it("should take the project that the Core adds to a move of this client", async () => {
      // A client with no change stream gets no echo, so its cache shows the reduce.
      const local = createTestClient({ cache: false });
      const ch = await local.channels.create(virtual(`ch_${id.create()}`));
      await local.batch.send(local.channels.setGroupRequest(ch.key, folder.key));
      expect(local.channels.store.get(ch.key)?.project).toEqual(proj.key);
    });
  });

  describe("a project that does not exist", () => {
    const missing = "7c1f0a52-4c8e-4a55-9b0e-0d6b1a4f2c11";
    const tr = new TimeRange(TimeStamp.seconds(1), TimeStamp.seconds(2));

    it.each<[string, (path: string, project: string) => Promise<unknown>]>([
      ["retrieve", (path, project) => client.channels.retrieve(path, { project })],
      ["list", (path, project) => client.channels.retrieve([path], { project })],
      ["lookUp", (path, project) => client.channels.lookUp([path], { project })],
      [
        "filter",
        (path, project) =>
          client.channels.retrieve({ where: { path: { eq: path } }, project }),
      ],
      ["delete", (path, project) => client.channels.delete(path, { project })],
      ["read", (path, project) => client.read(tr, [path], { project })],
      ["readCSV", (path, project) => client.readCSV(tr, [path], { project })],
      ["readLatest", (path, project) => client.readLatest(path, 1, { project })],
      ["timesWithData", (path, project) => client.timesWithData(tr, path, { project })],
      ["write", (path, project) => client.write(1, path, [1], { project })],
      ["openWriter", (path, project) => client.openWriter({ channels: path, project })],
      [
        "openStreamer",
        (path, project) => client.openStreamer({ channels: path, project }),
      ],
      ["openIterator", (path, project) => client.openIterator(tr, path, { project })],
      ["delete of samples", (path, project) => client.delete(path, tr, { project })],
      ["previewDelete", (path, project) => client.previewDelete(path, tr, { project })],
      ["diskUsage", (path, project) => client.diskUsage(path, [], { project })],
    ])("should fail a %s", async (_, call) => {
      const { name } = await newStoredChannel(client);
      await expect(call(name, missing)).rejects.toThrow(
        new NotFoundError(`project ${missing} not found`),
      );
    });

    it("should name the project when a name finds none", async () => {
      const { path } = await createInFolder();
      const project = `Stand ${id.create()}`;
      await expect(client.channels.retrieve(path, { project })).rejects.toThrow(
        new NotFoundError(`project ${project} not found`),
      );
    });
  });
});

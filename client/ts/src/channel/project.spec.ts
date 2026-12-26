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
import { MultipleFoundError, NotFoundError, ValidationError } from "@/index";
import type { project } from "@/project";
import {
  countRequests,
  createTestClient,
  newStoredChannel,
  RECONCILE_RETRY,
  waitForCacheCurrent,
  waitForStreamLive,
} from "@/testutil";

const client = createTestClient();

const createInFolder = async (): Promise<{ ch: channel.Channel; path: string }> => {
  const folder = await client.groups.create({ name: id.create(), scope: "channel" });
  const ch = await client.channels.create({
    name: `ch_${id.create()}`,
    dataType: DataType.FLOAT32,
    virtual: true,
    group: folder.key,
  });
  return { ch, path: `${folder.name}.${ch.name}` };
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
        const [found] = await local.channels.lookUp([ch.name], { project });
        expect(found.key).toEqual(ch.key);
        const named = count
          .to("/channel/retrieve")
          .filter((req) => JSON.stringify(req).includes(ch.name));
        expect(named).toHaveLength(0);
      },
    );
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

  it("should fail a project name that two projects hold, giving both keys", async () => {
    const { path } = await createInFolder();
    const name = `Stand ${id.create()}`;
    const keys = (await client.projects.create([{ name }, { name }])).map((p) => p.key);
    const failed = client.channels.retrieve(path, { project: name });
    await expect(failed).rejects.toThrow(MultipleFoundError);
    for (const key of keys) await expect(failed).rejects.toThrow(key);
  });
});

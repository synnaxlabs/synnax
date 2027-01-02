// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, id, TimeSpan, TimeStamp, zod } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { NotFoundError, ValidationError } from "@/index";
import { query } from "@/query";
import {
  createTestClient,
  expectDeleted,
  expectLive,
  waitForStreamLive,
} from "@/testutil";
import { video } from "@/video";

const client = createTestClient();

const createProject = async () =>
  await client.projects.create({ name: `video-${id.create()}` });

const createChannel = async (name: string = `camera_${id.create()}`) =>
  await client.channels.create({ name, dataType: DataType.FLOAT32, virtual: true });

const createVideo = async (props: Partial<video.New> = {}) => {
  const project = (await createProject()).key;
  const created = await client.videos.create({ project, name: "Test Stand", ...props });
  return { ...created, project };
};

describe("video", () => {
  describe("create", () => {
    it("should create a video view of a channel", async () => {
      const channel = (await createChannel()).key;
      const created = await createVideo({ channel });
      expect(created.name).toEqual("Test Stand");
      expect(created.channel).toEqual(channel);
      expect(await createTestClient().videos.retrieve(created.key)).toEqual(created);
    });

    it("should create a video view with no channel", async () => {
      expect((await createVideo()).channel).toBeUndefined();
    });

    it("should create many", async () => {
      const project = (await createProject()).key;
      const created = await client.videos.create([
        { project, name: "First" },
        { project, name: "Second" },
      ]);
      expect(created.map(({ name }) => name)).toEqual(["First", "Second"]);
    });

    it("should refuse a video view with no name", async () => {
      await expect(createVideo({ name: "" })).rejects.toThrow(zod.ParseError);
    });
  });

  describe("rename", () => {
    it("should store the new name", async () => {
      const { key } = await createVideo();
      await client.videos.rename(key, "Renamed");
      expect((await createTestClient().videos.retrieve(key)).name).toEqual("Renamed");
    });
  });

  describe("dispatch", () => {
    it("should set and remove the channel", async () => {
      const { key } = await createVideo();
      const channel = (await createChannel()).key;
      await client.videos.dispatch(
        key,
        video.set({ path: ["channel"], value: channel }),
      );
      const reader = createTestClient();
      expect((await reader.videos.retrieve(key)).channel).toEqual(channel);
      await client.videos.dispatch(key, video.remove({ key: "channel" }));
      expect((await createTestClient().videos.retrieve(key)).channel).toBeUndefined();
    });

    it("should refuse an empty name and keep the stored one", async () => {
      const { key, name } = await createVideo();
      await expect(client.videos.rename(key, "")).rejects.toSatisfy(
        ValidationError.matches,
      );
      expect((await createTestClient().videos.retrieve(key)).name).toEqual(name);
    });
  });

  describe("project", () => {
    it("should retrieve the video views of a project", async () => {
      const { key, project } = await createVideo();
      const other = await createProject();
      const owned = await client.videos.retrieve({ projects: [project] });
      expect(owned.map(({ key }) => key)).toEqual([key]);
      expect(await client.videos.retrieve({ projects: [other.key] })).toEqual([]);
    });

    it("should move a video view to another project", async () => {
      const { key } = await createVideo();
      const dest = await createProject();
      await client.batch.send(client.videos.setProjectRequest(key, dest.key));
      expect((await createTestClient().videos.retrieve(key)).project).toEqual(dest.key);
    });

    it("should delete a video view with its project", async () => {
      const { key, project } = await createVideo();
      await client.projects.delete(project);
      await expect
        .poll(async () => await client.videos.retrieve(key).catch((e: unknown) => e))
        .toBeInstanceOf(NotFoundError);
    });
  });

  describe("setGroup", () => {
    it("should move a video view into a group and out of it", async () => {
      const { key, project } = await createVideo();
      const group = await client.groups.create({
        name: `video-${id.create()}`,
        parent: { type: "project", key: project },
      });
      await client.videos.setGroup(key, group.key);
      const grouped = await client.videos.retrieve({ groups: [group.key] });
      expect(grouped.map(({ key }) => key)).toEqual([key]);
      await client.videos.setGroup(key);
      expect((await createTestClient().videos.retrieve(key)).group).toBeUndefined();
    });
  });

  describe("delete", () => {
    it("should delete a video view", async () => {
      const { key } = await createVideo();
      await client.videos.delete(key);
      await expect(client.videos.retrieve(key)).rejects.toThrow(NotFoundError);
    });

    it("should report a video view that another client deletes", async () => {
      const { key, name } = await createVideo();
      const other = createTestClient();
      await other.videos.retrieve(key);
      await waitForStreamLive(other.connection);
      const deleted: string[] = [];
      const stop = other.videos.onDelete((key) => deleted.push(key));
      await client.videos.delete(key);
      await expect.poll(() => deleted).toContain(key);
      stop();
      const cached = other.videos.watch(key).getCached();
      expect(query.Deleted.matches(cached)).toBe(true);
      expect(expectDeleted(cached).corpse.name).toEqual(name);
    });
  });

  describe("deleted range", () => {
    it("should keep it, and find it again once it is restored", async () => {
      const range = await client.ranges.create({
        name: "Hot fire",
        timeRange: TimeStamp.now().spanRange(TimeSpan.minutes(1)),
      });
      const { key } = await createVideo({ range: range.key });
      await client.ranges.delete(range.key);
      const reader = createTestClient();
      expect((await reader.videos.retrieve(key)).range).toEqual(range.key);
      await client.ranges.create({ ...range.payload });
      expect((await reader.ranges.retrieve(range.key)).name).toEqual("Hot fire");
    });
  });

  describe("deleted channel", () => {
    it("should keep it and move to one made again with its name", async () => {
      await client.connect();
      const gone = await createChannel();
      const { key } = await createVideo({ channel: gone.key });
      await waitForStreamLive(client.connection);
      await client.channels.delete(gone.key);
      expect((await createTestClient().videos.retrieve(key)).channel).toEqual(gone.key);
      const live = await createChannel(gone.handle);
      await expect
        .poll(() => expectLive(client.videos.watch(key).getCached()).channel)
        .toEqual(live.key);
    });
  });
});

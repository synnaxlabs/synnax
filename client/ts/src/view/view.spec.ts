// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color, id, uuid, zod } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { describe, expect, it, onTestFinished } from "vitest";

import { type channel, NotFoundError, PathError, type Synnax } from "@/index";
import { createTestClient, waitForStreamLive } from "@/testutil";
import { view } from "@/view";

describe("View", () => {
  describe("create", () => {
    it("should create a single view", async () => {
      const client = createTestClient();
      const label = uuid.create();
      const v = await client.views.create({
        name: "Test View",
        type: "range",
        where: { labels: [label] },
      });
      expect(v.name).toEqual("Test View");
      expect(v).toMatchObject({ type: "range", where: { labels: [label] } });
      expect(await client.views.retrieve(v.key)).toEqual(v);
    });

    it("should store a where tree", async () => {
      const client = createTestClient();
      const label = uuid.create();
      const where = {
        or: [{ variant: { in: ["error" as const] } }, { not: { labels: [label] } }],
      };
      const v = await client.views.create({ name: "Statuses", type: "status", where });
      const retrieved = await createTestClient().views.retrieve({ key: v.key });
      expect(retrieved).toMatchObject({ type: "status", where });
    });

    it("should sort a status view by severity by default", async () => {
      const client = createTestClient();
      const views = await client.views.create([
        { name: "Plain", type: "status" },
        { name: "Sorted", type: "status", sort: "name" },
      ]);
      const plain = mustAt(views, 0);
      const sorted = mustAt(views, 1);
      const reader = createTestClient();
      expect(await reader.views.retrieve(plain.key)).toMatchObject({
        sort: "severity",
      });
      expect(await reader.views.retrieve(sorted.key)).toMatchObject({ sort: "name" });
    });

    it("should reject a where that the Core cannot run", async () => {
      const client = createTestClient();
      await expect(
        client.views.create({
          name: "Bad",
          type: "range",
          where: { name: { regex: "(" } },
        }),
      ).rejects.toSatisfy(
        (e) => PathError.matches(e) && e.path.join(".") === "where.name.regex",
      );
    });

    it("should create multiple views", async () => {
      const client = createTestClient();
      const views = await client.views.create([
        { name: "View 1", type: "range" },
        { name: "View 2", type: "status", where: { variant: { in: ["warning"] } } },
      ]);
      expect(views).toHaveLength(2);
      expect(views[0]).toMatchObject({ name: "View 1", type: "range" });
      expect(views[1]).toMatchObject({
        name: "View 2",
        type: "status",
        where: { variant: { in: ["warning"] } },
      });
    });
  });

  describe("retrieve", () => {
    it("should retrieve a view by key", async () => {
      const client = createTestClient();
      const created = await client.views.create({
        name: "Retrieve Test",
        type: "status",
        where: { variant: { in: ["success"] } },
      });
      const retrieved = await client.views.retrieve(created.key);
      expect(retrieved).toEqual(created);
    });

    it("should retrieve a view by its name", async () => {
      const client = createTestClient();
      const created = await client.views.create({
        name: `named-view-${id.create()}`,
        type: "range",
      });
      expect(await client.views.retrieve(created.name)).toEqual(created);
    });

    it("should retrieve multiple views", async () => {
      const client = createTestClient();
      const created = await client.views.create([
        { name: "Multi 1", type: "range" },
        { name: "Multi 2", type: "status" },
      ]);
      const keys = created.map((v) => v.key);
      const retrieved = await client.views.retrieve(keys);
      expect(retrieved).toHaveLength(2);
      expect(retrieved.map((v) => v.name).sort()).toEqual(["Multi 1", "Multi 2"]);
    });

    it("should retrieve views by where", async () => {
      const client = createTestClient();
      const created = await client.views.create([
        { name: "Range", type: "range" },
        { name: "Status", type: "status" },
      ]);
      const keys = created.map((v) => v.key);
      const retrieved = await client.views.retrieve({
        where: { key: { in: keys }, type: { eq: "status" } },
      });
      expect(retrieved).toHaveLength(1);
      expect(retrieved[0]).toMatchObject({ name: "Status", type: "status" });
    });

    it("should search for views by name", async () => {
      const client = createTestClient();
      const prefix = id.create();
      const name = `${prefix} View`;
      await client.views.create({ name, type: "range" });
      const results = await client.views.retrieve({ searchTerm: prefix });
      expect(results.find((v) => v.name === name)).toMatchObject({ type: "range" });
    });
  });

  describe("rename", () => {
    it("should rename a view and keep its where", async () => {
      const client = createTestClient();
      const v = await client.views.create({
        name: "view-rename",
        type: "status",
        where: { variant: { eq: "error" } },
      });
      await client.views.rename(v.key, "view-renamed");
      const retrieved = await createTestClient().views.retrieve({ key: v.key });
      expect(retrieved.name).toBe("view-renamed");
      expect(retrieved).toMatchObject({
        type: "status",
        where: { variant: { eq: "error" } },
      });
    });
    it("should update the cache of another client", async () => {
      const client = createTestClient();
      const remote = createTestClient();
      const v = await client.views.create({
        name: "view-rename-remote",
        type: "range",
      });
      expect((await client.views.retrieve({ key: v.key })).name).toBe(
        "view-rename-remote",
      );
      const name = `view-renamed-${id.create()}`;
      await waitForStreamLive(client.connection);
      await remote.views.rename(v.key, name);
      await expect
        .poll(async () => (await client.views.retrieve({ key: v.key })).name)
        .toBe(name);
    });
    it("should reject an empty name", async () => {
      const client = createTestClient();
      const v = await client.views.create({
        name: "view-rename-empty",
        type: "range",
      });
      await expect(client.views.rename(v.key, "")).rejects.toThrow("name: required");
      expect((await createTestClient().views.retrieve({ key: v.key })).name).toBe(
        "view-rename-empty",
      );
    });
  });

  describe("dispatch", () => {
    it("should apply the action to the view", async () => {
      const client = createTestClient();
      const v = await client.views.create({
        name: "view-dispatch",
        type: "status",
        where: { variant: { eq: "error" } },
      });
      const where = { variant: { eq: "warning" } };
      await client.views.dispatch(v.key, view.set({ path: ["where"], value: where }));
      const stored = await createTestClient().views.retrieve({ key: v.key });
      expect(stored.where).toEqual(where);
    });

    it("should set the display fields of a range view", async () => {
      const client = createTestClient();
      const v = await client.views.create({ name: "view-display", type: "range" });
      await client.views.dispatch(v.key, [
        view.set({ path: ["icon"], value: "star" }),
        view.set({ path: ["color"], value: "#ff0000" }),
        view.set({ path: ["sort"], value: "oldest" }),
        view.set({ path: ["layout"], value: "timeline" }),
      ]);
      const stored = await createTestClient().views.retrieve({ key: v.key });
      expect(stored).toMatchObject({
        icon: "star",
        color: color.construct("#ff0000"),
        sort: "oldest",
        layout: "timeline",
      });
    });

    it("should set the sort of a status view", async () => {
      const client = createTestClient();
      const v = await client.views.create({ name: "view-sort", type: "status" });
      await client.views.dispatch(v.key, view.set({ path: ["sort"], value: "oldest" }));
      expect(await client.views.retrieve({ key: v.key })).toMatchObject({
        sort: "oldest",
      });
      const stored = await createTestClient().views.retrieve({ key: v.key });
      expect(stored).toMatchObject({ type: "status", sort: "oldest" });
    });
  });

  describe("channel view", () => {
    // Each spec deletes its view, so a long-lived Core keeps no channel views.
    const createChannelView = async (
      client: Synnax,
      props: {
        name: string;
        where?: channel.Where;
        sort?: view.ChannelSort;
        grouping?: view.ChannelGrouping;
      },
    ): Promise<view.View> => {
      const v = await client.views.create({ ...props, type: "channel" });
      onTestFinished(async () => await createTestClient().views.delete(v.key));
      return v;
    };

    it("should store a channel view with its where, sort, and grouping", async () => {
      const client = createTestClient();
      const where = { handle: { contains: "pt" }, virtual: false };
      const v = await createChannelView(client, {
        name: "Pressures",
        where,
        sort: "largest",
        grouping: "device",
      });
      const stored = await createTestClient().views.retrieve({ key: v.key });
      expect(stored).toMatchObject({
        type: "channel",
        where,
        sort: "largest",
        grouping: "device",
      });
    });

    it("should start a channel view by name, grouped by folder", async () => {
      const v = await createChannelView(createTestClient(), { name: "Channels" });
      expect(v).toMatchObject({ type: "channel", sort: "name", grouping: "folder" });
    });

    it("should set the where, sort, and grouping of a channel view", async () => {
      const client = createTestClient();
      const v = await createChannelView(client, { name: "Channels" });
      await client.views.dispatch(v.key, [
        view.set({
          path: ["where"],
          value: { handle: { starts_with: "ox_", case_insensitive: false } },
        }),
        view.set({ path: ["sort"], value: "largest" }),
        view.set({ path: ["grouping"], value: "device" }),
      ]);
      const expected = {
        type: "channel",
        where: { handle: { startsWith: "ox_" } },
        sort: "largest",
        grouping: "device",
      };
      expect(await client.views.retrieve({ key: v.key })).toMatchObject(expected);
      const stored = await createTestClient().views.retrieve({ key: v.key });
      expect(stored).toMatchObject(expected);
    });

    it("should reject a channel where that the Core cannot run", async () => {
      await expect(
        createTestClient().views.create({
          name: "Bad",
          type: "channel",
          where: { handle: { regex: "(" } },
        }),
      ).rejects.toSatisfy(
        (e) => PathError.matches(e) && e.path.join(".") === "where.handle.regex",
      );
    });

    it("should refuse an invalid grouping before it sends the edit", async () => {
      const client = createTestClient();
      const v = await createChannelView(client, { name: "Channels" });
      await expect(
        client.views.dispatch(v.key, view.set({ path: ["grouping"], value: "grid" })),
      ).rejects.toSatisfy((e) => zod.ParseError.matches(e));
      const stored = await createTestClient().views.retrieve({ key: v.key });
      expect(stored).toMatchObject({ type: "channel", grouping: "folder" });
    });
  });

  describe("delete", () => {
    it("should delete a single view", async () => {
      const client = createTestClient();
      const v = await client.views.create({
        name: "To Delete",
        type: "range",
      });
      await client.views.delete(v.key);
      await expect(client.views.retrieve(v.key)).rejects.toThrow(NotFoundError);
    });

    it("should delete multiple views", async () => {
      const client = createTestClient();
      const views = await client.views.create([
        { name: "Delete 1", type: "range" },
        { name: "Delete 2", type: "status" },
      ]);
      const keys = views.map((v) => v.key);
      await client.views.delete(keys);
      expect(await client.views.retrieve({ key: keys })).toEqual([]);
    });
  });

  describe("cache", () => {
    const client = createTestClient();
    it("should report a view that another client creates", async () => {
      const other = createTestClient();
      await other.connect();
      await waitForStreamLive(other.connection);
      const seen: string[] = [];
      const stop = other.views.onSet((v) => seen.push(v.key));
      const created = await client.views.create({
        name: `on-set-${id.create()}`,
        type: "range",
      });
      await expect.poll(() => seen).toContain(created.key);
      stop();
    });

    it("should report a view that another client deletes", async () => {
      const created = await client.views.create({
        name: `on-delete-${id.create()}`,
        type: "range",
      });
      const other = createTestClient();
      await other.views.retrieve(created.key);
      await waitForStreamLive(other.connection);
      const deleted: string[] = [];
      const stop = other.views.onDelete((key) => deleted.push(key));
      await client.views.delete(created.key);
      await expect.poll(() => deleted).toContain(created.key);
      stop();
    });
  });
});

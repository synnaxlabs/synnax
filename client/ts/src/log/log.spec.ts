// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, id, uuid } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { describe, expect, it, test } from "vitest";

import { NotFoundError } from "@/index";
import { query } from "@/query";
import {
  createTestClient,
  expectDeleted,
  expectLive,
  waitForStreamLive,
} from "@/testutil";

const client = createTestClient();

describe("Log", () => {
  describe("create", () => {
    test("create one", async () => {
      const proj = await client.projects.create({ name: `Log ${id.create()}` });
      const log = await client.logs.create({ project: proj.key, name: "Log" });
      expect(log.name).toEqual("Log");
      expect(log.key).not.toEqual(uuid.ZERO);
      expect(log.channels).toEqual([]);
      expect(log.timestampPrecision).toEqual(3);
    });
    test("keep an explicit timestamp precision of 0", async () => {
      const proj = await client.projects.create({ name: `Log ${id.create()}` });
      const { key } = await client.logs.create({
        project: proj.key,
        name: "Log",
        timestampPrecision: 0,
      });
      expect((await client.logs.retrieve(key)).timestampPrecision).toEqual(0);
    });
  });
  describe("rename", () => {
    test("rename one", async () => {
      const proj = await client.projects.create({ name: `Log ${id.create()}` });
      const log = await client.logs.create({ project: proj.key, name: "Log" });
      await client.logs.rename(log.key, "Log2");
      const res = await client.logs.retrieve(log.key);
      expect(res.name).toEqual("Log2");
    });
  });
  describe("project", () => {
    test("retrieve the logs of a project", async () => {
      const proj = await client.projects.create({ name: `Log ${id.create()}` });
      const other = await client.projects.create({ name: `Log ${id.create()}` });
      const v = await client.logs.create({ project: proj.key, name: "Log" });
      expect(v.project).toEqual(proj.key);
      const owned = await client.logs.retrieve({ projects: [proj.key] });
      expect(owned.map(({ key }) => key)).toEqual([v.key]);
      const unowned = await client.logs.retrieve({ projects: [other.key] });
      expect(unowned).toEqual([]);
    });

    test("move to another project", async () => {
      const proj = await client.projects.create({ name: `Log ${id.create()}` });
      const dest = await client.projects.create({ name: `Log ${id.create()}` });
      const v = await client.logs.create({ project: proj.key, name: "Log" });
      await client.batch.send(client.logs.setProjectRequest(v.key, dest.key));
      const res = await client.logs.retrieve([v.key]);
      expect(mustAt(res, 0).project).toEqual(dest.key);
    });

    test("delete with its project", async () => {
      const proj = await client.projects.create({ name: `Log ${id.create()}` });
      const v = await client.logs.create({ project: proj.key, name: "Log" });
      await client.projects.delete(proj.key);
      await expect
        .poll(async () => await client.logs.retrieve(v.key).catch((e: unknown) => e))
        .toBeInstanceOf(NotFoundError);
    });
  });

  describe("delete", () => {
    test("delete one", async () => {
      const proj = await client.projects.create({ name: `Log ${id.create()}` });
      const log = await client.logs.create({ project: proj.key, name: "Log" });
      await client.logs.delete(log.key);
      await expect(client.logs.retrieve(log.key)).rejects.toThrow(NotFoundError);
    });
  });
});

describe("store", () => {
  it("tombstones deletes from live delete signals", async () => {
    await client.connect();
    const project = await client.projects.create({ name: `log-${id.create()}` });
    const log = await client.logs.create({
      project: project.key,
      name: `log-${id.create()}`,
    });
    await waitForStreamLive(client.connection);
    await client.logs.delete(log.key);
    await expect
      .poll(() => query.Deleted.matches(client.logs.watch(log.key).getCached()))
      .toBe(true);
    const cached = expectDeleted(client.logs.watch(log.key).getCached());
    expect(cached.corpse.name).toEqual(log.name);
  });

  it("keeps a deleted channel and moves to one made again with its name", async () => {
    await client.connect();
    const virtual = (name: string) => ({
      name,
      dataType: DataType.FLOAT32,
      virtual: true,
    });
    const channels = await client.channels.create([
      virtual(`log_${id.create()}`),
      virtual(`log_${id.create()}`),
    ]);
    const kept = mustAt(channels, 0);
    const dead = mustAt(channels, 1);
    const project = await client.projects.create({ name: `log-${id.create()}` });
    const log = await client.logs.create({
      project: project.key,
      name: `log-${id.create()}`,
      channels: [
        { channel: kept.key, alias: "kept" },
        { channel: dead.key, alias: "dead" },
      ],
    });
    await waitForStreamLive(client.connection);
    await client.channels.delete(dead.key);
    const stored = await client.logs.retrieve({ key: log.key });
    expect(stored.channels).toEqual(log.channels);
    const live = await client.channels.create(virtual(dead.handle));
    await expect
      .poll(() =>
        expectLive(client.logs.watch(log.key).getCached()).channels.map(
          ({ channel, alias }) => ({ channel, alias }),
        ),
      )
      .toEqual([
        { channel: kept.key, alias: "kept" },
        { channel: live.key, alias: "dead" },
      ]);
  });

  describe("cache", () => {
    it("should report a log that another client deletes", async () => {
      const created = await client.logs.create({
        project: (await client.projects.create({ name: `Log ${id.create()}` })).key,
        name: "Log",
      });
      const other = createTestClient();
      await other.logs.retrieve(created.key);
      await waitForStreamLive(other.connection);
      const deleted: string[] = [];
      const stop = other.logs.onDelete((key) => deleted.push(key));
      await client.logs.delete(created.key);
      await expect.poll(() => deleted).toContain(created.key);
      stop();
    });
  });
});

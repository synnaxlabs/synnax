// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { id, TimeSpan, TimeStamp, uuid } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { describe, expect, it, vi } from "vitest";

import { channel } from "@/channel";
import { group } from "@/group";
import { AccessDeniedError, NotFoundError, PathError } from "@/index";
import { project } from "@/project";
import { query } from "@/query";
import type { resource } from "@/resource";
import { retention } from "@/retention";
import {
  createTestClient,
  createTestClientWithPolicy,
  waitForStreamLive,
} from "@/testutil";

const client = createTestClient();

const createFolder = async (): Promise<resource.ID> => {
  const { key } = await client.groups.create({
    name: `retention-${id.create()}`,
    scope: "channel",
  });
  return group.resourceID(key);
};

const createRule = async (): Promise<retention.Rule> =>
  await client.retentionRules.create({
    target: await createFolder(),
    keep: TimeSpan.days(30),
  });

const setKeep = (span: TimeSpan): retention.Action =>
  retention.set({ path: ["keep"], value: Number(span.valueOf()) });

describe("retention", () => {
  describe("create", () => {
    it("should keep every range and start in 24 hours", async () => {
      const before = TimeStamp.now();
      const target = await createFolder();
      const rule = await client.retentionRules.create({
        target,
        keep: TimeSpan.days(30),
      });
      expect(rule.target).toEqual(target);
      expect(rule.keep).toEqual(TimeSpan.days(30));
      expect(rule.keepLonger).toEqual([{}]);
      expect(await client.retentionRules.retrieve(rule.key)).toEqual(rule);
      const { starts } = await client.retentionRules.preview({
        target,
        keep: TimeSpan.days(30),
      });
      expect(starts.after(before.add(TimeSpan.hours(23)))).toBe(true);
    });

    it("should create the rules of a channel and a project", async () => {
      const ch = await client.channels.create({
        name: `retention_${id.create()}`,
        dataType: "float32",
        virtual: true,
      });
      const proj = await client.projects.create({ name: `retention-${id.create()}` });
      const targets = [channel.resourceID(ch.key), project.resourceID(proj.key)];
      const rules = await client.retentionRules.create(
        targets.map((target) => ({ target, keep: TimeSpan.days(1), keepLonger: [] })),
      );
      expect(rules.map(({ target }) => target)).toEqual(targets);
      expect(rules.map(({ keepLonger }) => keepLonger)).toEqual([[], []]);
    });

    it("should refuse a second rule for a target", async () => {
      const { target } = await createRule();
      await expect(
        client.retentionRules.create({
          target: target ?? null,
          keep: TimeSpan.days(1),
        }),
      ).rejects.toSatisfy(PathError.matches);
    });

    it("should refuse a caller who may not delete samples", async () => {
      const target = await createFolder();
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [retention.TYPE_RESOURCE_ID, group.TYPE_RESOURCE_ID],
        actions: ["create", "retrieve", "update"],
      });
      await expect(
        userClient.retentionRules.create({ target, keep: TimeSpan.days(1) }),
      ).rejects.toSatisfy(AccessDeniedError.matches);
    });
  });

  describe("preview", () => {
    it("should return what a rule would delete and keep", async () => {
      const now = TimeStamp.now();
      const old = now.sub(TimeSpan.days(90));
      const ch = await client.channels.create({
        name: `retention_${id.create()}`,
        dataType: "float64",
      });
      const values = Array.from({ length: 100 }, (_, i) => i);
      const times = values.map((i) => old.add(TimeSpan.seconds(i)));
      await client.write(old, { time: times, [ch.key]: values });
      // Only this range has the label: ranges of other specs can hold the same time.
      const label = await client.labels.create({
        name: `retention-${id.create()}`,
        color: { type: "fixed", value: "#FF0000" },
      });
      await client.ranges.create({
        name: `retention-${id.create()}`,
        timeRange: mustAt(times, 50).range(mustAt(times, 99).add(1)),
        labels: [label.key],
      });
      const target = channel.resourceID(ch.key);
      const keep = TimeSpan.days(30);
      const every = await client.retentionRules.preview({
        target,
        keep,
        keepLonger: [],
      });
      expect(every.starts.after(now.add(TimeSpan.hours(23)))).toBe(true);
      expect(every.size.valueOf()).toBeGreaterThan(0);
      expect(every.keptRanges).toEqual(0);
      const kept = await client.retentionRules.preview({
        target,
        keep,
        keepLonger: [{ label: label.key }],
      });
      expect(kept.size.valueOf()).toBeGreaterThan(0);
      expect(kept.size.valueOf()).toBeLessThan(every.size.valueOf());
      expect(kept.keptSize.valueOf()).toBeGreaterThan(0);
      expect(kept.keptRanges).toEqual(1);
      const byDefault = await client.retentionRules.preview({ target, keep });
      expect(byDefault.keptRanges).toBeGreaterThanOrEqual(1);
      expect(await client.retentionRules.retrieve({ targets: target })).toEqual([]);
    });

    it("should refuse a target that does not exist", async () => {
      await expect(
        client.retentionRules.preview({
          target: group.resourceID(uuid.create()),
          keep: TimeSpan.days(1),
        }),
      ).rejects.toThrow(NotFoundError);
    });
  });

  describe("retrieve", () => {
    it("should retrieve the rule of a target", async () => {
      const rule = await createRule();
      const other = await createFolder();
      if (rule.target == null) throw new Error("the rule has no target");
      expect(
        await client.retentionRules.retrieve({ targets: [rule.target, other] }),
      ).toEqual([rule]);
      expect(
        await client.retentionRules.retrieve({
          targets: rule.target,
          hasTarget: false,
        }),
      ).toEqual([]);
    });

    it("should throw a NotFoundError for a key with no rule", async () => {
      await expect(client.retentionRules.retrieve(uuid.create())).rejects.toThrow(
        NotFoundError,
      );
    });
  });

  describe("applied", () => {
    it("should return the nearest rule of each channel that stores data", async () => {
      const target = await createFolder();
      const channels = await client.channels.create(
        [false, false, true].map((virtual) => ({
          name: `retention_${id.create()}`,
          dataType: "float32",
          group: target.key,
          virtual,
        })),
      );
      const own = mustAt(channels, 0);
      const inside = mustAt(channels, 1);
      const virtual = mustAt(channels, 2);
      const near = await client.retentionRules.create({ target });
      const nearest = await client.retentionRules.create({
        target: channel.resourceID(own.key),
      });
      expect(await client.retentionRules.applied(inside.key)).toEqual(
        new Map([[inside.key, near]]),
      );
      expect(
        await client.retentionRules.applied([own.key, inside.key, virtual.key]),
      ).toEqual(
        new Map([
          [own.key, nearest],
          [inside.key, near],
        ]),
      );
    });

    it("should throw a NotFoundError for a channel that does not exist", async () => {
      await expect(client.retentionRules.applied(65535)).rejects.toThrow(NotFoundError);
    });
  });

  describe("dispatch", () => {
    it("should shorten a rule in the cache and in the Core", async () => {
      const rule = await createRule();
      await client.retentionRules.retrieve(rule.key);
      await client.retentionRules.dispatch(rule.key, setKeep(TimeSpan.days(1)));
      const cached = await client.retentionRules.retrieve(rule.key);
      expect(cached.keep).toEqual(TimeSpan.days(1));
      const stored = await createTestClient().retentionRules.retrieve(rule.key);
      expect(stored).toEqual(cached);
    });

    it("should drop a time that the Core refuses", async () => {
      const rule = await createRule();
      await client.retentionRules.retrieve(rule.key);
      await expect(
        client.retentionRules.dispatch(rule.key, setKeep(TimeSpan.seconds(1))),
      ).rejects.toSatisfy(PathError.matches);
      expect(await client.retentionRules.retrieve(rule.key)).toEqual(rule);
    });

    it("should reach the cache of another client", async () => {
      const rule = await createRule();
      const other = createTestClient();
      const watched = other.retentionRules.watch(rule.key);
      const off = watched.onChange(vi.fn());
      try {
        await other.retentionRules.retrieve(rule.key);
        await waitForStreamLive(other.connection);
        await client.retentionRules.retrieve(rule.key);
        await client.retentionRules.dispatch(rule.key, setKeep(TimeSpan.days(1)));
        await expect
          .poll(() => {
            const cached = watched.getCached();
            return query.isLive(cached) ? cached.keep : undefined;
          })
          .toEqual(TimeSpan.days(1));
        await client.retentionRules.delete(rule.key);
        await expect.poll(() => query.Deleted.matches(watched.getCached())).toBe(true);
      } finally {
        off();
      }
    });
  });

  describe("delete", () => {
    it("should delete a rule, and ignore a key with no rule", async () => {
      const rule = await createRule();
      await client.retentionRules.delete([rule.key, uuid.create()]);
      await expect(client.retentionRules.retrieve(rule.key)).rejects.toThrow(
        NotFoundError,
      );
    });
  });
});

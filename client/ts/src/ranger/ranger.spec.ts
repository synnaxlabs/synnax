// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  color,
  DataType,
  id,
  math,
  MultiSeries,
  TimeRange,
  TimeSpan,
  TimeStamp,
  uuid,
} from "@synnaxlabs/x";
import { beforeAll, describe, expect, it, vi } from "vitest";

import {
  NotCachedError,
  NotFoundError,
  PathError,
  type Synnax,
  ValidationError,
} from "@/index";
import { query } from "@/query";
import { ranger } from "@/ranger";
import {
  countRequests,
  createTestClient,
  dispatchesTo,
  expectDeleted,
  expectLive,
  holdResponses,
  newStoredChannel,
  RECONCILE_RETRY,
  requestsTo,
  spyOnSend,
  waitForStreamLive,
} from "@/testutil";

const client = createTestClient();

describe("range", () => {
  describe("payload", () => {
    it("should validate the time range", () => {
      const payload = ranger.payloadZ.parse({
        name: "My New One Second Range",
        key: uuid.create(),
        timeRange: { start: 0, end: 1 },
      });
      expect(payload).toBeDefined();
      expect(payload.timeRange.start.valueOf()).toBe(0n);
      expect(payload.timeRange.end.valueOf()).toBe(1n);
    });
    it("should not validate the time range if it is invalid", () => {
      const input = {
        name: "My New One Second Range",
        key: uuid.create(),
        timeRange: { start: 1, end: 0 },
      };
      expect(() => ranger.payloadZ.parse(input)).toThrow(
        "Time range start time must be before or equal to time range end time",
      );
    });
    it("should validate the time range if the end is less than or equal to the maximum value of an int64", () => {
      const input = {
        name: "range with end greater than max int64",
        key: uuid.create(),
        timeRange: { start: 1, end: math.MAX_INT64 },
      };
      const payload = ranger.payloadZ.parse(input);
      expect(payload).toBeDefined();
      expect(payload.timeRange.end.valueOf()).toBe(math.MAX_INT64);
    });
    it("should not validate the time range if the end is greater than the maximum value of an int64", () => {
      const input = {
        name: "range with end greater than max int64",
        key: uuid.create(),
        timeRange: { start: 1, end: math.MAX_INT64 + 1n },
      };
      expect(() => ranger.payloadZ.parse(input)).toThrow(
        "Time range end time must be less than or equal to the maximum value of an int64",
      );
    });
    it("should validate the time range if start is greater than the minimum value of an int64", () => {
      const input = {
        name: "range with start greater than min int64",
        key: uuid.create(),
        timeRange: { start: math.MIN_INT64, end: 0 },
      };
      const payload = ranger.payloadZ.parse(input);
      expect(payload).toBeDefined();
      expect(payload.timeRange.start.valueOf()).toBe(math.MIN_INT64);
      expect(payload.timeRange.end.valueOf()).toBe(0n);
    });
    it("should not validate the time range if start is less than the minimum value of an int64", () => {
      const input = {
        name: "range with start less than min int64",
        key: uuid.create(),
        timeRange: { start: -1n * 2n ** 63n - 1n, end: 0 },
      };
      expect(() => ranger.payloadZ.parse(input)).toThrow(
        "Time range start time must be greater than or equal to the minimum value of an int64",
      );
    });
  });
  describe("create", () => {
    it("should create a single range", async () => {
      const timeRange = TimeStamp.now().spanRange(TimeSpan.seconds(1));
      const range = await client.ranges.create({
        name: "My New One Second Range",
        timeRange,
        color: { type: "fixed", value: "#E774D0" },
      });
      expect(range.key).not.toHaveLength(0);
      expect(timeRange).toEqual(range.timeRange);
      expect(range.color).toEqual({ type: "fixed", value: [231, 116, 208, 255] });
    });
    it("should create multiple ranges", async () => {
      const ranges: ranger.New[] = [
        {
          name: "My New One Second Range",
          timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
        },
        {
          name: "My New Two Second Range",
          timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(2)),
        },
      ];
      const createdRanges = await client.ranges.create(ranges);
      expect(createdRanges).toHaveLength(2);
      expect(createdRanges[0].key).not.toHaveLength(0);
      expect(createdRanges[1].key).not.toHaveLength(0);
      expect(createdRanges[0].timeRange).toEqual(ranges[0].timeRange);
      expect(createdRanges[1].timeRange).toEqual(ranges[1].timeRange);
    });
    it("should create a range with a parent", async () => {
      const parentRange = await client.ranges.create({
        name: "My New Parent Range",
        timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
      });
      const child = await client.ranges.create({
        name: "My New Child Range",
        timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
        parent: parentRange.key,
      });
      expect(child.parent).toEqual(parentRange.key);
      const children = await client.ranges.retrieve({ parents: [parentRange.key] });
      expect(children.map(({ key }) => key)).toEqual([child.key]);
      const retrieved = await client.ranges.retrieve(parentRange.key);
      expect((await retrieved.retrieveChildren()).map(({ key }) => key)).toEqual([
        child.key,
      ]);
    });
    it("should create a range with labels", async () => {
      const lbl = await client.labels.create({
        name: `Created ${id.create()}`,
        color: { type: "fixed", value: "#E774D0" },
      });
      const rng = await client.ranges.create({
        name: "Labeled",
        timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
        labels: [lbl.key],
      });
      expect(rng.labels).toEqual([lbl.key]);
    });
    it("should refuse a range whose key exists and keep its labels", async () => {
      const [held, carried] = await client.labels.create([
        { name: `Held ${id.create()}`, color: { type: "fixed", value: "#E774D0" } },
        { name: `Carried ${id.create()}`, color: { type: "fixed", value: "#E774D0" } },
      ]);
      const rng = await client.ranges.create({
        name: "Labeled",
        timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
        labels: [held.key],
      });
      const create = client.ranges.create({ ...rng.payload, labels: [carried.key] });
      await expect(create).rejects.toThrow(ValidationError);
      await expect(create).rejects.toThrow(`range ${rng.key} already exists`);
      const retrieved = await createTestClient().ranges.retrieve(rng.key);
      expect(retrieved.labels).toEqual([held.key]);
    });
    it("should keep a label change that arrives before the create reply", async () => {
      const lbl = await client.labels.create({
        name: `Late ${id.create()}`,
        color: { type: "fixed", value: "#E774D0" },
      });
      const key = uuid.create();
      const local = createTestClient();
      await local.connect();
      await waitForStreamLive(local.connection);
      const { responded, release } = holdResponses(local, "/range/create");
      const creating = local.ranges.create({
        key,
        name: "Labeled late",
        timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
      });
      await responded;
      await client.ranges.editLabels(key, { added: [lbl.key] });
      await expect
        .poll(() => expectLive(local.ranges.watch(key).getCached()).labels)
        .toContain(lbl.key);
      release();
      await creating;
      expect(expectLive(local.ranges.watch(key).getCached()).labels).toContain(lbl.key);
    });
    it("should keep a child that arrives before the create reply", async () => {
      const key = uuid.create();
      const timeRange = TimeStamp.now().spanRange(TimeSpan.seconds(1));
      const local = createTestClient();
      await local.connect();
      await waitForStreamLive(local.connection);
      const { responded, release } = holdResponses(local, "/range/create");
      const creating = local.ranges.create({ key, name: "Parent late", timeRange });
      await responded;
      await client.ranges.create({ name: "Child", timeRange, parent: key });
      await expect
        .poll(() => expectLive(local.ranges.watch(key).getCached()).hasChildren)
        .toBe(true);
      release();
      expect((await creating).hasChildren).toBe(true);
      expect(expectLive(local.ranges.watch(key).getCached()).hasChildren).toBe(true);
    });
  });

  describe("delete", () => {
    it("should delete a single range", async () => {
      const timeRange = TimeStamp.now().spanRange(TimeSpan.seconds(1));
      const range = await client.ranges.create({
        name: "My New One Second Range",
        timeRange,
      });
      await client.ranges.delete(range.key);
      await expect(async () => await client.ranges.retrieve(range.key)).rejects.toThrow(
        NotFoundError,
      );
    });
  });

  describe("rename", () => {
    it("should rename a single range", async () => {
      const timeRange = TimeStamp.now().spanRange(TimeSpan.seconds(1));
      const range = await client.ranges.create({
        name: "My New One Second Range",
        timeRange,
      });
      await client.ranges.rename(range.key, "My New One Second Range Renamed");
      const renamed = await client.ranges.retrieve(range.key);
      expect(renamed.name).toEqual("My New One Second Range Renamed");
    });
  });

  describe("setters", () => {
    const createRange = async (name: string) =>
      await client.ranges.create({
        name,
        timeRange: TimeStamp.seconds(1).spanRange(TimeSpan.seconds(1)),
      });
    it("should set the end of a range", async () => {
      const r = await createRange("set-end");
      await client.ranges.setEnd(r.key, TimeStamp.seconds(9));
      const stored = await createTestClient().ranges.retrieve(r.key);
      expect(stored.timeRange).toEqual(
        new TimeRange(TimeStamp.seconds(1), TimeStamp.seconds(9)),
      );
    });
    it("should set the time range of a range", async () => {
      const r = await createRange("set-time-range");
      const timeRange = new TimeRange(TimeStamp.seconds(3), TimeStamp.seconds(4));
      await client.ranges.setTimeRange(r.key, timeRange);
      const stored = await createTestClient().ranges.retrieve(r.key);
      expect(stored.timeRange).toEqual(timeRange);
    });
    it("should reject a time range that starts after it ends", async () => {
      const r = await createRange("set-time-range-invalid");
      const err = await client.ranges
        .setTimeRange(r.key, { start: TimeStamp.seconds(5), end: TimeStamp.seconds(4) })
        .catch((e: unknown) => e);
      expect(ValidationError.matches(err)).toBe(true);
      expect(err).toHaveProperty(
        "message",
        expect.stringContaining("time_range.start cannot be after time_range.end"),
      );
      expect((await createTestClient().ranges.retrieve(r.key)).timeRange).toEqual(
        r.timeRange,
      );
    });
    it("should reject an end before the start of the range", async () => {
      const r = await createRange("set-end-invalid");
      const err = await client.ranges.setEnd(r.key, 0).catch((e: unknown) => e);
      expect(ValidationError.matches(err)).toBe(true);
    });
    it("should set a range to a fixed color, then clear it", async () => {
      const r = await createRange("set-color");
      await client.ranges.setColor(r.key, "#ff0000");
      expect((await createTestClient().ranges.retrieve(r.key)).color).toEqual({
        type: "fixed",
        value: color.construct("#ff0000"),
      });
      await client.ranges.setColor(r.key, null);
      expect((await createTestClient().ranges.retrieve(r.key)).color).toBeUndefined();
    });
    it("should set a range to a named color", async () => {
      const r = await createRange("set-color-named");
      const named = await client.colors.create({
        name: `range-color-${id.create()}`,
        light: "#00ff00",
      });
      await client.ranges.setColor(r.key, { type: "named", key: named.key });
      expect((await createTestClient().ranges.retrieve(r.key)).color).toEqual({
        type: "named",
        key: named.key,
      });
    });
    it("should nest a range in a parent, then make it top level", async () => {
      const parent = await createRange("set-parent-parent");
      const child = await createRange("set-parent-child");
      await client.ranges.setParent(child.key, parent);
      expect((await createTestClient().ranges.retrieve(child.key)).parent).toBe(
        parent.key,
      );
      await client.ranges.setParent(child.key, null);
      expect(
        (await createTestClient().ranges.retrieve(child.key)).parent,
      ).toBeUndefined();
    });
    it("should reject a range as its own parent", async () => {
      const r = await createRange("set-parent-self");
      const err = await client.ranges.setParent(r.key, r.key).catch((e: unknown) => e);
      expect(ValidationError.matches(err)).toBe(true);
    });
    it("should reject a parent that is nested in the range", async () => {
      const parent = await createRange("set-parent-cycle-parent");
      const child = await parent.createChildRange({
        name: "set-parent-cycle-child",
        timeRange: TimeStamp.seconds(1).spanRange(TimeSpan.milliseconds(500)),
      });
      const err = await client.ranges
        .setParent(parent.key, child)
        .catch((e: unknown) => e);
      expect(ValidationError.matches(err)).toBe(true);
      expect(
        (await createTestClient().ranges.retrieve(parent.key)).parent,
      ).toBeUndefined();
    });
    it("should create a child range", async () => {
      const parent = await createRange("child-parent");
      const child = await parent.createChildRange({
        name: "child",
        timeRange: TimeStamp.seconds(1).spanRange(TimeSpan.milliseconds(500)),
      });
      expect(child.parent).toBe(parent.key);
      const children = await createTestClient().ranges.retrieve({
        parents: [parent.key],
      });
      expect(children.map(({ key }) => key)).toEqual([child.key]);
    });
  });

  describe("write", () => {
    it("should write data at the start of the range", async () => {
      const data = await newStoredChannel(client, DataType.FLOAT32);
      const start = TimeStamp.now();
      const r = await client.ranges.create({
        name: "write",
        timeRange: start.spanRange(TimeSpan.seconds(10)),
      });
      await r.write({
        time: [start, start.add(TimeSpan.seconds(1))],
        [data.key]: new Float32Array([1, 2]),
      });
      const series = await r.read(data.key);
      expect(Array.from(series)).toEqual([1, 2]);
    });
    it("should write one channel at the start of the range", async () => {
      const data = await newStoredChannel(client, DataType.FLOAT32);
      const start = TimeStamp.now();
      const r = await client.ranges.create({
        name: "write-one",
        timeRange: start.spanRange(TimeSpan.seconds(10)),
      });
      const time = [start, start.add(TimeSpan.seconds(1))];
      await r.write(data.key, new Float32Array([1, 2]), { time });
      const series = await r.read(data.key);
      expect(Array.from(series)).toEqual([1, 2]);
    });
    it("should write one channel object at the start of the range", async () => {
      const data = await newStoredChannel(client, DataType.FLOAT32);
      const start = TimeStamp.now();
      const r = await client.ranges.create({
        name: "write-one-object",
        timeRange: start.spanRange(TimeSpan.seconds(10)),
      });
      const time = [start, start.add(TimeSpan.seconds(1))];
      await r.write(data, new Float32Array([1, 2]), { time });
      const series = await r.read(data.key);
      expect(Array.from(series)).toEqual([1, 2]);
    });
    it("should read one channel object as a MultiSeries", async () => {
      const data = await newStoredChannel(client, DataType.FLOAT32);
      const start = TimeStamp.now();
      const r = await client.ranges.create({
        name: "read-one-object",
        timeRange: start.spanRange(TimeSpan.seconds(10)),
      });
      const time = [start, start.add(TimeSpan.seconds(1))];
      await r.write(data, new Float32Array([1, 2]), { time });
      const series = await r.read(data);
      expect(series).toBeInstanceOf(MultiSeries);
      expect(Array.from(series)).toEqual([1, 2]);
    });
    it("should write a list of the time and channel objects", async () => {
      const data = await newStoredChannel(client, DataType.FLOAT32);
      const start = TimeStamp.now();
      const r = await client.ranges.create({
        name: "write-object-list",
        timeRange: start.spanRange(TimeSpan.seconds(10)),
      });
      await r.write(
        ["time", data],
        [[start, start.add(TimeSpan.seconds(1))], new Float32Array([3, 4])],
      );
      const series = await r.read(data.key);
      expect(Array.from(series)).toEqual([3, 4]);
    });
    it("should write a list of channels at the start of the range", async () => {
      const data = await newStoredChannel(client, DataType.FLOAT32);
      const start = TimeStamp.now();
      const r = await client.ranges.create({
        name: "write-list",
        timeRange: start.spanRange(TimeSpan.seconds(10)),
      });
      await r.write(
        ["time", data.name],
        [[start, start.add(TimeSpan.seconds(1))], new Float32Array([3, 4])],
      );
      const series = await r.read(data.key);
      expect(Array.from(series)).toEqual([3, 4]);
    });
  });

  describe("retrieve", () => {
    it("should retrieve a range by key", async () => {
      const timeRange = TimeStamp.now().spanRange(TimeSpan.seconds(1));
      const range = await client.ranges.create({
        name: "My New One Second Range",
        timeRange,
      });
      const retrieved = await client.ranges.retrieve(range.key);
      expect(retrieved.key).toEqual(range.key);
      expect(retrieved.timeRange).toEqual(range.timeRange);
    });
    it("should retrieve a range by a key object", async () => {
      const timeRange = TimeStamp.now().spanRange(TimeSpan.seconds(1));
      const range = await client.ranges.create({ name: "Key Object Range", timeRange });
      const retrieved = await client.ranges.retrieve({ key: range.key });
      expect(retrieved.key).toEqual(range.key);
    });
    it("should retrieve ranges by a flat filter", async () => {
      const prefix = `flat-${id.create()}`;
      const timeRange = TimeStamp.now().spanRange(TimeSpan.seconds(1));
      const [labeled] = await client.ranges.create([
        { name: `${prefix}-labeled`, timeRange },
        { name: `${prefix}-plain`, timeRange },
      ]);
      const lbl = await client.labels.create({
        name: prefix,
        color: { type: "fixed", value: "#E774D0" },
      });
      await labeled.addLabel(lbl.key);
      const retrieved = await client.ranges.retrieve({
        name: { startsWith: prefix },
        labels: lbl.key,
      });
      expect(retrieved.map((r) => r.key)).toEqual([labeled.key]);
    });
    it("should retrieve a range by name", async () => {
      const timeRange = TimeStamp.now().spanRange(TimeSpan.seconds(1));
      const range = await client.ranges.create({
        name: "My New Three Second Range",
        timeRange,
      });
      const retrieved = await client.ranges.retrieve([range.name]);
      expect(retrieved.length).toBeGreaterThan(0);
      expect(retrieved[0].name).toEqual(range.name);
    });
    it("should retrieve ranges that overlap with the given time range", async () => {
      const timeRange = TimeStamp.hours(500).spanRange(TimeSpan.seconds(1));
      const range = await client.ranges.create({
        name: "My New One Second Range",
        timeRange,
      });
      const retrieved = await client.ranges.retrieve(timeRange);
      expect(retrieved.length).toBeGreaterThan(0);
      expect(retrieved.map((r) => r.key)).toContain(range.key);
    });
    it("should page ranges by end time", async () => {
      const parent = await client.ranges.create({
        name: "End Order Parent",
        timeRange: TimeStamp.seconds(1).spanRange(TimeSpan.seconds(100)),
      });
      const child = async (start: number, end: number) =>
        await client.ranges.create({
          name: `${start}-${end}`,
          timeRange: new TimeRange(TimeStamp.seconds(start), TimeStamp.seconds(end)),
          parent: parent.key,
        });
      const late = await child(1, 50);
      const early = await child(20, 25);
      const middle = await child(30, 35);
      const order: ranger.Order = { field: "time_range_end", descending: false };
      const first = await client.ranges.retrieve({
        where: { parents: [parent.key] },
        order,
        limit: 2,
      });
      expect(first.map((r) => r.key)).toEqual([early.key, middle.key]);
      const last = first[1];
      const rest = await client.ranges.retrieve({
        where: { parents: [parent.key] },
        order,
        after: { key: last.key, timeRangeEnd: last.timeRange.end },
      });
      expect(rest.map((r) => r.key)).toEqual([late.key]);
    });

    it("should retrieve ranges by search term", async () => {
      const prefix = `searchable-range-${id.create()}`;
      const timeRange = TimeStamp.now().spanRange(TimeSpan.seconds(1));
      const names = [`${prefix}-1`, `${prefix}-2`];
      await client.ranges.create(names.map((name) => ({ name, timeRange })));
      const results = await client.ranges.retrieve({ searchTerm: prefix });
      expect(results.map((r) => r.name).sort()).toEqual(names);
    });
  });

  describe("retrieveParent", () => {
    it("should retrieve the parent of a range", async () => {
      const parentRange = await client.ranges.create({
        name: "My New Parent Range",
        timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
      });
      const childRange = await client.ranges.create({
        name: "My New Child Range",
        timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
        parent: parentRange.key,
      });
      const parent = await childRange.retrieveParent();
      expect(parent?.key).toEqual(parentRange.key);
      const fromClient = await client.ranges.retrieveParent(childRange.key);
      expect(fromClient?.key).toEqual(parentRange.key);
    });

    it("should return null for a range with no parent", async () => {
      const rng = await client.ranges.create({
        name: "Top Level",
        timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
      });
      expect(await rng.retrieveParent()).toBeNull();
      expect(await client.ranges.retrieveParent(rng.key)).toBeNull();
    });

    it("should throw a NotFoundError when no range has the key", async () => {
      await expect(client.ranges.retrieveParent(uuid.create())).rejects.toThrow(
        NotFoundError,
      );
    });
  });

  describe("retrieveChildren", () => {
    it("should retrieve the ranges nested in a range", async () => {
      const timeRange = TimeStamp.now().spanRange(TimeSpan.seconds(1));
      const parent = await client.ranges.create({ name: "Parent", timeRange });
      const child = await client.ranges.create({
        name: "Child",
        timeRange,
        parent: parent.key,
      });
      const children = await parent.retrieveChildren();
      expect(children.map(({ key }) => key)).toEqual([child.key]);
    });

    it("should return an empty list for a range with no children", async () => {
      const rng = await client.ranges.create({
        name: "Leaf",
        timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
      });
      expect(await rng.retrieveChildren()).toEqual([]);
    });
  });

  describe("metadata", () => {
    it("should create, get, and delete a single key", async () => {
      const rng = await client.ranges.create({
        name: "My New One Second Range",
        timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
      });
      await rng.metadata.create("foo", "bar");
      const val = await rng.metadata.get("foo");
      expect(val).toEqual("bar");
      await rng.metadata.delete("foo");
      await expect(async () => await rng.metadata.get("foo")).rejects.toThrow(
        NotFoundError,
      );
    });

    it("should create and get multiple keys", async () => {
      const rng = await client.ranges.create({
        name: "My New One Second Range",
        timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
      });
      await rng.metadata.create({ foo: "bar", baz: "qux" });
      const res = await rng.metadata.list();
      expect(res).toEqual({ foo: "bar", baz: "qux" });
    });

    it("should list all keys", async () => {
      const rng = await client.ranges.create({
        name: "My New One Second Range",
        timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
      });
      await rng.metadata.create({ foo: "bar", baz: "qux" });
      const res = await rng.metadata.list();
      expect(res).toEqual({ foo: "bar", baz: "qux" });
    });

    it("should refuse to create a key that exists", async () => {
      const rng = await client.ranges.create({
        name: "My New One Second Range",
        timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
      });
      await rng.metadata.create("foo", "bar");
      const refused = await rng.metadata
        .create("foo", "other")
        .catch((e: unknown) => e);
      expect(ValidationError.matches(refused)).toBe(true);
      if (!PathError.matchExact(refused)) throw new Error("the error has no path");
      expect(refused.path).toEqual(["0", "key"]);
      expect(refused.error.message).toBe("foo already exists");
      expect(await rng.metadata.get("foo")).toEqual("bar");
    });

    it("should apply dispatched actions to a pair", async () => {
      const rng = await client.ranges.create({
        name: "My New One Second Range",
        timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
      });
      await rng.metadata.create("foo", "bar");
      await rng.metadata.dispatch("foo", [
        ranger.metadata.set({ path: ["value"], value: "baz" }),
      ]);
      expect(await rng.metadata.get("foo")).toEqual("baz");
    });

    it("should throw a NotFoundError for a dispatch to a missing pair", async () => {
      const rng = await client.ranges.create({
        name: "My New One Second Range",
        timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
      });
      await expect(
        rng.metadata.dispatch(
          "missing",
          ranger.metadata.set({ path: ["value"], value: "baz" }),
        ),
      ).rejects.toThrow(NotFoundError);
    });

    it("should set the value of a pair", async () => {
      const rng = await client.ranges.create({
        name: "My New One Second Range",
        timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
      });
      await rng.metadata.create("foo", "bar");
      await rng.metadata.set("foo", "baz");
      expect(await rng.metadata.get("foo")).toEqual("baz");
    });

    it("should refuse to set a key with no pair", async () => {
      const rng = await client.ranges.create({
        name: "My New One Second Range",
        timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
      });
      await expect(rng.metadata.set("foo", "bar")).rejects.toThrow(NotFoundError);
    });
  });

  describe("label", () => {
    it("should set and get a label for the range", async () => {
      const rng = await client.ranges.create({
        name: "My New One Second Range",
        timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
      });
      const label = await client.labels.create({
        name: `My New Label ${id.create()}`,
        color: { type: "fixed", value: "#E774D0" },
      });
      await rng.addLabel(label.key);
      const newRange = await createTestClient().ranges.retrieve(rng.key);
      expect(newRange.labels).toEqual([label.key]);
      expect(await newRange.retrieveLabels()).toEqual([label]);
    });

    it("should retrieve labels added after the range was created", async () => {
      const rng = await client.ranges.create({
        name: "Labeled later",
        timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
      });
      const label = await client.labels.create({
        name: `Later ${id.create()}`,
        color: { type: "fixed", value: "#E774D0" },
      });
      await rng.addLabel(label.key);
      expect(await rng.retrieveLabels()).toEqual([label]);
    });

    it("should keep labels in the order they were added", async () => {
      const [first, second, third] = await client.labels.create(
        ["First", "Second", "Third"].map((name) => ({
          name: `${name} ${id.create()}`,
          color: { type: "fixed" as const, value: "#E774D0" },
        })),
      );
      const rng = await client.ranges.create({
        name: "Labeled in order",
        timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
      });
      await client.ranges.editLabels(rng.key, { added: [first.key] });
      await client.ranges.editLabels(rng.key, { added: [second.key, third.key] });
      const order = [first.key, second.key, third.key];
      expect(expectLive(client.ranges.watch(rng.key).getCached()).labels).toEqual(
        order,
      );
      expect((await createTestClient().ranges.retrieve(rng.key)).labels).toEqual(order);
    });

    it("should remove a label from the range", async () => {
      const label = await client.labels.create({
        name: `Removed ${id.create()}`,
        color: { type: "fixed", value: "#E774D0" },
      });
      const rng = await client.ranges.create({
        name: "My New One Second Range",
        timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
        labels: [label.key],
      });
      await rng.removeLabel(label.key);
      const newRange = await createTestClient().ranges.retrieve(rng.key);
      expect(newRange.labels).toEqual([]);
    });
  });

  describe("parent", () => {
    it("should set and get a parent for the range", async () => {
      const parent = await client.ranges.create({
        name: "My New One Second Range",
        timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
      });
      const child = await client.ranges.create({
        name: "My New One Second Range",
        timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
      });
      await client.ranges.dispatch(
        child.key,
        ranger.set({ path: ["parent"], value: parent.key }),
      );
      const stored = await createTestClient().ranges.retrieve(child.key);
      expect(stored.parent).toEqual(parent.key);
      expect((await stored.retrieveParent())?.key).toEqual(parent.key);
    });

    it("should retrieve a parent set after the range was created", async () => {
      const parent = await client.ranges.create({
        name: "Parent",
        timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
      });
      const child = await client.ranges.create({
        name: "Child",
        timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
      });
      await client.ranges.dispatch(
        child.key,
        ranger.set({ path: ["parent"], value: parent.key }),
      );
      expect((await child.retrieveParent())?.key).toEqual(parent.key);
    });

    it("should remove the parent of the range", async () => {
      const parent = await client.ranges.create({
        name: "Parent",
        timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
      });
      const child = await client.ranges.create({
        name: "Child",
        timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
        parent: parent.key,
      });
      await client.ranges.dispatch(
        child.key,
        ranger.remove({ path: [], key: "parent" }),
      );
      expect(
        expectLive(client.ranges.watch(child.key).getCached()).parent,
      ).toBeUndefined();
      const stored = await createTestClient().ranges.retrieve(child.key);
      expect(stored.parent).toBeUndefined();
    });
  });

  describe("hasChildren", () => {
    const timeRange = TimeStamp.now().spanRange(TimeSpan.seconds(1));

    it("should mark a range that has a nested range", async () => {
      const parent = await client.ranges.create({ name: "Parent", timeRange });
      const child = await client.ranges.create({
        name: "Child",
        timeRange,
        parent: parent.key,
      });
      const stored = await createTestClient().ranges.retrieve([parent.key, child.key]);
      expect(stored.map(({ name, hasChildren }) => [name, hasChildren])).toEqual(
        expect.arrayContaining([
          ["Parent", true],
          ["Child", false],
        ]),
      );
    });

    it("should mark a cached range when another client creates a range in it", async () => {
      const remote = createTestClient();
      const parent = await client.ranges.create({ name: "Parent", timeRange });
      await waitForStreamLive(client.connection);
      await remote.ranges.create({ name: "Created", timeRange, parent: parent.key });
      await expect
        .poll(() => expectLive(client.ranges.watch(parent.key).getCached()).hasChildren)
        .toBe(true);
    });

    it("should mark a cached range when another client moves a range into it", async () => {
      const remote = createTestClient();
      const parent = await client.ranges.create({ name: "Parent", timeRange });
      const moved = await client.ranges.create({ name: "Moved", timeRange });
      await remote.ranges.retrieve(moved.key);
      await waitForStreamLive(client.connection);
      await remote.ranges.dispatch(
        moved.key,
        ranger.set({ path: ["parent"], value: parent.key }),
      );
      await expect
        .poll(() => expectLive(client.ranges.watch(parent.key).getCached()).hasChildren)
        .toBe(true);
    });

    it("should clear the mark of a cached range when another client moves its last range out", async () => {
      const remote = createTestClient();
      const parent = await client.ranges.create({ name: "Parent", timeRange });
      const child = await client.ranges.create({
        name: "Child",
        timeRange,
        parent: parent.key,
      });
      await remote.ranges.retrieve(child.key);
      await waitForStreamLive(client.connection);
      await expect
        .poll(() => expectLive(client.ranges.watch(parent.key).getCached()).hasChildren)
        .toBe(true);
      await remote.ranges.setParent(child.key, null);
      await expect
        .poll(() => expectLive(client.ranges.watch(parent.key).getCached()).hasChildren)
        .toBe(false);
    });

    it("should clear the mark of a cached range when another client deletes its last range", async () => {
      const remote = createTestClient();
      const parent = await client.ranges.create({ name: "Parent", timeRange });
      const child = await client.ranges.create({
        name: "Child",
        timeRange,
        parent: parent.key,
      });
      await waitForStreamLive(client.connection);
      await expect
        .poll(() => expectLive(client.ranges.watch(parent.key).getCached()).hasChildren)
        .toBe(true);
      await remote.ranges.delete(child.key);
      await expect
        .poll(() => expectLive(client.ranges.watch(parent.key).getCached()).hasChildren)
        .toBe(false);
    });

    it("should mark a range that its create batch nests a range in", async () => {
      const local = createTestClient();
      const key = uuid.create();
      const [parent, child] = await local.ranges.create([
        { key, name: "Parent", timeRange },
        { name: "Child", timeRange, parent: key },
      ]);
      expect([parent.hasChildren, child.hasChildren]).toEqual([true, false]);
      expect(expectLive(local.ranges.watch(key).getCached()).hasChildren).toBe(true);
    });

    it("should keep the mark when a fetch that predates the child lands", async () => {
      const remote = createTestClient();
      const parent = await client.ranges.create({ name: id.create(), timeRange });
      const local = createTestClient();
      await local.connect();
      await waitForStreamLive(local.connection);
      await local.ranges.retrieve(parent.key);
      const { responded, release } = holdResponses(local, "/range/retrieve");
      const fetching = local.ranges.retrieve({ name: [parent.name] });
      await responded;
      await remote.ranges.create({ name: "Created", timeRange, parent: parent.key });
      await expect
        .poll(() => expectLive(local.ranges.watch(parent.key).getCached()).hasChildren)
        .toBe(true);
      release();
      await fetching;
      expect(expectLive(local.ranges.watch(parent.key).getCached()).hasChildren).toBe(
        true,
      );
    });
  });

  describe("optimistic writes", () => {
    const WRITE_FAILED = new Error("write failed");
    const fail = () => {
      throw WRITE_FAILED;
    };

    const createRange = async () =>
      await client.ranges.create({
        name: `optimistic-${id.create()}`,
        timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
      });

    describe("delete", () => {
      it("should drop the range from the cache before the write commits", async () => {
        const rng = await createRange();
        let duringWrite: query.Cached<ranger.Range> | undefined;
        await client.ranges.delete(rng.key, {
          onOptimistic: () => {
            duringWrite = client.ranges.watch(rng.key).getCached();
          },
        });
        expect(query.isLive(duringWrite)).toBe(false);
      });

      it("should restore the range when the write fails", async () => {
        const rng = await createRange();
        await expect(
          client.ranges.delete(rng.key, { onOptimistic: fail }),
        ).rejects.toBe(WRITE_FAILED);
        expect(expectLive(client.ranges.watch(rng.key).getCached()).name).toEqual(
          rng.name,
        );
      });

      it("should restore the range in its parent's children when the write fails", async () => {
        const parent = await createRange();
        const child = await client.ranges.create({
          name: `optimistic-child-${id.create()}`,
          timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
          parent: parent.key,
        });
        const list = client.ranges.watch({ parents: [parent.key] });
        const off = list.onChange(() => {});
        try {
          expect((await list.retrieve()).records).toHaveLength(1);
          await expect(
            client.ranges.delete(child.key, { onOptimistic: fail }),
          ).rejects.toBe(WRITE_FAILED);
          expect(list.getCached()?.records.map((c) => c.key)).toEqual([child.key]);
        } finally {
          off();
        }
      });
    });

    describe("metadata", () => {
      const cachedPairs = (key: ranger.Key): ranger.metadata.Pair[] =>
        expectLive(client.ranges.metadata.watch(key).getCached());

      // An unsubscribed query never patches its membership, so every spec here
      // holds a subscription for as long as it reads the cached pairs.
      const openRange = async () => {
        const rng = await createRange();
        const off = client.ranges.metadata.watch(rng.key).onChange(vi.fn());
        await client.ranges.metadata.retrieve(rng.key);
        return { rng, off };
      };

      it("should cache a pair before the write commits", async () => {
        const { rng, off } = await openRange();
        try {
          let duringWrite: ranger.metadata.Pair[] = [];
          await rng.metadata.create("foo", "bar", {
            onOptimistic: () => {
              duringWrite = cachedPairs(rng.key);
            },
          });
          expect(duringWrite).toEqual([{ range: rng.key, key: "foo", value: "bar" }]);
        } finally {
          off();
        }
      });

      it("should cache a keyed-object create before the write commits", async () => {
        const { rng, off } = await openRange();
        try {
          let duringWrite: ranger.metadata.Pair[] = [];
          await rng.metadata.create(
            { foo: "bar", baz: "qux" },
            {
              onOptimistic: () => {
                duringWrite = cachedPairs(rng.key);
              },
            },
          );
          expect(duringWrite).toEqual([
            { range: rng.key, key: "foo", value: "bar" },
            { range: rng.key, key: "baz", value: "qux" },
          ]);
        } finally {
          off();
        }
      });

      it("should restore the previous pairs when the set fails", async () => {
        const { rng, off } = await openRange();
        try {
          await rng.metadata.create("foo", "bar");
          await expect(
            rng.metadata.set("foo", "replacement", { onOptimistic: fail }),
          ).rejects.toBe(WRITE_FAILED);
          expect(cachedPairs(rng.key)).toEqual([
            { range: rng.key, key: "foo", value: "bar" },
          ]);
        } finally {
          off();
        }
      });

      it("should drop a pair before the delete commits", async () => {
        const { rng, off } = await openRange();
        try {
          await rng.metadata.create("foo", "bar");
          let duringWrite: ranger.metadata.Pair[] = [];
          await rng.metadata.delete("foo", {
            onOptimistic: () => {
              duringWrite = cachedPairs(rng.key);
            },
          });
          expect(duringWrite).toEqual([]);
        } finally {
          off();
        }
      });

      it("should restore a pair when the delete fails", async () => {
        const { rng, off } = await openRange();
        try {
          await rng.metadata.create("foo", "bar");
          await expect(rng.metadata.delete("foo", { onOptimistic: fail })).rejects.toBe(
            WRITE_FAILED,
          );
          expect(cachedPairs(rng.key)).toEqual([
            { range: rng.key, key: "foo", value: "bar" },
          ]);
        } finally {
          off();
        }
      });
    });
  });
});

// A second client with its own cache: its writes reach the first client only
// through the cluster's change streams, never through a shared cache.
const remote = createTestClient();

const createRange = async (c = client, overrides: Partial<ranger.New> = {}) => {
  const start = TimeStamp.now();
  return await c.ranges.create({
    name: `qry-${id.create()}`,
    timeRange: new TimeRange(start, start.add(TimeStamp.seconds(1))),
    ...overrides,
  });
};

describe("cached reads", () => {
  // Changes made while the stream is still opening are lost (epoch
  // reconciliation repairs them in production); open it up front so remote
  // writes in these specs are always observed.
  beforeAll(async () => await client.connect());

  describe("retrieve", () => {
    it(
      "coalesces concurrent single retrieves into one request",
      { retry: RECONCILE_RETRY },
      async () => {
        const created = [await createRange(), await createRange()];
        const local = createTestClient();
        const count = await countRequests(local);
        const res = await Promise.all(
          created.map(async ({ key }) => await local.ranges.retrieve(key)),
        );
        expect(res.map(({ key }) => key)).toEqual(created.map(({ key }) => key));
        expect(count.to("/range/retrieve")).toHaveLength(1);
      },
    );

    it("does not reject concurrent retrieves when a key in the window is missing", async () => {
      const rng = await createRange();
      const local = createTestClient();
      await local.connect();
      const [ok, missing] = await Promise.allSettled([
        local.ranges.retrieve(rng.key),
        local.ranges.retrieve(uuid.create()),
      ]);
      expect(ok.status).toEqual("fulfilled");
      expect(missing.status).toEqual("rejected");
      if (missing.status === "rejected")
        expect(NotFoundError.matches(missing.reason)).toBe(true);
    });

    it("reflects remote changes on an unsubscribed repeat retrieve", async () => {
      const rng = await createRange();
      const first = await client.ranges.retrieve(rng.key);
      expect(first.name).toEqual(rng.name);
      const renamed = `qry-renamed-${id.create()}`;
      await remote.ranges.rename(rng.key, renamed);
      // Unsubscribed queries hold no frozen answer: repeat retrieves refetch
      // and converge on the remote change once it streams in.
      await expect
        .poll(async () => (await client.ranges.retrieve(rng.key)).name)
        .toBe(renamed);
    });

    it("preserves key order across cached and fetched entries", async () => {
      const a = await createRange();
      const b = await createRange();
      await client.ranges.retrieve(b.key);
      const res = await client.ranges.retrieve([a.key, b.key]);
      expect(res.map((r) => r.key)).toEqual([a.key, b.key]);
    });
  });

  describe("writes during a fetch", () => {
    const cachedName = (c: Synnax, key: ranger.Key): string | undefined => {
      const cached = c.ranges.watch(key).getCached();
      return query.isLive(cached) ? cached.name : undefined;
    };

    const expectRenameKept = async (
      fetch: (local: Synnax, rng: ranger.Range) => Promise<unknown>,
    ) => {
      const rng = await createRange();
      const local = createTestClient();
      await local.connect();
      await waitForStreamLive(local.connection);
      await local.ranges.retrieve(rng.key);
      const { responded, release } = holdResponses(local, "/range/retrieve");
      const fetching = fetch(local, rng);
      await responded;
      const renamed = `qry-renamed-${id.create()}`;
      await remote.ranges.rename(rng.key, renamed);
      await expect.poll(() => cachedName(local, rng.key)).toBe(renamed);
      release();
      await fetching;
      expect(cachedName(local, rng.key)).toBe(renamed);
    };

    it("keeps a change that streams in during a search", async () => {
      await expectRenameKept(
        async (local, rng) => await local.ranges.retrieve({ searchTerm: rng.name }),
      );
    });

    it("keeps a change that streams in during a retrieve by name", async () => {
      await expectRenameKept(
        async (local, rng) => await local.ranges.retrieve(rng.name),
      );
    });
  });

  describe("getCached", () => {
    it("serves a key query straight from the record written by create", async () => {
      const rng = await createRange();
      const cached = expectLive(client.ranges.watch(rng.key).getCached());
      expect(cached.name).toEqual(rng.name);
    });
  });

  describe("onChange", () => {
    it("delivers a remote rename to a subscribed single query", async () => {
      const rng = await createRange();
      const handler = vi.fn();
      const off = client.ranges.watch(rng.key).onChange(handler);
      try {
        await client.ranges.retrieve(rng.key);
        await waitForStreamLive(client.connection);
        const renamed = `qry-renamed-${id.create()}`;
        await remote.ranges.rename(rng.key, renamed);
        await expect
          .poll(() => {
            const cached = client.ranges.watch(rng.key).getCached();
            return query.isLive(cached) && cached.name === renamed;
          })
          .toBe(true);
        expect(handler).toHaveBeenCalled();
      } finally {
        off();
      }
    });

    it("delivers a remote delete as a deleted result carrying the corpse", async () => {
      const rng = await createRange();
      const results: Array<query.Cached<ranger.Range> | undefined> = [];
      const off = client.ranges.watch(rng.key).onChange((r) => results.push(r));
      try {
        await client.ranges.retrieve(rng.key);
        await waitForStreamLive(client.connection);
        await remote.ranges.delete(rng.key);
        await expect
          .poll(() => query.Deleted.matches(client.ranges.watch(rng.key).getCached()))
          .toBe(true);
        const last = expectDeleted(results.at(-1));
        expect(last.corpse.name).toEqual(rng.name);
        await expect(client.ranges.retrieve(rng.key)).rejects.toThrow("deleted");
      } finally {
        off();
      }
    });

    it("delivers the delete of a nested range that a remote delete cascades to", async () => {
      const parent = await createRange();
      const child = await createRange(client, { parent: parent.key });
      const off = client.ranges.watch(child.key).onChange(vi.fn());
      try {
        await client.ranges.retrieve(child.key);
        await waitForStreamLive(client.connection);
        await remote.ranges.delete(parent.key);
        await expect
          .poll(() => query.Deleted.matches(client.ranges.watch(child.key).getCached()))
          .toBe(true);
      } finally {
        off();
      }
    });

    it("serves a record recreated while nothing subscribed to its delete", async () => {
      const rng = await createRange();
      const off = client.ranges.watch(rng.key).onChange(() => {});
      await client.ranges.retrieve(rng.key);
      await waitForStreamLive(client.connection);
      await remote.ranges.delete(rng.key);
      await expect
        .poll(() => query.Deleted.matches(client.ranges.watch(rng.key).getCached()))
        .toBe(true);
      // A surface that tombstones drops its subscriptions, so the recreate
      // lands with nothing listening and the resubscribe follows it.
      off();
      await client.ranges.create({
        key: rng.key,
        name: rng.name,
        timeRange: rng.timeRange,
      });
      const off2 = client.ranges.watch(rng.key).onChange(() => {});
      try {
        expect(query.isLive(client.ranges.watch(rng.key).getCached())).toBe(true);
        expect((await client.ranges.retrieve(rng.key)).name).toEqual(rng.name);
      } finally {
        off2();
      }
    });

    it("delivers a remote label attachment", async () => {
      const rng = await createRange();
      const lbl = await remote.labels.create({
        name: `qry-label-${id.create()}`,
        color: { type: "fixed", value: "#E774D0" },
      });
      const off = client.ranges.watch(rng.key).onChange(vi.fn());
      try {
        await client.ranges.retrieve(rng.key);
        await waitForStreamLive(client.connection);
        await remote.ranges.editLabels(rng.key, { added: [lbl.key] });
        await expect
          .poll(() => {
            const cached = client.ranges.watch(rng.key).getCached();
            return query.isLive(cached) && cached.labels.includes(lbl.key);
          })
          .toBe(true);
      } finally {
        off();
      }
    });

    it("drops a deleted label from the cached ranges that hold it", async () => {
      const [kept, deleted] = await client.labels.create([
        { name: `qry-kept-${id.create()}`, color: { type: "fixed", value: "#E774D0" } },
        {
          name: `qry-deleted-${id.create()}`,
          color: { type: "fixed", value: "#E774D0" },
        },
      ]);
      const rng = await createRange(client, { labels: [kept.key, deleted.key] });
      const off = client.ranges.watch(rng.key).onChange(vi.fn());
      try {
        await client.ranges.retrieve(rng.key);
        await waitForStreamLive(client.connection);
        await remote.labels.delete(deleted.key);
        await expect
          .poll(() => {
            const cached = client.ranges.watch(rng.key).getCached();
            return query.isLive(cached) && cached.labels;
          })
          .toEqual([kept.key]);
      } finally {
        off();
      }
    });
  });

  describe("children", () => {
    it("retrieves children and appends a remotely created child while subscribed", async () => {
      const parent = await createRange();
      const child = await createRange(client, { parent: parent.key });
      const list = client.ranges.watch({ parents: [parent.key] });
      const off = list.onChange(vi.fn());
      try {
        const children = await list.retrieve();
        expect(children.records.map((c) => c.key)).toContain(child.key);
        await waitForStreamLive(client.connection);
        const second = await createRange(remote, { parent: parent.key });
        await expect
          .poll(() => list.getCached()?.records.some((c) => c.key === second.key))
          .toBe(true);
      } finally {
        off();
      }
    });

    it("pages children with a limit and a cursor in a stable order", async () => {
      const parent = await createRange();
      await Promise.all(
        Array.from({ length: 5 }, () => createRange(client, { parent: parent.key })),
      );
      const parents = [parent.key];
      const all = await client.ranges.retrieve({ parents });
      expect(all).toHaveLength(5);
      const first = await client.ranges.retrieve({ parents, limit: 3 });
      const second = await client.ranges.retrieve({
        parents,
        limit: 3,
        after: { key: first[2].key },
      });
      expect(first).toHaveLength(3);
      expect(second).toHaveLength(2);
      const paged = [...first, ...second].map((r) => r.key).sort();
      expect(paged).toEqual(all.map((r) => r.key).sort());
    });

    it("sends the page bounds to the cluster instead of fetching every child", async () => {
      const parent = await createRange();
      await Promise.all(
        Array.from({ length: 3 }, () => createRange(client, { parent: parent.key })),
      );
      const send = spyOnSend(client);
      try {
        const page = await client.ranges.retrieve({ parents: [parent.key], limit: 2 });
        expect(page).toHaveLength(2);
        expect(send).toHaveBeenCalledWith(
          "/range/retrieve",
          expect.objectContaining({ where: { parents: [parent.key] }, limit: 2 }),
          expect.anything(),
          expect.anything(),
        );
      } finally {
        send.mockRestore();
      }
    });
  });

  describe("parent", () => {
    it("retrieves the parent of a child range", async () => {
      const parent = await createRange();
      const child = await createRange(client, { parent: parent.key });
      const res = await client.ranges.retrieveParent(child.key);
      expect(res?.key).toEqual(parent.key);
      expect((await client.ranges.parent.retrieve(child.key))?.key).toEqual(parent.key);
      expect(
        expectLive(client.ranges.parent.watch(child.key).getCached())?.key,
      ).toEqual(parent.key);
    });

    it("throws a NotFoundError for a range that does not exist", async () => {
      await expect(client.ranges.retrieveParent(uuid.create())).rejects.toThrow(
        NotFoundError,
      );
    });

    it("moves a subscribed parent answer when the child moves", async () => {
      const [first, second] = await Promise.all([createRange(), createRange()]);
      const child = await createRange(client, { parent: first.key });
      const off = client.ranges.parent.watch(child.key).onChange(vi.fn());
      try {
        expect((await client.ranges.parent.retrieve(child.key))?.key).toEqual(
          first.key,
        );
        await waitForStreamLive(client.connection);
        await client.ranges.dispatch(
          child.key,
          ranger.set({ path: ["parent"], value: second.key }),
        );
        await expect
          .poll(() => {
            const cached = client.ranges.parent.watch(child.key).getCached();
            return query.isLive(cached) ? cached?.key : undefined;
          })
          .toEqual(second.key);
      } finally {
        off();
      }
    });

    it("updates a subscribed parent answer when the parent is renamed", async () => {
      const parent = await createRange();
      const child = await createRange(client, { parent: parent.key });
      const off = client.ranges.parent.watch(child.key).onChange(vi.fn());
      try {
        await client.ranges.parent.retrieve(child.key);
        await waitForStreamLive(client.connection);
        const name = `renamed-${id.create()}`;
        await client.ranges.rename(parent.key, name);
        await expect
          .poll(() => {
            const cached = client.ranges.parent.watch(child.key).getCached();
            return query.isLive(cached) ? cached?.name : undefined;
          })
          .toEqual(name);
      } finally {
        off();
      }
    });
  });

  describe("labels membership", () => {
    it("admits a newly labeled range and evicts an unlabeled one", async () => {
      const lbl = await client.labels.create({
        name: `qry-lbl-${id.create()}`,
        color: { type: "fixed", value: "#FF0000" },
      });
      const labeled = await createRange();
      await client.ranges.editLabels(labeled.key, { added: [lbl.key] });
      const handler = vi.fn();
      const list = client.ranges.watch({ where: { labels: [lbl.key] } });
      const off = list.onChange(handler);
      try {
        const initial = await list.retrieve();
        expect(initial.records.map((r) => r.key)).toEqual([labeled.key]);
        await waitForStreamLive(client.connection);
        const late = await createRange();
        await client.ranges.editLabels(late.key, { added: [lbl.key] });
        await expect
          .poll(() => list.getCached()?.records.some((r) => r.key === late.key))
          .toBe(true);
        await client.ranges.editLabels(labeled.key, { removed: [lbl.key] });
        await expect
          .poll(() => list.getCached()?.records.every((r) => r.key !== labeled.key))
          .toBe(true);
      } finally {
        off();
      }
    });
  });

  describe("metadata", () => {
    it("retrieves a range's pairs and delivers remote sets to a subscription", async () => {
      const rng = await createRange();
      await rng.metadata.create("foo", "bar");
      const handler = vi.fn();
      const off = client.ranges.metadata.watch(rng.key).onChange(handler);
      try {
        const pairs = await client.ranges.metadata.retrieve(rng.key);
        expect(pairs).toEqual([{ range: rng.key, key: "foo", value: "bar" }]);
        await waitForStreamLive(client.connection);
        const remoteRng = await remote.ranges.retrieve(rng.key);
        await remoteRng.metadata.create("baz", "qux");
        await expect
          .poll(() => {
            const cached = client.ranges.metadata.watch(rng.key).getCached();
            return (
              query.isLive(cached) &&
              cached.some((p) => p.key === "baz" && p.value === "qux")
            );
          })
          .toBe(true);
        await remoteRng.metadata.delete("foo");
        await expect
          .poll(() => {
            const cached = client.ranges.metadata.watch(rng.key).getCached();
            return query.isLive(cached) && cached.every((p) => p.key !== "foo");
          })
          .toBe(true);
      } finally {
        off();
      }
    });

    it("delivers a remote delete of a key that holds the pair key separator", async () => {
      const rng = await createRange();
      await rng.metadata.create("a<--->b", "c");
      const off = client.ranges.metadata.watch(rng.key).onChange(() => {});
      try {
        const pairs = await client.ranges.metadata.retrieve(rng.key);
        expect(pairs).toEqual([{ range: rng.key, key: "a<--->b", value: "c" }]);
        await waitForStreamLive(client.connection);
        const remoteRng = await remote.ranges.retrieve(rng.key);
        await remoteRng.metadata.delete("a<--->b");
        await expect
          .poll(() => {
            const cached = client.ranges.metadata.watch(rng.key).getCached();
            return query.isLive(cached) && cached.length === 0;
          })
          .toBe(true);
      } finally {
        off();
      }
    });
  });
});

describe("store", () => {
  it("caches sugared sets and corpses deletes from live signals", async () => {
    await client.connect();
    const range = await createRange();
    await expect
      .poll(() => {
        const cached = client.ranges.watch(range.key).getCached();
        return query.isLive(cached) ? cached.name : undefined;
      })
      .toEqual(range.name);
    await waitForStreamLive(client.connection);
    await client.ranges.delete(range.key);
    await expect
      .poll(() => query.Deleted.matches(client.ranges.watch(range.key).getCached()))
      .toBe(true);
    const cached = expectDeleted(client.ranges.watch(range.key).getCached());
    expect(cached.corpse.name).toEqual(range.name);
  });
});

describe("dispatch", () => {
  beforeAll(async () => {
    await client.connect();
    await remote.connect();
  });
  const rename = (value: string) => ranger.set({ path: ["name"], value });

  it("should store the actions and keep them in the cached range", async () => {
    const rng = await createRange();
    const end = rng.timeRange.end.add(TimeSpan.seconds(9));
    expect(
      await client.ranges.dispatch(rng.key, [
        rename("Cold flow"),
        ranger.set({ path: ["timeRange", "end"], value: end.valueOf() }),
      ]),
    ).toBe(true);
    const stored = await createTestClient().ranges.retrieve(rng.key);
    expect(stored.name).toBe("Cold flow");
    expect(stored.timeRange.end).toEqual(end);
    const cached = expectLive(client.ranges.watch(rng.key).getCached());
    expect(cached.name).toBe("Cold flow");
    expect(cached.timeRange.end).toEqual(end);
  });

  it("should keep a dispatch that lands before an older fetch", async () => {
    const rng = await createRange();
    await remote.ranges.retrieve(rng.key);
    const local = createTestClient();
    await local.connect();
    await waitForStreamLive(local.connection);
    await local.ranges.retrieve(rng.key);
    const { responded, release } = holdResponses(local, "/range/retrieve");
    const fetching = local.ranges.retrieve({ name: [rng.name] });
    await responded;
    await remote.ranges.dispatch(rng.key, rename("Cold flow"));
    await expect
      .poll(() => expectLive(local.ranges.watch(rng.key).getCached()).name)
      .toBe("Cold flow");
    release();
    await fetching;
    expect(expectLive(local.ranges.watch(rng.key).getCached()).name).toBe("Cold flow");
  });

  it("should throw without a send when the range is not cached", async () => {
    const rng = await createRange(remote);
    const fresh = createTestClient();
    const send = spyOnSend(fresh);
    await expect(fresh.ranges.dispatch(rng.key, rename("Cold flow"))).rejects.toThrow(
      NotCachedError,
    );
    expect(requestsTo(send, "/range/dispatch")).toEqual([]);
  });

  it("should drop actions the Core refuses from the cached range", async () => {
    const rng = await createRange();
    await expect(
      client.ranges.dispatch(rng.key, [
        rename("Cold flow"),
        ranger.set({ path: ["timeRange", "start"], value: "0" }),
      ]),
    ).rejects.toThrow("time_range.start");
    const cached = expectLive(client.ranges.watch(rng.key).getCached());
    expect(cached.name).toBe(rng.name);
    expect(cached.timeRange).toEqual(rng.timeRange);
  });

  it("should throw for an action the range cannot hold without a send", async () => {
    const rng = await createRange();
    const send = spyOnSend(client);
    await expect(
      client.ranges.dispatch(rng.key, ranger.set({ path: ["key"], value: "k" })),
    ).rejects.toThrow("Failed to parse range");
    expect(dispatchesTo(send, "/range/dispatch", rng.key)).toEqual([]);
    expect(expectLive(client.ranges.watch(rng.key).getCached()).name).toBe(rng.name);
  });

  it("should reopen a range with an end that a number cannot hold", async () => {
    const rng = await createRange();
    const { start } = rng.timeRange.numeric;
    expect(
      await client.ranges.dispatch(
        rng.key,
        ranger.set({
          path: ["timeRange"],
          value: { start, end: TimeStamp.MAX.nanoseconds },
        }),
      ),
    ).toBe(true);
    const stored = await createTestClient().ranges.retrieve(rng.key);
    expect(stored.timeRange.end).toEqual(TimeStamp.MAX);
  });

  it("should send a transaction as one dispatch", async () => {
    const rng = await createRange();
    const send = spyOnSend(client);
    const tx = client.ranges.beginTransaction(rng.key);
    tx.add(rename("Cold flow"));
    tx.add(ranger.set({ path: ["color"], value: { type: "fixed", value: "#ff0000" } }));
    expect(expectLive(client.ranges.watch(rng.key).getCached()).name).toBe("Cold flow");
    expect(await tx.commit()).toBe(true);
    expect(dispatchesTo(send, "/range/dispatch", rng.key)).toHaveLength(1);
    const stored = await createTestClient().ranges.retrieve(rng.key);
    expect(stored.name).toBe("Cold flow");
    expect(stored.color).toEqual({ type: "fixed", value: color.construct("#ff0000") });
  });

  it("applies another client's dispatch to a cached range", async () => {
    const rng = await createRange();
    await remote.ranges.retrieve(rng.key);
    await waitForStreamLive(remote.connection);
    await client.ranges.dispatch(rng.key, rename("Cold flow"));
    await expect
      .poll(() => {
        const cached = remote.ranges.watch(rng.key).getCached();
        return query.isLive(cached) ? cached.name : undefined;
      })
      .toBe("Cold flow");
  });

  it("ingests a range that another client creates", async () => {
    await waitForStreamLive(client.connection);
    const rng = await createRange(remote);
    await expect
      .poll(() => {
        const cached = client.ranges.watch(rng.key).getCached();
        return query.isLive(cached) ? cached.name : undefined;
      })
      .toBe(rng.name);
  });

  describe("cache", () => {
    it("should report a range that another client creates", async () => {
      const other = createTestClient();
      await other.connect();
      await waitForStreamLive(other.connection);
      const seen: string[] = [];
      const stop = other.ranges.onSet((v) => seen.push(v.key));
      const created = await client.ranges.create({
        name: `on-set-${id.create()}`,
        timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
      });
      await expect.poll(() => seen).toContain(created.key);
      stop();
    });

    it("should report a range that another client deletes", async () => {
      const created = await client.ranges.create({
        name: `on-delete-${id.create()}`,
        timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
      });
      const other = createTestClient();
      await other.ranges.retrieve(created.key);
      await waitForStreamLive(other.connection);
      const deleted: string[] = [];
      const stop = other.ranges.onDelete((key) => deleted.push(key));
      await client.ranges.delete(created.key);
      await expect.poll(() => deleted).toContain(created.key);
      stop();
    });
  });
});

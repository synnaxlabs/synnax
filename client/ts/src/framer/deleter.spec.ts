// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { id, TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, test } from "vitest";

import { NotFoundError, UnauthorizedError } from "@/index";
import {
  createTestClient,
  newStoredChannel,
  randomSeries,
  secondsLinspace,
} from "@/testutil";

const client = createTestClient();

describe("Deleter", () => {
  test("Client - basic delete", async () => {
    const dataCh = await newStoredChannel(client);
    const data = [1, 2, 3, 4, 5, 6, 7, 8, 9, 10];
    await client.write(TimeStamp.seconds(5), {
      time: secondsLinspace(5, 10),
      [dataCh.key]: data,
    });
    const res = await client.read(TimeRange.MAX, dataCh.key);
    expect(res.data.length).toEqual(10);
    await client.delete(dataCh.key, TimeStamp.seconds(5).range(TimeStamp.seconds(7)));

    const deletedRes = await client.read(TimeRange.MAX, dataCh.key);
    expect(deletedRes.data.length).toEqual(8);
    expect(Array.from(deletedRes)).toEqual([3, 4, 5, 6, 7, 8, 9, 10]);
  });
  test("Client - basic delete by name", async () => {
    const dataCh = await newStoredChannel(client);
    const data = [1, 2, 3, 4, 5, 6, 7, 8, 9, 10];
    await client.write(TimeStamp.seconds(5), {
      time: secondsLinspace(5, 10),
      [dataCh.key]: data,
    });
    const res = await client.read(TimeRange.MAX, dataCh.key);
    expect(res.data.length).toEqual(10);
    await client.delete(dataCh.name, TimeStamp.seconds(5).range(TimeStamp.seconds(7)));

    const deletedRes = await client.read(TimeRange.MAX, dataCh.key);
    expect(deletedRes.data.length).toEqual(8);
    expect(Array.from(deletedRes)).toEqual([3, 4, 5, 6, 7, 8, 9, 10]);
  });
  test("Client - delete a list that mixes objects, names, and keys", async () => {
    const a = await newStoredChannel(client);
    const b = await newStoredChannel(client);
    const c = await newStoredChannel(client);
    await client.write(TimeStamp.seconds(5), {
      time: secondsLinspace(5, 3),
      [a.key]: [1, 2, 3],
      [b.key]: [4, 5, 6],
      [c.key]: [7, 8, 9],
    });
    await client.delete(
      [a, b.name, c.key],
      TimeStamp.seconds(5).range(TimeStamp.seconds(7)),
    );
    const frame = await client.read(TimeRange.MAX, [a, b, c]);
    expect(Array.from(frame.get(a.key))).toEqual([3]);
    expect(Array.from(frame.get(b.key))).toEqual([6]);
    expect(Array.from(frame.get(c.key))).toEqual([9]);
  });
  test("Client - delete key not found", async () => {
    const dataCh = await newStoredChannel(client);
    const data = randomSeries(10, dataCh.dataType);
    await client.write(TimeStamp.seconds(0), {
      time: secondsLinspace(0, 10),
      [dataCh.key]: data,
    });

    await expect(client.delete([dataCh.key, 1232], TimeRange.MAX)).rejects.toThrow(
      NotFoundError,
    );

    const res = await client.read(TimeRange.MAX, dataCh.key);
    expect(res.data).toEqual(data);
  });

  test("Client - delete with a persist only writer", async () => {
    const dataCh = await newStoredChannel(client);

    const writer = await client.openWriter({
      start: TimeStamp.seconds(12),
      channels: [dataCh.key],
      mode: "persist",
    });

    await expect(
      client.delete([dataCh.key], TimeStamp.seconds(12).range(TimeStamp.seconds(30))),
    ).rejects.toThrow(UnauthorizedError);

    await writer.close();
  });

  test("Client - delete while a writer records", async () => {
    const dataCh = await newStoredChannel(client);
    const read = async () => Array.from(await client.read(TimeRange.MAX, dataCh.key));

    const writer = await client.openWriter({
      start: TimeStamp.seconds(10),
      channels: [dataCh.key],
    });
    await writer.write({ time: secondsLinspace(10, 3), [dataCh.key]: [1, 2, 3] });
    await writer.commit();
    await expect
      .poll(async () => {
        await client.delete(dataCh.key, TimeRange.MAX);
        return await read();
      })
      .toEqual([3]);
    await writer.write({ time: TimeStamp.seconds(13), [dataCh.key]: 4 });
    await writer.commit();
    await writer.close();

    expect(await read()).toEqual([3, 4]);
  });

  // Ranges of other specs can hold the same time, so these specs name only their own.
  test("Client - keep the samples in ranges, and preview the delete", async () => {
    const dataCh = await newStoredChannel(client);
    const start = TimeStamp.now();
    const at = (seconds: number) => start.add(TimeSpan.seconds(seconds));
    await client.write(start, {
      time: Array.from({ length: 10 }, (_, i) => at(i)),
      [dataCh.key]: [0, 1, 2, 3, 4, 5, 6, 7, 8, 9],
    });
    const read = async () => Array.from(await client.read(TimeRange.MAX, dataCh.key));
    const { key, name } = await client.ranges.create({
      name: id.create(),
      timeRange: at(4).range(at(6)),
    });
    const bounds = start.range(at(8));

    const preview = await client.previewDelete(dataCh, bounds);
    const loss = preview.ranges.find((r) => r.key === key);
    expect(loss?.name).toEqual(name);
    expect(loss?.size.valueOf()).toBeGreaterThan(0);
    expect(preview.inRanges.valueOf()).toBeGreaterThanOrEqual(loss!.size.valueOf());
    expect(preview.size.valueOf()).toBeGreaterThanOrEqual(preview.inRanges.valueOf());
    expect(preview.hiddenRanges).toEqual(0);
    const kept = await client.previewDelete(dataCh.name, bounds, { keepRanges: true });
    expect(kept.ranges).toHaveLength(0);
    expect(kept.inRanges.valueOf()).toEqual(0);
    expect(kept.size.valueOf()).toBeLessThan(preview.size.valueOf());
    expect(await read()).toHaveLength(10);

    await client.delete(dataCh, bounds, { keepRanges: true });
    expect(await read()).toEqual(expect.arrayContaining([4, 5, 8, 9]));
    await client.delete(dataCh, bounds);
    expect(await read()).toEqual([8, 9]);
  });
});

describe("diskUsage", () => {
  test("Client - the usage of channels and the size in time ranges", async () => {
    const written = await newStoredChannel(client);
    const empty = await newStoredChannel(client);
    await client.write(TimeStamp.seconds(1), {
      time: secondsLinspace(1, 10),
      [written.key]: [1, 2, 3, 4, 5, 6, 7, 8, 9, 10],
    });
    const usage = await client.diskUsage(
      [empty.key, written.name],
      [
        TimeStamp.seconds(0).range(TimeStamp.seconds(100)),
        TimeStamp.seconds(200).range(TimeStamp.seconds(300)),
      ],
    );
    expect(usage.channels.map(({ key }) => key)).toEqual([written.key, empty.key]);
    const [first, second] = usage.channels;
    expect(first.size.valueOf()).toBeGreaterThan(0);
    expect(first.deleted.valueOf()).toEqual(0);
    expect(first.stored?.start).toEqual(TimeStamp.seconds(1));
    expect(second.size.valueOf()).toEqual(0);
    expect(second.stored).toBeUndefined();
    expect(usage.timeRanges.map((s) => s.valueOf())).toEqual([
      first.size.valueOf() + usage.clocks.size.valueOf(),
      0,
    ]);
    expect(usage.unread).toHaveLength(0);
  });
  test("Client - only what a delete would take in time ranges", async () => {
    const one = await newStoredChannel(client);
    const other = await newStoredChannel(client);
    await client.write(TimeStamp.seconds(1), {
      time: secondsLinspace(1, 10),
      [one.key]: [1, 2, 3, 4, 5, 6, 7, 8, 9, 10],
      [other.key]: [1, 2, 3, 4, 5, 6, 7, 8, 9, 10],
    });
    const [full, deletable] = await Promise.all(
      [false, true].map(
        async (deletable) =>
          await client.diskUsage(one, [TimeRange.MAX], { deletable }),
      ),
    );
    const [{ size }] = full.channels;
    expect(full.timeRanges).toEqual([size.add(full.clocks.size)]);
    expect(full.clocks.size.valueOf()).toBeGreaterThan(0);
    expect(deletable).toEqual({ ...full, timeRanges: [size] });
  });
  test("Client - every channel by default, and none for an empty list", async () => {
    const dataCh = await newStoredChannel(client);
    const all = await client.diskUsage();
    expect(all.channels.map(({ key }) => key)).toContain(dataCh.key);
    const none = await client.diskUsage([], [TimeRange.MAX]);
    expect(none.channels).toHaveLength(0);
    expect(none.timeRanges.map((s) => s.valueOf())).toEqual([0]);
  });
});

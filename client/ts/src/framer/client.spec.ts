// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Unreachable } from "@synnaxlabs/freighter";
import { id, MultiSeries, TimeRange, TimeSpan, TimeStamp, url } from "@synnaxlabs/x";
import { describe, expect, expectTypeOf, it, onTestFinished } from "vitest";
import * as z from "zod";

import type { channel } from "@/channel";
import { framer } from "@/framer";
import { UnsupportedError, ValidationError } from "@/index";
import {
  createTestClient,
  newCalculatedChannel,
  newStoredChannel,
  secondsLinspace,
  spyOnDownload,
  testCoreAddress,
} from "@/testutil";
import { Transport } from "@/transport";

const client = createTestClient();

/** @returns count timestamps one second apart, from start. */
const secondsAfter = (start: TimeStamp, count: number): TimeStamp[] =>
  Array.from({ length: count }, (_, i) => start.add(TimeSpan.seconds(i)));

describe("Client", () => {
  describe("openFeed", () => {
    it("should report each failed stream reconnect to onRetry", async () => {
      const transport = new Transport({
        url: new url.URL(testCoreAddress()),
        insecure: true,
      });
      const retries: Error[] = [];
      const unreachable = new framer.Client({
        stream: transport.stream,
        unary: transport.unary,
        file: transport.file,
        retrieveChannels: async () => {
          throw new Unreachable({ message: "core down" });
        },
        retrieveTopLevel: async () => [],
        lookUpProject: async () => "",
        onRetry: (error) => retries.push(error),
      });
      const feed = unreachable.openFeed({
        breaker: { maxRetries: 3, baseInterval: TimeSpan.milliseconds(1) },
      });
      const sub = feed.subscribe({ keys: [1], limit: { variant: "latest", count: 1 } });
      await expect.poll(() => retries.length).toBeGreaterThan(1);
      expect(retries.every((error) => Unreachable.matches(error.cause))).toBe(true);
      sub.close();
      await feed.close();
    });
  });

  describe("read + write", () => {
    it("should correctly write and read a frame of data", async () => {
      const data = await newStoredChannel(client);
      const start = TimeStamp.now();
      await client.write(start, { time: [start], [data.key]: [1] });
      const frame = await client.read({ start, end: start.add(TimeSpan.seconds(1)) }, [
        data.key,
      ]);
      expect(Array.from(frame.time(data.key))).toEqual([start.valueOf()]);
      expect(Array.from(frame.get(data.key))).toEqual([1]);
    });
    /** Creates a channel at the top and one in a new folder. */
    const createInFolder = async (): Promise<{
      top: channel.Channel;
      data: channel.Channel;
      path: string;
    }> => {
      const folder = await client.groups.create({
        name: id.create(),
        scope: "channel",
      });
      const top = await newStoredChannel(client);
      const data = await client.channels.create({
        name: id.create(),
        dataType: "float32",
        group: folder.key,
      });
      return { top, data, path: `${folder.name}.${data.name}` };
    };

    it("should key each column of a read by key when the first lookup is a key", async () => {
      const { top, data } = await createInFolder();
      const start = TimeStamp.now();
      await client.write(start, { time: [start], [data.key]: [1], [top.key]: [2] });
      const frame = await client.read({ start, end: start.add(TimeSpan.seconds(1)) }, [
        data.key,
        top.name,
      ]);
      expect(Array.from(frame.get(data.key))).toEqual([1]);
      expect(Array.from(frame.get(top.key))).toEqual([2]);
    });

    it("should label each column of a read by text when the first lookup is a path, and a key lookup by its channel's path", async () => {
      const { top, data, path } = await createInFolder();
      const start = TimeStamp.now();
      await client.write(start, { time: [start], [data.key]: [1], [top.key]: [2] });
      const frame = await client.read({ start, end: start.add(TimeSpan.seconds(1)) }, [
        top.name,
        data.key,
      ]);
      expect(Array.from(frame.get(path))).toEqual([1]);
      expect(Array.from(frame.get(top.name))).toEqual([2]);
    });

    it("should write a record that names one channel by key and one by path", async () => {
      const { top, data, path } = await createInFolder();
      const start = TimeStamp.now();
      await client.write(start, { time: [start], [top.key]: [2], [path]: [1] });
      const series = await client.read(
        { start, end: start.add(TimeSpan.seconds(1)) },
        data.key,
      );
      expect(Array.from(series)).toEqual([1]);
    });

    it("should read under a reduction", async () => {
      const data = await newStoredChannel(client);
      await client.write(TimeStamp.seconds(1), {
        time: secondsLinspace(1, 8),
        [data.key]: new Float64Array([4, 1, 3, 8, 5, 2, 6, 7]),
      });
      const frame = await client.read(TimeRange.MAX, [data.key], {
        reduction: { variant: "limit", aggregation: "min_max", pointLimit: 4 },
      });
      const series = frame.get(data.key).series[0];
      expect(Array.from(series)).toEqual([1, 8, 2, 7]);
      expect(series.alignmentMultiple).toEqual(2n);
      expect(frame.time(data.key).series[0].alignment).toEqual(series.alignment);
    });
    it("should read the samples of several time ranges in time order", async () => {
      const data = await newStoredChannel(client);
      await client.write(TimeStamp.seconds(1), {
        time: secondsLinspace(1, 8),
        [data.key]: new Float64Array([1, 2, 3, 4, 5, 6, 7, 8]),
      });
      const series = await client.read(
        [
          new TimeRange(TimeStamp.seconds(6), TimeStamp.seconds(8)),
          new TimeRange(TimeStamp.seconds(1), TimeStamp.seconds(3)),
          new TimeRange(TimeStamp.seconds(2), TimeStamp.seconds(3)),
        ],
        data.key,
      );
      expect(Array.from(series)).toEqual([1, 2, 6, 7]);
    });
    it("should correctly write a single series of data", async () => {
      const data = await newStoredChannel(client);
      const start = TimeStamp.now();
      await client.write(start, data.key, 1, { time: start });
    });
    it("should write one channel object", async () => {
      const data = await newStoredChannel(client);
      const start = TimeStamp.now();
      await client.write(start, data, [1, 2], { time: secondsAfter(start, 2) });
      const series = await client.read(TimeRange.MAX, data.key);
      expect(Array.from(series)).toEqual([1, 2]);
    });
    it("should read one channel object as a MultiSeries, and a list of one as a Frame", async () => {
      const data = await newStoredChannel(client);
      const start = TimeStamp.now();
      await client.write(start, data, [1, 2], { time: secondsAfter(start, 2) });
      const series = await client.read(TimeRange.MAX, data);
      expect(series).toBeInstanceOf(MultiSeries);
      expect(Array.from(series)).toEqual([1, 2]);
      const frame = await client.read(TimeRange.MAX, [data]);
      expect(frame).toBeInstanceOf(framer.Frame);
      expect(Array.from(frame.get(data.key))).toEqual([1, 2]);
    });
    it("should write and read a list that mixes objects, names, and keys", async () => {
      const a = await newStoredChannel(client);
      const b = await newStoredChannel(client);
      const c = await newStoredChannel(client);
      const start = TimeStamp.now();
      await client.write(
        start,
        ["time", a, b.name, c.key],
        [secondsAfter(start, 2), [1, 2], [3, 4], [5, 6]],
      );
      const byKey = await client.read(TimeRange.MAX, [a, b.name, c.key]);
      expect(Array.from(byKey.get(a.key))).toEqual([1, 2]);
      expect(Array.from(byKey.get(b.key))).toEqual([3, 4]);
      expect(Array.from(byKey.get(c.key))).toEqual([5, 6]);
      const byName = await client.read(TimeRange.MAX, [b.name, c]);
      expect(Array.from(byName.get(b.name))).toEqual([3, 4]);
      expect(Array.from(byName.get(c.name))).toEqual([5, 6]);
    });
    it("should type a read of one channel or a list as a MultiSeries or a Frame", async () => {
      const params = (await newStoredChannel(client)) as channel.Params;
      const read = await client.read(TimeRange.MAX, params);
      expectTypeOf(read).toEqualTypeOf<MultiSeries | framer.Frame>();
      expect(read).toBeInstanceOf(MultiSeries);
      const latest = await client.readLatest(params, 1);
      expectTypeOf(latest).toEqualTypeOf<MultiSeries | framer.Frame>();
      expect(latest).toBeInstanceOf(MultiSeries);
    });
    it("should release control of the channels when a write fails", async () => {
      const data = await newStoredChannel(client);
      const start = TimeStamp.now();
      await expect(
        client.write(start, ["time", data.name], [[start]]),
      ).rejects.toSatisfy(ValidationError.matches);
      await client.write(start, { time: [start], [data.key]: [1] });
    });
    it("should reject a read of a calculation over a virtual channel", async () => {
      const source = await client.channels.create({
        name: id.create(),
        dataType: "float64",
        virtual: true,
      });
      const calc = await newCalculatedChannel(client, `return ${source.name} * 2`);
      const read = client.read(TimeRange.MAX, calc.key);
      await expect(read).rejects.toThrow(UnsupportedError);
      await expect(read).rejects.toThrow(
        `channel "${source.name}": cannot open iterator on virtual channel`,
      );
    });
  });
  describe("readLatestN", () => {
    it("should correctly read the latest N samples from a single channel", async () => {
      const data = await newStoredChannel(client);
      const start = TimeStamp.now();
      const timeData = secondsAfter(start, 10);
      const dataValues = [1, 2, 3, 4, 5, 6, 7, 8, 9, 10];
      await client.write(start, { time: timeData, [data.key]: dataValues });

      const result = await client.readLatest(data.key, 3);
      expect(Array.from(result)).toEqual([8, 9, 10]);
    });

    it("should correctly read the latest N samples from multiple channels", async () => {
      const [data1, data2] = await Promise.all([
        newStoredChannel(client),
        newStoredChannel(client),
      ]);
      const start = TimeStamp.now();
      const timeData = secondsAfter(start, 10);
      const data1Values = [1, 2, 3, 4, 5, 6, 7, 8, 9, 10];
      const data2Values = [10, 20, 30, 40, 50, 60, 70, 80, 90, 100];
      await client.write(start, {
        time: timeData,
        [data1.key]: data1Values,
        [data2.key]: data2Values,
      });

      const frame = await client.readLatest([data1.key, data2.key], 3);
      expect(Array.from(frame.get(data1.key))).toEqual([8, 9, 10]);
      expect(Array.from(frame.get(data2.key))).toEqual([80, 90, 100]);
      expect(Array.from(frame.time(data1.key))).toEqual([
        timeData[7].valueOf(),
        timeData[8].valueOf(),
        timeData[9].valueOf(),
      ]);
    });

    it("should read the latest N samples of one channel object as a MultiSeries", async () => {
      const data = await newStoredChannel(client);
      const start = TimeStamp.now();
      await client.write(start, data, [1, 2, 3], { time: secondsAfter(start, 3) });
      const series = await client.readLatest(data, 2);
      expect(series).toBeInstanceOf(MultiSeries);
      expect(Array.from(series)).toEqual([2, 3]);
      const frame = await client.readLatest([data], 2);
      expect(frame).toBeInstanceOf(framer.Frame);
      expect(Array.from(frame.get(data.key))).toEqual([2, 3]);
    });

    it("should return empty series when no data exists", async () => {
      const data = await newStoredChannel(client);

      const result = await client.readLatest(data.key, 5);
      expect(Array.from(result)).toEqual([]);
    });

    it("should correctly handle N larger than available data", async () => {
      const data = await newStoredChannel(client);
      const start = TimeStamp.now();
      const timeData = secondsAfter(start, 3);
      const dataValues = [1, 2, 3];
      await client.write(start, { time: timeData, [data.key]: dataValues });

      const result = await client.readLatest(data.key, 10);
      expect(Array.from(result)).toEqual([1, 2, 3]);
    });
  });

  describe("untimed keys", () => {
    const readRequestZ = z.object({ untimedKeys: z.array(z.number()).optional() });

    // untimedKeysOf returns the untimed keys of the read request that read sends.
    const untimedKeysOf = async (
      read: () => Promise<unknown>,
    ): Promise<number[] | undefined> => {
      const download = spyOnDownload(client);
      onTestFinished(() => download.mockRestore());
      await read();
      const call = download.mock.calls.find(([target]) => target === "/frame/read");
      if (call == null) throw new Error("no read request");
      return readRequestZ.parse(call[1]).untimedKeys;
    };

    const createTimed = async (): Promise<[channel.Key, channel.Key]> => {
      const [a, b] = await Promise.all([
        newStoredChannel(client),
        newStoredChannel(client),
      ]);
      const now = TimeStamp.now();
      await client.write(now, { time: [now], [a.key]: [1], [b.key]: [2] });
      return [a.key, b.key];
    };

    it("should send the key of a single channel read as untimed", async () => {
      const [, data] = await createTimed();
      expect(
        await untimedKeysOf(async () => await client.read(TimeRange.MAX, data)),
      ).toEqual([data]);
    });

    it("should send the key of a single channel latest read as untimed", async () => {
      const [, data] = await createTimed();
      expect(await untimedKeysOf(async () => await client.readLatest(data, 1))).toEqual(
        [data],
      );
    });

    it("should send the key of a single channel object read as untimed", async () => {
      const data = await newStoredChannel(client);
      const now = TimeStamp.now();
      await client.write(now, { time: [now], [data.key]: [1] });
      expect(
        await untimedKeysOf(async () => await client.read(TimeRange.MAX, data)),
      ).toEqual([data.key]);
    });

    it("should send no untimed keys for a read of several channels", async () => {
      const [other, data] = await createTimed();
      expect(
        await untimedKeysOf(
          async () => await client.read(TimeRange.MAX, [other, data]),
        ),
      ).toBeUndefined();
    });
  });
});

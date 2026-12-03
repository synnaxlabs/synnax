// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Unreachable } from "@synnaxlabs/freighter";
import { id, TimeRange, TimeSpan, TimeStamp, url } from "@synnaxlabs/x";
import { describe, expect, it, onTestFinished, vi } from "vitest";
import { z } from "zod";

import type { channel } from "@/channel";
import { framer } from "@/framer";
import { UnsupportedError } from "@/index";
import { createTestClient, secondsLinspace, testCoreAddress } from "@/testutil";
import { Transport } from "@/transport";

const client = createTestClient();

describe("Client", () => {
  describe("openFeed", () => {
    it("should report each failed stream reconnect to onRetry", async () => {
      const transport = new Transport({
        url: new url.URL(testCoreAddress()),
        secure: false,
      });
      const retries: Error[] = [];
      const unreachable = new framer.Client({
        stream: transport.stream,
        unary: transport.unary,
        file: transport.file,
        retrieveChannels: async () => {
          throw new Unreachable({ message: "core down" });
        },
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
      const time = await client.channels.create({
        name: id.create(),
        dataType: "timestamp",
        isIndex: true,
      });
      const data = await client.channels.create({
        name: id.create(),
        dataType: "float32",
        index: time.key,
      });
      const start = TimeStamp.now();
      await client.write(start, { [time.key]: [start], [data.key]: [1] });
      const frame = await client.read({ start, end: start.add(TimeSpan.seconds(1)) }, [
        time.key,
        data.key,
      ]);
      expect(Array.from(frame.get(time.key))).toEqual([start.valueOf()]);
      expect(Array.from(frame.get(data.key))).toEqual([1]);
    });
    /** Creates an index at the top and a data channel on it in a new folder. */
    const createInFolder = async (): Promise<{
      time: channel.Channel;
      data: channel.Channel;
      path: string;
    }> => {
      const folder = await client.groups.create({
        name: id.create(),
        scope: "channel",
      });
      const time = await client.channels.create({
        name: id.create(),
        dataType: "timestamp",
        isIndex: true,
      });
      const data = await client.channels.create({
        name: id.create(),
        dataType: "float32",
        index: time.key,
        group: folder.key,
      });
      return { time, data, path: `${folder.name}.${data.name}` };
    };

    it("should key each column of a read by key when the first lookup is a key", async () => {
      const { time, data } = await createInFolder();
      const start = TimeStamp.now();
      await client.write(start, { [time.key]: [start], [data.key]: [1] });
      const frame = await client.read({ start, end: start.add(TimeSpan.seconds(1)) }, [
        String(data.key),
        time.name,
      ]);
      expect(Array.from(frame.get(data.key))).toEqual([1]);
      expect(Array.from(frame.get(time.key))).toEqual([start.valueOf()]);
    });

    it("should label each column of a read by text when the first lookup is a path, and a key lookup by its channel's path", async () => {
      const { time, data, path } = await createInFolder();
      const start = TimeStamp.now();
      await client.write(start, { [time.key]: [start], [data.key]: [1] });
      const frame = await client.read({ start, end: start.add(TimeSpan.seconds(1)) }, [
        time.name,
        String(data.key),
      ]);
      expect(Array.from(frame.get(path))).toEqual([1]);
      expect(Array.from(frame.get(time.name))).toEqual([start.valueOf()]);
    });

    it("should read under a reduction", async () => {
      const time = await client.channels.create({
        name: id.create(),
        dataType: "timestamp",
        isIndex: true,
      });
      const data = await client.channels.create({
        name: id.create(),
        dataType: "float64",
        index: time.key,
      });
      await client.write(TimeStamp.seconds(1), {
        [time.key]: secondsLinspace(1, 8),
        [data.key]: new Float64Array([4, 1, 3, 8, 5, 2, 6, 7]),
      });
      const frame = await client.read(TimeRange.MAX, [time.key, data.key], {
        reduction: { variant: "limit", aggregation: "min_max", pointLimit: 4 },
      });
      const series = frame.get(data.key).series[0];
      expect(Array.from(series)).toEqual([1, 8, 2, 7]);
      expect(series.alignmentMultiple).toEqual(2n);
      expect(frame.get(time.key).series[0].alignment).toEqual(series.alignment);
    });
    it("should read the samples of several time ranges in time order", async () => {
      const time = await client.channels.create({
        name: id.create(),
        dataType: "timestamp",
        isIndex: true,
      });
      const data = await client.channels.create({
        name: id.create(),
        dataType: "float64",
        index: time.key,
      });
      await client.write(TimeStamp.seconds(1), {
        [time.key]: secondsLinspace(1, 8),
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
      const time = await client.channels.create({
        name: id.create(),
        dataType: "timestamp",
        isIndex: true,
      });
      const data = await client.channels.create({
        name: id.create(),
        dataType: "float32",
        index: time.key,
      });
      const start = TimeStamp.now();
      await client.write(start, time.key, start);
      await client.write(start, data.key, 1);
    });
    it("should release control of the channels when a write fails", async () => {
      const time = await client.channels.create({
        name: id.create(),
        dataType: "timestamp",
        isIndex: true,
      });
      const data = await client.channels.create({
        name: id.create(),
        dataType: "float32",
        index: time.key,
      });
      const start = TimeStamp.now();
      await expect(
        client.write(start, [time.key, data.key], [[start]]),
      ).rejects.toThrow();
      await client.write(start, { [time.key]: [start], [data.key]: [1] });
    });
    it("should reject a read of a calculation over a virtual channel", async () => {
      const source = await client.channels.create({
        name: id.create(),
        dataType: "float64",
        virtual: true,
      });
      const calc = await client.channels.create({
        name: id.create(),
        dataType: "float64",
        virtual: true,
        expression: `return ${source.name} * 2`,
      });
      const read = client.read(TimeRange.MAX, calc.key);
      await expect(read).rejects.toThrow(UnsupportedError);
      await expect(read).rejects.toThrow(
        `channel "${source.name}": cannot open an iterator on a virtual channel`,
      );
    });
  });
  describe("readLatestN", () => {
    it("should correctly read the latest N samples from a single channel", async () => {
      const time = await client.channels.create({
        name: id.create(),
        dataType: "timestamp",
        isIndex: true,
      });
      const data = await client.channels.create({
        name: id.create(),
        dataType: "float32",
        index: time.key,
      });
      const start = TimeStamp.now();
      const timeData = [
        start,
        start.add(TimeSpan.seconds(1)),
        start.add(TimeSpan.seconds(2)),
        start.add(TimeSpan.seconds(3)),
        start.add(TimeSpan.seconds(4)),
        start.add(TimeSpan.seconds(5)),
        start.add(TimeSpan.seconds(6)),
        start.add(TimeSpan.seconds(7)),
        start.add(TimeSpan.seconds(8)),
        start.add(TimeSpan.seconds(9)),
      ];
      const dataValues = [1, 2, 3, 4, 5, 6, 7, 8, 9, 10];
      await client.write(start, { [time.key]: timeData, [data.key]: dataValues });

      const result = await client.readLatest(data.key, 3);
      expect(Array.from(result)).toEqual([8, 9, 10]);
    });

    it("should correctly read the latest N samples from multiple channels", async () => {
      const time = await client.channels.create({
        name: id.create(),
        dataType: "timestamp",
        isIndex: true,
      });
      const data1 = await client.channels.create({
        name: id.create(),
        dataType: "float32",
        index: time.key,
      });
      const data2 = await client.channels.create({
        name: id.create(),
        dataType: "float32",
        index: time.key,
      });
      const start = TimeStamp.now();
      const timeData = [
        start,
        start.add(TimeSpan.seconds(1)),
        start.add(TimeSpan.seconds(2)),
        start.add(TimeSpan.seconds(3)),
        start.add(TimeSpan.seconds(4)),
        start.add(TimeSpan.seconds(5)),
        start.add(TimeSpan.seconds(6)),
        start.add(TimeSpan.seconds(7)),
        start.add(TimeSpan.seconds(8)),
        start.add(TimeSpan.seconds(9)),
      ];
      const data1Values = [1, 2, 3, 4, 5, 6, 7, 8, 9, 10];
      const data2Values = [10, 20, 30, 40, 50, 60, 70, 80, 90, 100];
      await client.write(start, {
        [time.key]: timeData,
        [data1.key]: data1Values,
        [data2.key]: data2Values,
      });

      const frame = await client.readLatest([time.key, data1.key, data2.key], 3);
      expect(Array.from(frame.get(data1.key))).toEqual([8, 9, 10]);
      expect(Array.from(frame.get(data2.key))).toEqual([80, 90, 100]);
      expect(Array.from(frame.get(time.key))).toEqual([
        timeData[7].valueOf(),
        timeData[8].valueOf(),
        timeData[9].valueOf(),
      ]);
    });

    it("should return empty series when no data exists", async () => {
      const time = await client.channels.create({
        name: id.create(),
        dataType: "timestamp",
        isIndex: true,
      });
      const data = await client.channels.create({
        name: id.create(),
        dataType: "float32",
        index: time.key,
      });

      const result = await client.readLatest(data.key, 5);
      expect(Array.from(result)).toEqual([]);
    });

    it("should correctly handle N larger than available data", async () => {
      const time = await client.channels.create({
        name: id.create(),
        dataType: "timestamp",
        isIndex: true,
      });
      const data = await client.channels.create({
        name: id.create(),
        dataType: "float32",
        index: time.key,
      });
      const start = TimeStamp.now();
      const timeData = [
        start,
        start.add(TimeSpan.seconds(1)),
        start.add(TimeSpan.seconds(2)),
      ];
      const dataValues = [1, 2, 3];
      await client.write(start, { [time.key]: timeData, [data.key]: dataValues });

      const result = await client.readLatest(data.key, 10);
      expect(Array.from(result)).toEqual([1, 2, 3]);
    });
  });

  describe("untimed keys", () => {
    const readBodyZ = z.object({ untimed_keys: z.array(z.number()).optional() });

    // untimedKeysOf returns the untimed keys of the read request that read sends.
    const untimedKeysOf = async (
      read: () => Promise<unknown>,
    ): Promise<number[] | undefined> => {
      const fetchSpy = vi.spyOn(globalThis, "fetch");
      onTestFinished(() => fetchSpy.mockRestore());
      await read();
      const call = fetchSpy.mock.calls.find(
        ([input]) => typeof input === "string" && input.includes("frame/read"),
      );
      const body = call?.[1]?.body;
      if (!(body instanceof Uint8Array)) throw new Error("no read request");
      return readBodyZ.parse(JSON.parse(new TextDecoder().decode(body))).untimed_keys;
    };

    const createTimed = async (): Promise<[channel.Key, channel.Key]> => {
      const time = await client.channels.create({
        name: id.create(),
        dataType: "timestamp",
        isIndex: true,
      });
      const data = await client.channels.create({
        name: id.create(),
        dataType: "float32",
        index: time.key,
      });
      await client.write(TimeStamp.now(), {
        [time.key]: [TimeStamp.now()],
        [data.key]: [1],
      });
      return [time.key, data.key];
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

    it("should send no untimed keys for a read of several channels", async () => {
      const [time, data] = await createTimed();
      expect(
        await untimedKeysOf(async () => await client.read(TimeRange.MAX, [time, data])),
      ).toBeUndefined();
    });
  });
});

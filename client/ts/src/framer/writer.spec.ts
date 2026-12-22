// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  EOF,
  type FileTransport,
  type UnaryClient,
  type WebSocketClient,
} from "@synnaxlabs/freighter";
import {
  type CrudeSeries,
  DataType,
  errors,
  id,
  Series,
  sleep,
  TimeRange,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";
import { describe, expect, it, test, vi } from "vitest";

import { channel } from "@/channel";
import { framer } from "@/framer";
import { MockWriterStream } from "@/framer/testutil";
import {
  NotFoundError,
  SamplesDroppedError,
  UnauthorizedError,
  ValidationError,
} from "@/index";
import {
  createTestClient,
  newIndexedPair,
  randomSeries,
  secondsLinspace,
} from "@/testutil";

const client = createTestClient();

/** Writes the frame in one writer that starts at one second, then commits it. */
const writeAndCommit = async (
  channels: channel.Channel[],
  frame: Parameters<framer.Writer["write"]>[0],
): Promise<void> => {
  await using writer = await client.openWriter({
    start: TimeStamp.seconds(1),
    channels,
  });
  await writer.write(frame);
  await writer.commit();
};

describe("Writer", () => {
  describe("skipsLate", () => {
    // Writes a sample at 10 s, then one at 5 s, which is late.
    const writeLate = async (writer: framer.Writer, data: channel.Channel) => {
      const write = async (at: number): Promise<void> => {
        await writer.write({
          [data.index]: TimeStamp.seconds(at),
          [data.key]: randomSeries(1, data.dataType),
        });
        await writer.commit();
      };
      await write(10);
      await write(5);
    };

    test("should tell of a late sample and stay open", async () => {
      const [index, data] = await newIndexedPair(client);
      await using writer = await client.openWriter({
        channels: [index, data],
        skipsLate: true,
      });
      const onLate = vi.fn();
      writer.onLate(onLate);
      await writeLate(writer, data);
      await expect
        .poll(() => onLate.mock.calls.flat(2))
        .toMatchObject([
          {
            clock: index.key,
            keys: [data.key],
            samples: 1,
            stamp: TimeStamp.seconds(5),
            last: TimeStamp.seconds(10),
          },
        ]);
      const stored = await client.read(TimeRange.MAX, index.key);
      expect(Array.from(stored)).toEqual([TimeStamp.seconds(10).valueOf()]);
    });

    test("should fail at a late sample without the option", async () => {
      const [index, data] = await newIndexedPair(client);
      const writer = await client.openWriter({ channels: [index, data] });
      const onLate = vi.fn();
      writer.onLate(onLate);
      await expect(writeLate(writer, data)).rejects.toSatisfy((e) =>
        ValidationError.matches(e),
      );
      await expect(writer.close()).rejects.toSatisfy((e) => ValidationError.matches(e));
      expect(onLate).not.toHaveBeenCalled();
    });
  });

  describe("dropped samples", () => {
    test("should throw a SamplesDroppedError on close when nothing stamps the index", async () => {
      const [, data] = await newIndexedPair(client);
      const writer = await client.openWriter({
        start: TimeStamp.seconds(1),
        channels: [data.key],
      });
      await writer.write(data.key, randomSeries(40, data.dataType));
      await writer.commit();
      const close = writer.close();
      await expect(close).rejects.toThrow(SamplesDroppedError);
      await expect(close).rejects.toSatisfy((e) => ValidationError.matches(e));
      await expect(close).rejects.toThrow(
        `channel "${data.name}": count 40: dropped samples`,
      );
      const fr = await client.read(TimeRange.MAX, data.key);
      expect(fr.length).toEqual(0);
    });

    test("should store each sample of each key written before its stamp at its own time", async () => {
      const [index, data] = await newIndexedPair(client);
      const text = await client.channels.create({
        name: `${data.name}_text`,
        dataType: DataType.STRING,
        index: index.key,
      });
      const values = Array.from({ length: 10 }, (_, i) => i);
      const texts = values.map((v) => `s${v}`);
      const dataWriter = await client.openWriter({
        start: TimeStamp.seconds(1),
        channels: [data.key, text.key],
      });
      await dataWriter.write({
        [data.key]: new Series({ data: values, dataType: data.dataType }),
        [text.key]: new Series({ data: texts, dataType: DataType.STRING }),
      });
      {
        await using indexWriter = await client.openWriter({
          start: TimeStamp.seconds(1),
          channels: [index.key],
        });
        await indexWriter.write(index.key, secondsLinspace(1, values.length));
        await indexWriter.commit();
      }
      await dataWriter.commit();
      await dataWriter.close();
      for (const v of values) {
        const start = TimeStamp.seconds(1 + v);
        const fr = await client.read(new TimeRange(start, start.add(TimeSpan.SECOND)), [
          data.key,
          text.key,
        ]);
        expect(fr.get(data.key).series.flatMap((s) => Array.from(s))).toEqual([v]);
        expect(fr.get(text.key).series.flatMap((s) => Array.from(s))).toEqual([
          `s${v}`,
        ]);
      }
    });
  });

  describe("dispose", () => {
    test("should close the writer once at the end of an await using block", async () => {
      const channels = await newIndexedPair(client);
      const writer = await client.openWriter({ start: TimeStamp.seconds(1), channels });
      const close = vi.spyOn(writer, "close");
      {
        await using _ = writer;
      }
      expect(close).toHaveBeenCalledTimes(1);
      await expect(writer.commit()).rejects.toThrow(framer.WriterClosedError);
    });

    test("should dispose a writer that was closed explicitly", async () => {
      const channels = await newIndexedPair(client);
      const writer = await client.openWriter({ start: TimeStamp.seconds(1), channels });
      const close = vi.spyOn(writer, "close");
      {
        await using w = writer;
        await w.close();
      }
      expect(close).toHaveBeenCalledTimes(2);
    });
  });

  // No index channel of these specs is named time.
  describe("the time of a write", () => {
    const times = secondsLinspace(1, 3).map((t) => t.valueOf());

    test("should store it in the index channel of the writer", async () => {
      const [index, data] = await newIndexedPair(client);
      await writeAndCommit([index, data], { time: times, [data.key]: [1, 2, 3] });
      expect(Array.from(await index.read(TimeRange.MAX))).toEqual(times);
      expect(Array.from(await data.read(TimeRange.MAX))).toEqual([1, 2, 3]);
    });

    test("should store it when the writer opens on a data channel alone", async () => {
      const [index, data] = await newIndexedPair(client);
      await writeAndCommit([data], { time: times, [data.key]: [1, 2, 3] });
      expect(Array.from(await index.read(TimeRange.MAX))).toEqual(times);
      expect(Array.from(await data.read(TimeRange.MAX))).toEqual([1, 2, 3]);
    });

    test("should store it in the index channel of each channel of the write", async () => {
      const [indexA, a] = await newIndexedPair(client);
      const [indexB, b] = await newIndexedPair(client);
      await writeAndCommit([a, b], {
        time: times,
        [a.key]: [1, 2, 3],
        [b.key]: [4, 5, 6],
      });
      expect(Array.from(await indexA.read(TimeRange.MAX))).toEqual(times);
      expect(Array.from(await indexB.read(TimeRange.MAX))).toEqual(times);
    });

    test("should store it in a one-call write that names no index channel", async () => {
      const [index, data] = await newIndexedPair(client);
      await client.write(times[0], { time: times, [data.key]: [1, 2, 3] });
      expect(Array.from(await index.read(TimeRange.MAX))).toEqual(times);
    });
  });

  describe("time groups", () => {
    const stamps = (first: number, count: number): bigint[] =>
      secondsLinspace(first, count).map((t) => t.valueOf());

    const timesOf = async (ch: channel.Channel): Promise<bigint[]> => {
      const frame = await client.read(TimeRange.MAX, [ch.key]);
      return Array.from(frame.time(ch.key), (t) => BigInt(t as bigint));
    };

    test.each(["key", "name", "both"])(
      "should store two groups, named by %s, each with its own times",
      async (namedBy) => {
        const [, a] = await newIndexedPair(client);
        const [, b] = await newIndexedPair(client);
        await using writer = await client.openWriter({
          start: TimeStamp.seconds(1),
          channels: [a, b],
          timeGroups: [
            [namedBy === "key" ? a.key : a.name] as channel.Params,
            [namedBy === "name" ? b.name : b.key] as channel.Params,
          ],
        });
        await writer.write({ time: stamps(1, 2), [a.key]: [1, 2] });
        await writer.write({ time: stamps(5, 1), [b.key]: [3] });
        await writer.write({ time: stamps(3, 1), [a.key]: [4] });
        await writer.commit();
        expect(await timesOf(a)).toEqual(stamps(1, 3));
        expect(await timesOf(b)).toEqual(stamps(5, 1));
        expect(Array.from(await a.read(TimeRange.MAX))).toEqual([1, 2, 4]);
        expect(Array.from(await b.read(TimeRange.MAX))).toEqual([3]);
      },
    );

    test("should send one time for two groups that share an index channel", async () => {
      const [index, a] = await newIndexedPair(client);
      const b = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT64,
        index: index.key,
      });
      await using writer = await client.openWriter({
        start: TimeStamp.seconds(1),
        channels: [a, b],
        timeGroups: [a.key, b.key],
      });
      await writer.write({ time: stamps(1, 2), [a.key]: [1, 2], [b.key]: [3, 4] });
      await writer.commit();
      expect(Array.from(await index.read(TimeRange.MAX))).toEqual(stamps(1, 2));
      expect(Array.from(await b.read(TimeRange.MAX))).toEqual([3, 4]);
    });

    test("should store the time of a group in each of its index channels", async () => {
      const [indexA, a] = await newIndexedPair(client);
      const [indexB, b] = await newIndexedPair(client);
      await using writer = await client.openWriter({
        start: TimeStamp.seconds(1),
        channels: [a, b],
        timeGroups: [[a.key, b.key]],
      });
      await writer.write({ time: stamps(1, 2), [a.key]: [1, 2], [b.key]: [3, 4] });
      await writer.commit();
      expect(Array.from(await indexA.read(TimeRange.MAX))).toEqual(stamps(1, 2));
      expect(Array.from(await indexB.read(TimeRange.MAX))).toEqual(stamps(1, 2));
    });

    test("should store a channel in no group at the times of its index channel", async () => {
      const [, a] = await newIndexedPair(client);
      const [indexB, b] = await newIndexedPair(client);
      const [indexC, c] = await newIndexedPair(client);
      const d = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT64,
        index: indexB.key,
      });
      await using writer = await client.openWriter({
        start: TimeStamp.seconds(1),
        channels: [a, b, c, d],
        timeGroups: [[a.key, b.key]],
      });
      await writer.write({
        time: stamps(1, 1),
        [a.key]: [1],
        [b.key]: [2],
        [c.key]: [3],
        [d.key]: [4],
      });
      await writer.write({ time: stamps(2, 1), [c.key]: [5] });
      await writer.commit();
      expect(Array.from(await indexB.read(TimeRange.MAX))).toEqual(stamps(1, 1));
      expect(Array.from(await d.read(TimeRange.MAX))).toEqual([4]);
      expect(Array.from(await indexC.read(TimeRange.MAX))).toEqual(stamps(1, 2));
      expect(Array.from(await c.read(TimeRange.MAX))).toEqual([3, 5]);
    });

    test("should store samples at the stamps of the timeOf channel", async () => {
      const [index, source] = await newIndexedPair(client);
      await client.write(TimeStamp.seconds(1), {
        time: stamps(1, 3),
        [source.key]: [1, 2, 3],
      });
      const derived = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT64,
        index: index.key,
      });
      await using writer = await client.openWriter({
        start: TimeStamp.seconds(1),
        channels: derived,
        timeOf: source.name,
      });
      await writer.write(derived.key, [2, 4, 6]);
      await writer.commit();
      expect(await timesOf(derived)).toEqual(stamps(1, 3));
    });

    test("should store the time of a one-call write of one channel", async () => {
      const [, data] = await newIndexedPair(client);
      await data.write(TimeStamp.seconds(1), new Float64Array([1, 2]), {
        time: stamps(1, 2),
      });
      expect(await timesOf(data)).toEqual(stamps(1, 2));
    });

    test("should stamp a one-call write that is timed on arrival", async () => {
      const [, data] = await newIndexedPair(client);
      const before = TimeStamp.now();
      await data.write(before, new Float64Array([1, 2]), { arrivalTimed: true });
      const [first, last] = await timesOf(data);
      expect(first).toBeGreaterThanOrEqual(before.valueOf());
      expect(last).toBeGreaterThan(first);
    });

    test("should refuse a time in a write that is timed on arrival", async () => {
      const [, data] = await newIndexedPair(client);
      const now = TimeStamp.now();
      await expect(
        data.write(now, new Float64Array([1]), { time: [now], arrivalTimed: true }),
      ).rejects.toThrow("takes its time on arrival");
    });

    describe("one-call writes on a range", () => {
      const rangeAt = async (first: number) =>
        await client.ranges.create({
          name: id.create(),
          timeRange: new TimeRange(TimeStamp.seconds(first), TimeStamp.MAX),
        });

      test("should store one channel at its time option", async () => {
        const [, data] = await newIndexedPair(client);
        const rng = await rangeAt(1);
        await rng.write(data.key, new Float64Array([1, 2]), { time: stamps(1, 2) });
        expect(await timesOf(data)).toEqual(stamps(1, 2));
      });

      test("should store a record at its time", async () => {
        const [, data] = await newIndexedPair(client);
        const rng = await rangeAt(1);
        await rng.write({ time: stamps(1, 2), [data.key]: [1, 2] });
        expect(await timesOf(data)).toEqual(stamps(1, 2));
      });

      test("should store a list with its index channel, with no options", async () => {
        const [index, data] = await newIndexedPair(client);
        const rng = await rangeAt(1);
        await rng.write([index.key, data.key], [stamps(1, 2), [1, 2]]);
        expect(await timesOf(data)).toEqual(stamps(1, 2));
      });

      test("should stamp one channel that is timed on arrival", async () => {
        const [, data] = await newIndexedPair(client);
        const before = TimeStamp.now();
        const rng = await rangeAt(1);
        await rng.write(data.key, new Float64Array([1, 2]), { arrivalTimed: true });
        const [first, last] = await timesOf(data);
        expect(first).toBeGreaterThanOrEqual(before.valueOf());
        expect(last).toBeGreaterThan(first);
      });
    });
  });

  describe("Writer", () => {
    test("basic write", async () => {
      const channels = await newIndexedPair(client);
      const start = TimeStamp.seconds(1);
      const [index, data] = channels;
      await using writer = await client.openWriter({ start, channels });
      await writer.write({
        [index.key]: secondsLinspace(1, 10),
        [data.key]: randomSeries(10, data.dataType),
      });
      await writer.commit();
    });

    test("write without a start", async () => {
      const [index, data] = await newIndexedPair(client);
      {
        await using writer = await client.openWriter({ channels: [index, data] });
        await writer.write({
          [index.key]: secondsLinspace(1, 3),
          [data.key]: new Series({ data: [1, 2, 3], dataType: data.dataType }),
        });
        await writer.commit();
      }
      const fr = await client.read(TimeRange.MAX, [index.key, data.key]);
      expect(fr.get(index.key).series[0].at(0)).toEqual(TimeStamp.seconds(1).valueOf());
      expect(Array.from(fr.get(data.key).series[0])).toEqual([1, 2, 3]);
    });

    it("should parse a bare channel list into a config with no start", () => {
      const cfg = framer.writerConfigZ.parse([1, 2]);
      expect(cfg.channels).toEqual([1, 2]);
      expect(cfg).not.toHaveProperty("start");
    });

    test("bool write and read round-trip", async () => {
      const [index, boolCh] = await newIndexedPair(client, DataType.BOOLEAN);
      const samples = [true, false, true, true, false, false, false, true, true];
      await writeAndCommit([index, boolCh], {
        [index.key]: secondsLinspace(1, samples.length),
        [boolCh.key]: new Series({ data: samples, dataType: DataType.BOOLEAN }),
      });
      const fr = await client.read(TimeRange.MAX, boolCh.key);
      expect(fr.series[0].length).toEqual(samples.length);
      expect(Array.from(fr.series[0])).toEqual(samples);
    });

    test("write to unknown channel key", async () => {
      const channels = await newIndexedPair(client);
      const writer = await client.openWriter({ start: TimeStamp.now(), channels });
      const write = writer.write(
        "nonexistent_channel",
        randomSeries(10, DataType.FLOAT64),
      );
      await expect(write).rejects.toThrow(NotFoundError);
      await expect(write).rejects.toThrow("nonexistent_channel does not exist");
      await writer.close();
    });

    it("should not stream data when mode is set ot persist only", async () => {
      const channels = await newIndexedPair(client);
      const stream = await client.openStreamer(channels);
      const writer = await client.openWriter({
        start: TimeStamp.seconds(1),
        channels,
        mode: framer.WriterMode.Persist,
      });
      const [index, data] = channels;
      try {
        await writer.write({
          [index.key]: secondsLinspace(1, 10),
          [data.key]: randomSeries(10, data.dataType),
        });
      } finally {
        await writer.close();
      }
      // Simulating a timeout.
      const v = await Promise.race([
        stream.read(),
        sleep.sleep(TimeSpan.milliseconds(250)).then(() => 123),
      ]);
      expect(v).toEqual(123);
    });

    test("write with auto commit on", async () => {
      const channels = await newIndexedPair(client);
      const writer = await client.openWriter({
        start: TimeStamp.seconds(1),
        channels,
      });
      const [index, data] = channels;
      try {
        await writer.write({
          [index.key]: secondsLinspace(1, 10),
          [data.key]: randomSeries(10, data.dataType),
        });
      } finally {
        await writer.close();
      }
      expect(true).toBe(true);

      const f = await client.read(
        new TimeRange(TimeStamp.seconds(1), TimeStamp.seconds(11)),
        index.key,
      );
      expect(f.length).toEqual(10);
    });

    test("write with auto commit and alwaysPersist", async () => {
      const channels = await newIndexedPair(client);
      const writer = await client.openWriter({
        start: TimeStamp.seconds(1),
        channels,
        autoIndexPersistInterval: framer.ALWAYS_INDEX_PERSIST_ON_AUTO_COMMIT,
      });
      const [index, data] = channels;
      try {
        await writer.write({
          [index.key]: secondsLinspace(1, 10),
          [data.key]: randomSeries(10, data.dataType),
        });
      } finally {
        await writer.close();
      }
      expect(true).toBe(true);
    });

    test("arrivalTimed stamps the writes of a data channel alone", async () => {
      const [index, data] = await newIndexedPair(client);
      const before = TimeStamp.now();
      const writer = await client.openWriter({
        start: before,
        channels: [data.key],
        arrivalTimed: true,
      });
      try {
        await writer.write(data.key, randomSeries(5, data.dataType));
        await writer.commit();
      } finally {
        await writer.close();
      }
      const f = await client.read(
        new TimeRange(before, TimeStamp.now().add(TimeSpan.seconds(1))),
        index.key,
      );
      expect(f.length).toEqual(5);
    });

    test("arrivalTimed refuses a write that holds the index channel", async () => {
      const [index, data] = await newIndexedPair(client);
      const writer = await client.openWriter({
        channels: [index.key, data.key],
        arrivalTimed: true,
      });
      await expect(async () => {
        try {
          await writer.write({
            [index.key]: secondsLinspace(200, 3),
            [data.key]: randomSeries(3, data.dataType),
          });
          await writer.commit();
        } finally {
          await writer.close();
        }
      }).rejects.toThrow("takes its time on arrival");
      const f = await client.read(TimeRange.MAX, index.key);
      expect(f.length).toEqual(0);
    });

    test("write with auto commit and a set interval", async () => {
      const channels = await newIndexedPair(client);
      const writer = await client.openWriter({
        start: TimeStamp.seconds(1),
        channels,
        autoIndexPersistInterval: TimeSpan.milliseconds(100),
      });
      const [index, data] = channels;
      try {
        await writer.write({
          [index.key]: secondsLinspace(1, 10),
          [data.key]: randomSeries(10, data.dataType),
        });
      } finally {
        await writer.close();
      }
      expect(true).toBe(true);
    });

    test("write with auto-commit off and incorrect data length validation error", async () => {
      const channels = await newIndexedPair(client);
      const writer = await client.openWriter({
        start: TimeStamp.seconds(1),
        channels,
      });
      await expect(async () => {
        await writer.write({
          [channels[0].key]: secondsLinspace(1, 10),
          [channels[1].key]: randomSeries(11, channels[1].dataType),
        });
        await writer.commit();
        await writer.close();
      }).rejects.toThrow(ValidationError);
    });

    test("write with out of order timestamp", async () => {
      const indexCh = await client.channels.create({
        name: id.create(),
        dataType: DataType.TIMESTAMP,
        isIndex: true,
      });

      const dataCh = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT64,
        index: indexCh.key,
      });

      const writer = await client.openWriter({
        start: TimeStamp.seconds(1),
        channels: [indexCh.key, dataCh.key],
      });

      await writer.write({ [indexCh.key]: TimeStamp.seconds(10), [dataCh.key]: 0 });
      await writer.write({ [indexCh.key]: TimeStamp.seconds(9), [dataCh.key]: 1 });
      // A write does not wait for the Core, so the commit is the first call that must
      // see the error.
      await expect(writer.commit()).rejects.toThrow(ValidationError);
      await expect(writer.close()).rejects.toThrow(ValidationError);
    });

    test("write with errOnUnauthorized", async () => {
      const channels = await newIndexedPair(client);
      const w1 = await client.openWriter({
        start: new TimeStamp(TimeSpan.milliseconds(500)),
        channels,
      });

      await expect(
        client.openWriter({
          start: TimeStamp.now(),
          channels,
          errOnUnauthorized: true,
        }),
      ).rejects.toThrow(UnauthorizedError);
      await w1.close();
    });

    test("commitResult reports a commit without control", async () => {
      const channels = await newIndexedPair(client);
      const [index, data] = channels;
      const start = TimeStamp.seconds(5);
      const frame = (second: number) => ({
        [index.key]: secondsLinspace(second, 1),
        [data.key]: randomSeries(1, data.dataType),
      });
      await using low = await client.openWriter({
        start,
        channels,
        authorities: 10,
        enableAutoCommit: false,
      });
      await low.write(frame(5));
      // The acknowledged command orders the write before the next writer opens.
      await low.setAuthority(10);
      const high = await client.openWriter({ start, channels, authorities: 20 });
      try {
        const denied = await low.commitResult();
        expect(denied.authorized).toBe(false);
      } finally {
        await high.close();
      }
      await low.write(frame(6));
      const granted = await low.commitResult();
      expect(granted.authorized).toBe(true);
      expect(granted.end).toEqual(TimeStamp.seconds(6).add(1));
    });

    describe("time options", () => {
      interface TimeOptions {
        timeGroups?: channel.Params[];
        arrivalTimed?: boolean;
        timeOf?: channel.Key | channel.Name;
      }

      // "3" is the text of the key of "source". "1048580" is the key of "keyed", and
      // "1048581" is the key of no channel.
      const channels = [
        ...["a", "b", "source", "3", "2024", "1048580", "1048581"].map((name, i) => ({
          key: i + 1,
          name,
        })),
        { key: 1048580, name: "keyed" },
        { key: 1048590, name: "1048590" },
        { key: 1048600, name: "only_key" },
        { key: 1048610, name: "0" },
      ].map((ch) =>
        channel.payloadZ.parse({ ...ch, dataType: DataType.FLOAT64, index: 9 }),
      );

      // A client over a transport that keeps what each writer sends. It replies to each
      // command that is not a write, as the Core does.
      const createRecorder = () => {
        const sent: Array<Record<string, any>> = [];
        // The names of each request for the channels in no group.
        const topLevel: string[][] = [];
        const openStream = () =>
          new MockWriterStream((req) => {
            sent.push(req);
            return { clocks: [8, 9] };
          });
        const transport = {
          withCodec: () => transport,
          stream: async () => openStream(),
        };
        const recorder = new framer.Client({
          stream: transport as unknown as WebSocketClient,
          unary: {} as UnaryClient,
          file: {} as FileTransport,
          retrieveChannels: async (params) =>
            params.map((lookup) => {
              const ch = channels.find((c) => c.key === lookup || c.name === lookup);
              if (ch == null) throw new NotFoundError(`no channel ${lookup}`);
              return ch;
            }),
          retrieveTopLevel: async (names) => {
            topLevel.push(names);
            return channels.filter(({ name }) => names.includes(name));
          },
        });
        return { recorder, sent, topLevel };
      };

      it.each<[string, TimeOptions, object]>([
        ["none", {}, { arrivalTimed: false }],
        [
          "groups of names and keys",
          { timeGroups: [["a"], [2]] },
          { arrivalTimed: false, timeGroups: [[1], [2]] },
        ],
        [
          "groups of channels, timed on arrival",
          { timeGroups: [channels.slice(0, 2)], arrivalTimed: true },
          { arrivalTimed: true, timeGroups: [[1, 2]] },
        ],
        ["a source name", { timeOf: "source" }, { arrivalTimed: false, timeOf: 3 }],
        ["a source key", { timeOf: 3 }, { arrivalTimed: false, timeOf: 3 }],
        [
          "a source name of digits",
          { timeOf: "3" },
          { arrivalTimed: false, timeOf: 4 },
        ],
      ])("should open with %s", async (_, options, expected) => {
        const { recorder, sent } = createRecorder();
        await recorder.openWriter({ channels: ["a", "b"], ...options });
        const { keys, timeGroups, arrivalTimed, timeOf } = sent[0].config;
        expect(keys).toEqual([1, 2]);
        expect({ timeGroups, arrivalTimed, timeOf }).toEqual(expected);
      });

      it("should read digits as a name when it sets the authority of one channel", async () => {
        const { recorder, sent } = createRecorder();
        const writer = await recorder.openWriter({ channels: ["source", "3"] });
        await writer.setAuthority("3", 200);
        expect(sent[1].config).toEqual({ keys: [4], authorities: [200] });
      });

      it("should reach a key by a map or a number when a name holds its digits", async () => {
        const { recorder, sent } = createRecorder();
        const writer = await recorder.openWriter({ channels: [6, 1048580] });
        await writer.setAuthority(
          new Map([
            [1048580, 200],
            [6, 100],
          ]),
        );
        expect(sent[1].config).toEqual({ keys: [1048580, 6], authorities: [200, 100] });
        await writer.write(1048580, [1]);
        expect(sent[2].frame.keys).toEqual([1048580]);
        await expect(writer.setAuthority({ 1048580: 200 })).rejects.toThrow(
          "1048580 is the name of channel 6",
        );
        expect(sent).toHaveLength(3);
      });

      it("should read a property of digits below every key as a name in a one-shot write", async () => {
        const { recorder, sent, topLevel } = createRecorder();
        await recorder.write(0, { "2024": [1] });
        expect(sent[0].config.keys).toEqual([5]);
        expect(topLevel).toEqual([]);
      });

      it("should not write a property of 0 to a channel with the name 0", async () => {
        const { recorder, sent } = createRecorder();
        await expect(recorder.write(0, { 0: [1] })).rejects.toThrow("no channel 0");
        expect(sent).toHaveLength(0);
      });

      it.each([
        ["the key of another channel", "1048580", 6],
        ["the key of no channel", "1048581", 7],
      ])(
        "should refuse a one-shot write of a property that is a name and %s",
        async (_, label, key) => {
          const { recorder, sent } = createRecorder();
          await expect(recorder.write(0, { [label]: [1] })).rejects.toThrow(
            `${label} is the name of channel ${key}, and a record reads it as the key ${label}`,
          );
          expect(sent).toHaveLength(0);
        },
      );

      it("should write one shot to a key, or to a name of digits in a list", async () => {
        const { recorder, sent, topLevel } = createRecorder();
        await recorder.write(0, [1048580], [[1]]);
        await recorder.write(0, ["1048580"], [[1]]);
        await recorder.write(0, { a: [1], 3: [1] });
        expect(topLevel).toEqual([]);
        await recorder.write(0, { 1048590: [1], 1048600: [1], 3: [1] });
        expect(topLevel).toEqual([["1048590", "1048600"]]);
        expect(
          sent.filter(({ config }) => config != null).map(({ config }) => config.keys),
        ).toEqual([[1048580], [6], [4, 1], [4, 1048590, 1048600]]);
      });

      it("should send the time of each group under the clock that the Core gave it", async () => {
        const { recorder, sent } = createRecorder();
        const writer = await recorder.openWriter({
          channels: ["a", "b"],
          timeGroups: [["a"], ["b"]],
        });
        await writer.write({ time: [5n], a: [1] });
        await writer.write({ time: [6n], b: [2] });
        expect(sent.slice(1).map(({ frame }) => frame.keys)).toEqual([
          [1, 8],
          [2, 9],
        ]);
      });

      it("should refuse a group with an unknown name before the stream opens", async () => {
        const { recorder, sent } = createRecorder();
        await expect(
          recorder.openWriter({ channels: ["a"], timeGroups: [["nope"]] }),
        ).rejects.toThrow(NotFoundError);
        expect(sent).toEqual([]);
      });

      it.each<[string, (c: framer.Client) => Promise<void>, channel.Key[]]>([
        ["one channel", (c) => c.write(1, "a", [1], { arrivalTimed: true }), [1]],
        [
          "a list",
          (c) => c.write(1, ["a", "b"], [[1], [2]], { arrivalTimed: true }),
          [1, 2],
        ],
        [
          "a record",
          (c) => c.write(1, { a: [1], b: [2] }, { arrivalTimed: true }),
          [1, 2],
        ],
      ])("should write %s timed on arrival", async (_, write, keys) => {
        const { recorder, sent } = createRecorder();
        await write(recorder);
        expect(sent[0].config).toMatchObject({ keys, arrivalTimed: true });
        expect(sent[1].frame.keys).toEqual(keys);
      });

      it("should refuse time beside a list of channels", async () => {
        const { recorder, sent } = createRecorder();
        const opts: framer.WriteChannelOptions = { time: [1] };
        await expect(recorder.write(1, ["a"], [[1]], opts)).rejects.toThrow(
          "time is only for a write of one channel",
        );
        await expect(recorder.write(1, { a: [1] }, opts)).rejects.toThrow(
          ValidationError,
        );
        expect(sent).toEqual([]);
      });
    });

    describe("after the stream ends", () => {
      const time = new channel.Channel({
        key: 1,
        name: "time",
        dataType: DataType.TIMESTAMP,
        isIndex: true,
      });
      // A writer whose stream answers only the open, and ends as the spec says.
      const openEndable = async () => {
        const stream = new MockWriterStream(({ command }) =>
          command === framer.WriterCommand.Open ? {} : null,
        );
        const transport = { withCodec: () => transport, stream: async () => stream };
        const writer = await framer.Writer._open(
          async () => [time.payload],
          transport as unknown as WebSocketClient,
          { channels: [time.key] },
        );
        return { writer, stream };
      };
      const write = async (writer: framer.Writer) =>
        await writer.write(time.key, TimeStamp.seconds(1));
      // Lets the writer read what the stream holds.
      const settle = async () => await new Promise((resolve) => setTimeout(resolve));

      test("should throw EOF when the Core ends the stream during a commit", async () => {
        const { writer, stream } = await openEndable();
        const commit = writer.commitResult();
        await settle();
        stream.end(new EOF());
        await expect(commit).rejects.toThrow(EOF);
      });

      test("should throw the Core's error from a commit that waits when the stream ends", async () => {
        const { writer, stream } = await openEndable();
        const commit = writer.commitResult();
        await settle();
        stream.end(new ValidationError("invalid frame"));
        await expect(commit).rejects.toThrow(ValidationError);
      });

      test("should throw WriterClosedError when the Core ended the stream before", async () => {
        const { writer, stream } = await openEndable();
        stream.end(new EOF());
        await settle();
        await expect(writer.commitResult()).rejects.toThrow(framer.WriterClosedError);
      });

      test("should throw WriterClosedError when the writer was closed", async () => {
        const { writer } = await openEndable();
        await writer.close();
        await expect(writer.commitResult()).rejects.toThrow(framer.WriterClosedError);
      });

      test("should throw WriterClosedError from the first write after the Core ended the stream", async () => {
        const { writer, stream } = await openEndable();
        stream.end(new EOF());
        await settle();
        await expect(write(writer)).rejects.toThrow(framer.WriterClosedError);
        await writer.close();
      });

      test("should throw WriterClosedError from a write whose send finds the socket closed", async () => {
        const { writer, stream } = await openEndable();
        stream.socketClosed = true;
        const failed = expect(write(writer)).rejects.toThrow(framer.WriterClosedError);
        await settle();
        stream.end(new EOF());
        await failed;
        await writer.close();
      });

      test("should throw the Core's error from a write whose send finds the socket closed", async () => {
        const { writer, stream } = await openEndable();
        stream.socketClosed = true;
        const failed = expect(write(writer)).rejects.toThrow(ValidationError);
        await settle();
        stream.end(new ValidationError("invalid frame"));
        await failed;
      });

      test("should go on after a reply that no call waits for", async () => {
        const { writer, stream } = await openEndable();
        stream.reply({ command: framer.WriterCommand.Write });
        await settle();
        await write(writer);
        const commit = writer.commitResult();
        await settle();
        stream.reply({ command: framer.WriterCommand.Write });
        stream.reply({ command: framer.WriterCommand.Commit });
        await expect(commit).resolves.toMatchObject({ authorized: true });
        await writer.close();
      });

      test("should give each of two commits at once its own answer", async () => {
        const { writer, stream } = await openEndable();
        const calls = Promise.all([
          write(writer),
          writer.commit(),
          write(writer),
          writer.commit(),
        ]);
        await settle();
        const ends = [TimeStamp.seconds(1), TimeStamp.seconds(2)];
        ends.forEach((end) =>
          stream.reply({ command: framer.WriterCommand.Commit, end }),
        );
        const [, first, , second] = await calls;
        expect([first, second]).toEqual(ends);
        await writer.close();
      });

      describe("onEnd", () => {
        test("should hear an error reply once with no call after it", async () => {
          const { writer, stream } = await openEndable();
          const onEnd = vi.fn();
          writer.onEnd(onEnd);
          stream.reply({
            command: framer.WriterCommand.Write,
            err: errors.encode(new ValidationError("invalid frame")),
          });
          await settle();
          stream.end(new EOF());
          await settle();
          expect(onEnd).toHaveBeenCalledTimes(1);
          expect(onEnd.mock.calls[0][0]).toBeInstanceOf(ValidationError);
          await expect(write(writer)).rejects.toThrow(ValidationError);
          await expect(writer.close()).rejects.toThrow(ValidationError);
          await expect(writer.close()).rejects.toThrow(ValidationError);
          expect(onEnd).toHaveBeenCalledTimes(1);
        });

        test("should hear WriterClosedError when the Core ends the stream", async () => {
          const { writer, stream } = await openEndable();
          const onEnd = vi.fn();
          writer.onEnd(onEnd);
          stream.end(new EOF());
          await settle();
          expect(onEnd.mock.calls).toEqual([[expect.any(framer.WriterClosedError)]]);
        });

        test("should hear once of an end that a commit also throws", async () => {
          const { writer, stream } = await openEndable();
          const onEnd = vi.fn();
          writer.onEnd(onEnd);
          const failed = expect(writer.commit()).rejects.toThrow(ValidationError);
          await settle();
          stream.reply({
            command: framer.WriterCommand.Commit,
            err: errors.encode(new ValidationError("invalid frame")),
          });
          await failed;
          expect(onEnd.mock.calls).toEqual([[expect.any(ValidationError)]]);
          await expect(writer.commit()).rejects.toThrow(ValidationError);
        });

        test("should hear of the end when another handler throws", async () => {
          const { writer, stream } = await openEndable();
          const logged = vi.spyOn(console, "error").mockImplementation(() => {});
          const thrown = new Error("handler failed");
          const onEnd = vi.fn();
          writer.onEnd(() => {
            throw thrown;
          });
          writer.onEnd(onEnd);
          stream.end(new EOF());
          await settle();
          expect(onEnd).toHaveBeenCalledTimes(1);
          expect(logged).toHaveBeenCalledWith(thrown);
          logged.mockRestore();
        });

        test("should hear at once that the writer ended before", async () => {
          const { writer, stream } = await openEndable();
          stream.end(new ValidationError("invalid frame"));
          await settle();
          const onEnd = vi.fn();
          writer.onEnd(onEnd);
          expect(onEnd.mock.calls).toEqual([[expect.any(ValidationError)]]);
        });

        test("should hear nothing when the caller closes the writer", async () => {
          const { writer } = await openEndable();
          const onEnd = vi.fn();
          writer.onEnd(onEnd);
          await writer.close();
          writer.onEnd(onEnd);
          expect(onEnd).not.toHaveBeenCalled();
        });

        test("should hear nothing once it stops listening", async () => {
          const { writer, stream } = await openEndable();
          const onEnd = vi.fn();
          writer.onEnd(onEnd)();
          stream.end(new EOF());
          await settle();
          expect(onEnd).not.toHaveBeenCalled();
        });
      });

      describe("onLate", () => {
        const late = {
          clock: 1,
          keys: [2, 3],
          samples: 1,
          stamp: TimeStamp.seconds(1),
          last: TimeStamp.seconds(3),
          outcome: framer.LateOutcome.FutureStored,
        };
        const lateReply = { command: framer.WriterCommand.Write, late: [late] };

        test("should hear of late samples with no call after them", async () => {
          const { writer, stream } = await openEndable();
          const onLate = vi.fn();
          writer.onLate(onLate);
          stream.reply(lateReply);
          await settle();
          expect(onLate.mock.calls).toEqual([[[late]]]);
          await writer.close();
        });

        test("should keep the writer open after late samples", async () => {
          const { writer, stream } = await openEndable();
          const onEnd = vi.fn();
          writer.onEnd(onEnd);
          stream.reply(lateReply);
          await settle();
          await Promise.all([write(writer), write(writer)]);
          const commit = writer.commitResult();
          await settle();
          stream.reply(lateReply);
          stream.reply({ command: framer.WriterCommand.Commit });
          await expect(commit).resolves.toMatchObject({ authorized: true });
          expect(onEnd).not.toHaveBeenCalled();
          await writer.close();
        });

        test("should take an outcome that it does not know", async () => {
          const { writer, stream } = await openEndable();
          const onLate = vi.fn();
          writer.onLate(onLate);
          stream.reply({ ...lateReply, late: [{ ...late, outcome: 99 }] });
          await settle();
          expect(onLate.mock.calls).toEqual([[[{ ...late, outcome: 99 }]]]);
          await write(writer);
          await writer.close();
        });

        test("should hear nothing of a write with no late samples", async () => {
          const { writer, stream } = await openEndable();
          const onLate = vi.fn();
          writer.onLate(onLate);
          stream.reply({ command: framer.WriterCommand.Write });
          await settle();
          expect(onLate).not.toHaveBeenCalled();
          await writer.close();
        });

        test("should hear nothing once it stops listening", async () => {
          const { writer, stream } = await openEndable();
          const onLate = vi.fn();
          writer.onLate(onLate)();
          stream.reply(lateReply);
          await settle();
          expect(onLate).not.toHaveBeenCalled();
          await writer.close();
        });
      });
    });

    describe("setAuthority after the Core closes the writer with an error", () => {
      const time = new channel.Channel({
        key: 1,
        name: "time",
        dataType: DataType.TIMESTAMP,
        isIndex: true,
      });

      test("should throw the error the Core closed the writer with", async () => {
        const stream = new MockWriterStream();
        const transport = { withCodec: () => transport, stream: async () => stream };
        const writer = await framer.Writer._open(
          async () => [time.payload],
          transport as unknown as WebSocketClient,
          { channels: [time.key] },
        );
        stream.socketClosed = true;
        stream.end(new ValidationError("invalid frame"));
        await expect(writer.setAuthority(10)).rejects.toThrow(ValidationError);
        await expect(writer.close()).rejects.toThrow(ValidationError);
      });
    });

    test.each([
      ["setAuthority", () => 100],
      // Covering the index is the server's job: a data sample cannot be written
      // without its timestamp.
      ["setAuthority naming only the data channel", (_, d) => ({ [d.key]: 100 })],
      [
        "setAuthority naming only the data channel by name",
        (_, d) => ({ [d.name]: 100 }),
      ],
      ["setAuthority with name keys", (i, d) => ({ [i.name]: 100, [d.name]: 100 })],
    ] satisfies [
      string,
      (
        index: channel.Channel,
        data: channel.Channel,
      ) => Parameters<framer.Writer["setAuthority"]>[0],
    ][])("%s", async (_, authority) => {
      const channels = await newIndexedPair(client);
      const start = TimeStamp.seconds(5);
      const w1 = await client.openWriter({ start, channels, authorities: 10 });
      const w2 = await client.openWriter({ start, channels, authorities: 20 });
      const [index, data] = channels;
      const write = async () =>
        await w1.write({
          [index.key]: secondsLinspace(5, 10),
          [data.key]: randomSeries(10, data.dataType),
        });
      await write();
      let f = await index.read(TimeRange.MAX);
      expect(f.length).toEqual(0);
      await w1.setAuthority(authority(index, data));
      await write();
      await w1.close();
      await w2.close();
      f = await index.read(TimeRange.MAX);
      expect(f.length).toEqual(10);
    });
  });

  describe("Variable Channels", () => {
    test("write and read string data", async () => {
      const [index, data] = await newIndexedPair(client, DataType.STRING);
      await writeAndCommit([index, data], {
        [index.key]: secondsLinspace(1, 3),
        [data.key]: new Series({
          data: ["hello", "world", "foo"],
          dataType: DataType.STRING,
        }),
      });
      const f = await data.read(TimeRange.MAX);
      expect(f.toStrings()).toEqual(["hello", "world", "foo"]);
    });

    test("write and read JSON data", async () => {
      const [index, data] = await newIndexedPair(client, DataType.JSON);
      await writeAndCommit([index, data], {
        [index.key]: secondsLinspace(1, 2),
        [data.key]: new Series({
          data: [{ key: "value" }, { num: 42 }],
          dataType: DataType.JSON,
        }),
      });
      const f = await data.read(TimeRange.MAX);
      expect(f.length).toEqual(2);
    });

    test("write back bytes samples read from a frame", async () => {
      const [index, data] = await newIndexedPair(client, DataType.BYTES);
      const samples = [
        new Uint8Array([0xff, 0x00, 0xfe]),
        new Uint8Array([1, 2, 3, 4, 5]),
      ];
      await writeAndCommit([index, data], {
        [index.key]: secondsLinspace(1, 2),
        [data.key]: samples,
      });
      const first = await client.read(TimeRange.MAX, [index.key, data.key]);
      expect([...first.get(data.key)]).toEqual(samples);

      const [index2, data2] = await newIndexedPair(client, DataType.BYTES);
      const at = first.at(0, true);
      const latest = first.latest();
      const writer = await client.openWriter({
        start: TimeStamp.seconds(1),
        channels: [index2.key, data2.key],
      });
      try {
        await writer.write({ [index2.key]: at[index.key], [data2.key]: at[data.key] });
        await writer.write([index2.key, data2.key], [
          latest[index.key],
          latest[data.key],
        ] as CrudeSeries[]);
        await writer.commit();
      } finally {
        await writer.close();
      }
      expect([...(await data2.read(TimeRange.MAX))]).toEqual(samples);
    });

    test("write and read JSON data with its keys unchanged", async () => {
      const [index, data] = await newIndexedPair(client, DataType.JSON);
      const samples = [{ sensor_id: 1 }, { sensorId: 2, Unit: "psi" }];
      await writeAndCommit([index, data], {
        [index.key]: secondsLinspace(1, 2),
        [data.key]: new Series({ data: samples, dataType: DataType.JSON }),
      });
      const f = await data.read(TimeRange.MAX);
      expect(Array.from(f as Iterable<unknown>)).toEqual(samples);
    });

    test("write mixed fixed and variable channels", async () => {
      const [index, floatCh] = await newIndexedPair(client, DataType.FLOAT64);
      const strCh = await client.channels.create({
        name: id.create(),
        index: index.key,
        dataType: DataType.STRING,
        leaseholder: 1,
      });
      await writeAndCommit([index, floatCh, strCh], {
        [index.key]: secondsLinspace(1, 3),
        [floatCh.key]: new Float64Array([1.1, 2.2, 3.3]),
        [strCh.key]: new Series({
          data: ["a", "b", "c"],
          dataType: DataType.STRING,
        }),
      });
      const floatData = await floatCh.read(TimeRange.MAX);
      expect(floatData.length).toEqual(3);
      const strData = await strCh.read(TimeRange.MAX);
      expect(strData.toStrings()).toEqual(["a", "b", "c"]);
    });

    test("write strings with embedded newlines", async () => {
      const [index, data] = await newIndexedPair(client, DataType.STRING);
      await writeAndCommit([index, data], {
        [index.key]: secondsLinspace(1, 2),
        [data.key]: new Series({
          data: ["line1\nline2", "no newline"],
          dataType: DataType.STRING,
        }),
      });
      const f = await data.read(TimeRange.MAX);
      expect(f.toStrings()).toEqual(["line1\nline2", "no newline"]);
    });
  });
});

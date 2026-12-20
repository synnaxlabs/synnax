// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { EOF, type WebSocketClient } from "@synnaxlabs/freighter";
import {
  type CrudeSeries,
  DataType,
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

    test("auto-index generates server-side timestamps for data-only writes", async () => {
      const [index, data] = await newIndexedPair(client);
      const before = TimeStamp.now();
      const writer = await client.openWriter({
        start: before,
        channels: [data.key],
        autoIndex: true,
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

    test("auto-index mixes user-provided and generated timestamps in one writer", async () => {
      const [index, data] = await newIndexedPair(client);
      const userStamps = secondsLinspace(200, 2);
      const beforeAuto = TimeStamp.now();
      const writer = await client.openWriter({
        start: TimeStamp.seconds(200),
        channels: [index.key, data.key],
        autoIndex: true,
      });
      try {
        await writer.write({
          [index.key]: userStamps,
          [data.key]: randomSeries(2, data.dataType),
        });
        await writer.write(data.key, randomSeries(3, data.dataType));
        await writer.commit();
      } finally {
        await writer.close();
      }
      const userF = await client.read(
        new TimeRange(TimeStamp.seconds(200), TimeStamp.seconds(202)),
        index.key,
      );
      expect(userF.data).toEqual(new BigInt64Array(userStamps.map((v) => v.valueOf())));
      const autoF = await client.read(
        new TimeRange(beforeAuto, TimeStamp.now().add(TimeSpan.seconds(1))),
        index.key,
      );
      expect(autoF.length).toEqual(3);
    });

    test("auto-index leaves user-provided index data untouched", async () => {
      const [index, data] = await newIndexedPair(client);
      const writer = await client.openWriter({
        start: TimeStamp.seconds(200),
        channels: [index.key, data.key],
        autoIndex: true,
      });
      try {
        await writer.write({
          [index.key]: secondsLinspace(200, 3),
          [data.key]: randomSeries(3, data.dataType),
        });
        await writer.commit();
      } finally {
        await writer.close();
      }
      const f = await client.read(
        new TimeRange(TimeStamp.seconds(200), TimeStamp.seconds(203)),
        index.key,
      );
      expect(f.data).toEqual(
        new BigInt64Array(secondsLinspace(200, 3).map((v) => v.valueOf())),
      );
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

    describe("after the stream ends", () => {
      const time = new channel.Channel({
        key: 1,
        name: "time",
        dataType: DataType.TIMESTAMP,
        isIndex: true,
      });
      // A transport whose stream the spec can end as the Core would.
      const openEndable = async () => {
        const state = {
          ended: false,
          queued: false,
          sendClosed: false,
          socketClosed: false,
          error: new EOF() as Error,
        };
        const stream = {
          send: () => {
            if (state.socketClosed) throw new EOF();
          },
          closeSend: () => {
            state.sendClosed = true;
          },
          received: () => state.queued,
          receive: async () => {
            if (state.ended || state.queued || state.sendClosed) throw state.error;
            return {
              command: framer.WriterCommand.Open,
              end: TimeStamp.ZERO,
              authorized: true,
            };
          },
        };
        const transport = { withCodec: () => transport, stream: async () => stream };
        const writer = await framer.Writer._open(
          async () => [time.payload],
          transport as unknown as WebSocketClient,
          { channels: [time.key] },
        );
        return { writer, state };
      };

      test("should throw EOF when the Core ends the stream during a commit", async () => {
        const { writer, state } = await openEndable();
        state.ended = true;
        await expect(writer.commitResult()).rejects.toThrow(EOF);
      });

      test("should throw WriterClosedError when the Core ended the stream before", async () => {
        const { writer, state } = await openEndable();
        state.queued = true;
        await expect(writer.commitResult()).rejects.toThrow(framer.WriterClosedError);
      });

      test("should throw WriterClosedError when the writer was closed", async () => {
        const { writer } = await openEndable();
        await writer.close();
        await expect(writer.commitResult()).rejects.toThrow(framer.WriterClosedError);
      });

      test("should throw WriterClosedError from the first write after the Core ended the stream", async () => {
        const { writer, state } = await openEndable();
        state.queued = true;
        await expect(writer.write(time.key, TimeStamp.seconds(1))).rejects.toThrow(
          framer.WriterClosedError,
        );
        await writer.close();
      });

      test("should throw WriterClosedError from a write whose send finds the socket closed", async () => {
        const { writer, state } = await openEndable();
        state.socketClosed = true;
        await expect(writer.write(time.key, TimeStamp.seconds(1))).rejects.toThrow(
          framer.WriterClosedError,
        );
        await writer.close();
      });

      test("should throw the Core's error from a write whose send finds the socket closed", async () => {
        const { writer, state } = await openEndable();
        state.socketClosed = true;
        state.error = new ValidationError("invalid frame");
        await expect(writer.write(time.key, TimeStamp.seconds(1))).rejects.toThrow(
          ValidationError,
        );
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
        const state = { opened: false };
        const stream = {
          send: () => {
            if (state.opened) throw new EOF();
          },
          closeSend: () => {},
          received: () => false,
          receive: async () => {
            if (state.opened) throw new ValidationError("invalid frame");
            state.opened = true;
            return {
              command: framer.WriterCommand.Open,
              end: TimeStamp.ZERO,
              authorized: true,
            };
          },
        };
        const transport = { withCodec: () => transport, stream: async () => stream };
        const writer = await framer.Writer._open(
          async () => [time.payload],
          transport as unknown as WebSocketClient,
          { channels: [time.key] },
        );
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

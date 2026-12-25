// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { AddressInfo } from "node:net";

import { EOF, StreamClosed, Unreachable, WebSocketClient } from "@synnaxlabs/freighter";
import {
  array,
  binary,
  DataType,
  disposable,
  errors,
  id,
  Series,
  sleep,
  TimeRange,
  TimeSpan,
  TimeStamp,
  url,
} from "@synnaxlabs/x";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  it,
  onTestFinished,
  test,
  vi,
} from "vitest";
import { type WebSocket, WebSocketServer } from "ws";
import * as z from "zod";

import { channel } from "@/channel";
import { framer } from "@/framer";
import {
  AccessDeniedError,
  AuthError,
  ExpiredTokenError,
  MissingLicenseError,
  SessionEndedError,
} from "@/index";
import {
  countRequests,
  createProxiedTestClient,
  createTestClient,
  FAST_RETRY,
  newCalculatedChannel,
  newStoredChannel,
  newVirtualBoolChannel,
  newVirtualChannel,
  RECONCILE_RETRY,
  secondsLinspace,
} from "@/testutil";

const quiet = (): void => {};

const client = createTestClient();

const write = async (ch: channel.Channel, values: number[]): Promise<void> => {
  await using writer = await client.openWriter({
    start: TimeStamp.now(),
    channels: ch.key,
  });
  await writer.write(ch.key, new Float64Array(values));
};

describe("Streamer", () => {
  it("should stream a list that mixes objects, names, and keys", async () => {
    const a = await newVirtualChannel(client);
    const b = await newVirtualChannel(client);
    const c = await newVirtualChannel(client);
    await using streamer = await client.openStreamer([a, b.name]);
    expect(streamer.keys).toEqual([a.key, b.key]);
    const frame = streamer.read();
    await streamer.update([c, a.key, b.name], { waitForAck: true });
    expect(streamer.keys).toEqual([c.key, a.key, b.key]);
    await write(c, [1, 2]);
    expect(Array.from((await frame).get(c.key))).toEqual([1, 2]);
  });

  it("should stream the samples of a timeOf writer with their time", async () => {
    const source = await newStoredChannel(client);
    const data = await newStoredChannel(client);
    const start = TimeStamp.now();
    const time = [0, 1, 2].map((i) => start.add(TimeSpan.milliseconds(i)));
    await client.write(start, { time, [source.key]: [0, 0, 0] });
    await using writer = await client.openWriter({
      start,
      channels: data.key,
      timeOf: source.key,
    });
    await using streamer = await client.openStreamer(data.key);
    await writer.write({ time, [data.key]: [1, 2, 3] });
    const frame = await streamer.read();
    expect(Array.from(frame.get(data.key))).toEqual([1, 2, 3]);
    expect(Array.from(frame.time(data.key))).toEqual(time.map((t) => t.valueOf()));
  });

  describe("standard", () => {
    test("happy path", async () => {
      const ch = await newVirtualChannel(client);
      const streamer = await client.openStreamer(ch.key);
      const writer = await client.openWriter({
        start: TimeStamp.now(),
        channels: ch.key,
      });
      try {
        await writer.write(ch.key, new Float64Array([1, 2, 3]));
      } finally {
        await writer.close();
      }
      const d = await streamer.read();
      expect(Array.from(d.get(ch.key))).toEqual([1, 2, 3]);
    });

    /**
     * @returns the first frame that a streamer opened on lookups reads after one write
     * to a and b.
     */
    const streamMixed = async (
      lookups: channel.Lookup[],
      a: channel.Channel,
      b: channel.Channel,
    ): Promise<framer.Frame> => {
      await using streamer = await client.openStreamer(lookups);
      await using writer = await client.openWriter({
        start: TimeStamp.now(),
        channels: [a.key, b.key],
      });
      await writer.write({ [a.key]: [1], [b.key]: [2] });
      return await streamer.read();
    };

    const createInFolder = async (): Promise<{ ch: channel.Channel; path: string }> => {
      const folder = await client.groups.create({
        name: id.create(),
        scope: "channel",
      });
      const ch = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT64,
        virtual: true,
        group: folder.key,
      });
      return { ch, path: `${folder.name}.${ch.name}` };
    };

    test("should key each column by key when the first lookup is a key", async () => {
      const a = await newVirtualChannel(client);
      const { ch: b, path } = await createInFolder();
      const fr = await streamMixed([a.key, path], a, b);
      expect(Array.from(fr.get(a.key))).toEqual([1]);
      expect(Array.from(fr.get(b.key))).toEqual([2]);
    });

    test("should label each column by text when the first lookup is a path, and a key lookup by its channel's path", async () => {
      const a = await newVirtualChannel(client);
      const { ch: b, path } = await createInFolder();
      const fr = await streamMixed([a.name, b.key], a, b);
      expect(Array.from(fr.get(a.name))).toEqual([1]);
      expect(Array.from(fr.get(path))).toEqual([2]);
    });

    test(
      "should open on cached keys with no channel retrieve",
      { retry: RECONCILE_RETRY },
      async () => {
        const ch = await newVirtualChannel(client);
        const local = createTestClient();
        await local.channels.retrieve([ch.key]);
        const count = await countRequests(local);
        await using _ = await local.openStreamer([ch.key]);
        expect(count.to("/channel/retrieve")).toHaveLength(0);
      },
    );

    describe("dispose", () => {
      test("should close the streamer once at the end of a using block", async () => {
        const ch = await newVirtualChannel(client);
        const streamer = await client.openStreamer(ch.key);
        const close = vi.spyOn(streamer, "close");
        {
          using _ = streamer;
        }
        expect(close).toHaveBeenCalledTimes(1);
        await expect(streamer.read()).rejects.toThrow(EOF);
      });

      test("should close the streamer once at the end of an await using block", async () => {
        const ch = await newVirtualChannel(client);
        const streamer = await client.openStreamer(ch.key);
        const close = vi.spyOn(streamer, "close");
        {
          await using _ = streamer;
        }
        expect(close).toHaveBeenCalledTimes(1);
      });

      test("should dispose a streamer that was closed explicitly", async () => {
        const ch = await newVirtualChannel(client);
        const streamer = await client.openStreamer(ch.key);
        const close = vi.spyOn(streamer, "close");
        {
          await using s = streamer;
          s.close();
        }
        expect(close).toHaveBeenCalledTimes(2);
      });
    });

    test("bool stream round-trip", async () => {
      const ch = await newVirtualBoolChannel(client);
      const streamer = await client.openStreamer(ch.key);
      const writer = await client.openWriter({
        start: TimeStamp.now(),
        channels: ch.key,
      });
      const samples = [true, false, true, true, false, false, false, true, true];
      try {
        await writer.write(
          ch.key,
          new Series({ data: samples, dataType: DataType.BOOLEAN }),
        );
      } finally {
        await writer.close();
      }
      const d = await streamer.read();
      expect(Array.from(d.get(ch.key))).toEqual(samples);
    });
    test("should stamp each sample of a virtual series 1ns apart with the Core's clock", async () => {
      const ch = await newVirtualChannel(client);
      const streamer = await client.openStreamer(ch.key);
      const writer = await client.openWriter({
        start: TimeStamp.now(),
        channels: ch.key,
      });
      // The Core stamps with its own clock, which can drift from the client's.
      const skew = TimeSpan.seconds(1);
      const before = TimeStamp.now().sub(skew);
      try {
        const fr = new framer.Frame(
          [ch.key],
          [
            new Series({
              data: new Float64Array([1, 2, 3]),
              dataType: DataType.FLOAT64,
              timeRange: new TimeStamp(1000000000n).spanRange(TimeSpan.seconds(5)),
            }),
          ],
        );
        await writer.write(fr);
      } finally {
        await writer.close();
      }
      const d = await streamer.read();
      const series = d.series[0];
      expect(series.timeRange.span.valueOf()).toEqual(3n);
      expect(series.timeRange.start.afterEq(before)).toBe(true);
      const after = TimeStamp.now().add(skew);
      expect(series.timeRange.start.beforeEq(after)).toBe(true);
    });
    test("should deliver series stamped with the time range of its samples", async () => {
      const data = await newStoredChannel(client);
      const streamer = await client.openStreamer(data.key);
      const writer = await client.openWriter({
        start: TimeStamp.seconds(1),
        channels: data,
      });
      try {
        await writer.write({
          time: secondsLinspace(1, 3),
          [data.key]: new Float64Array([1, 2, 3]),
        });
      } finally {
        await writer.close();
      }
      const fr = await streamer.read();
      const expected = TimeStamp.seconds(1).range(
        TimeStamp.seconds(3).add(TimeSpan.nanoseconds(1)),
      );
      expect(fr.time(data.key).series[0].timeRange?.equals(expected)).toBe(true);
      expect(fr.get(data.key).series[0].timeRange?.equals(expected)).toBe(true);
      streamer.close();
    });

    test("open with config", async () => {
      const ch = await newVirtualChannel(client);
      await expect(client.openStreamer({ channels: ch.key })).resolves.not.toThrow();
    });
    it("should not throw an error when the streamer is opened with zero channels", async () => {
      await expect(
        (async () => {
          const s = await client.openStreamer([]);
          s.close();
        })(),
      ).resolves.not.toThrow();
    });
    it("should throw an error when the streamer is opened with a channel that does not exist", async () => {
      await expect(client.openStreamer([5678])).rejects.toThrow("not found");
    });
    describe("update acks", () => {
      it("should deliver a write issued right after an acked update", async () => {
        const ch = await newVirtualChannel(client);
        await using streamer = await client.openStreamer([]);
        const frame = streamer.read();
        await streamer.update(ch.key, { waitForAck: true });
        const writer = await client.openWriter({
          start: TimeStamp.now(),
          channels: ch.key,
        });
        try {
          await writer.write(ch.key, new Float64Array([1, 2, 3]));
        } finally {
          await writer.close();
        }
        expect(Array.from((await frame).get(ch.key))).toEqual([1, 2, 3]);
      });

      it("should ack an update that leaves the channels unchanged", async () => {
        const ch = await newVirtualChannel(client);
        const streamer = await client.openStreamer(ch.key);
        const pending = streamer.read().catch((e: unknown) => e);
        try {
          await streamer.update(ch.key, { waitForAck: true });
          expect(streamer.keys).toEqual([ch.key]);
        } finally {
          streamer.close();
        }
        expect(EOF.matches(await pending)).toBe(true);
      });

      it("should stream samples written after an unchanged acked update", async () => {
        const ch = await newVirtualChannel(client);
        await using streamer = await client.openStreamer(ch.key);
        const frame = streamer.read();
        await streamer.update(ch.key, { waitForAck: true });
        await write(ch, [1, 2, 3]);
        expect(Array.from((await frame).get(ch.key))).toEqual([1, 2, 3]);
      });

      it("should stream samples after an update to no channels and back", async () => {
        const ch = await newVirtualChannel(client);
        await using streamer = await client.openStreamer(ch.key);
        await streamer.update([]);
        const frame = streamer.read();
        await streamer.update(ch.key, { waitForAck: true });
        await write(ch, [1, 2, 3]);
        expect(Array.from((await frame).get(ch.key))).toEqual([1, 2, 3]);
      });

      it("should resolve several acked updates that wait at once", async () => {
        const ch = await newVirtualChannel(client);
        await using streamer = await client.openStreamer(ch.key);
        const updates = [
          streamer.update(ch.key, { waitForAck: true }),
          streamer.update(ch.key, { waitForAck: true }),
        ];
        const pending = streamer.read().catch((e: unknown) => e);
        await Promise.all(updates);
        streamer.close();
        expect(EOF.matches(await pending)).toBe(true);
      });

      it("should reject a pending acked update when the streamer closes", async () => {
        const ch = await newVirtualChannel(client);
        const streamer = await client.openStreamer([]);
        const update = streamer
          .update(ch.key, { waitForAck: true })
          .catch((e: unknown) => e);
        await expect.poll(() => streamer.keys).toEqual([ch.key]);
        streamer.close();
        expect(EOF.matches(await update)).toBe(true);
      });

      it("should end a read with EOF when an ack arrives after the streamer closes", async () => {
        const ch = await newVirtualChannel(client);
        const streamer = await client.openStreamer([]);
        const pending = streamer.read().catch((e: unknown) => e);
        const first = streamer.update(ch.key, { waitForAck: true });
        const second = streamer
          .update(ch.key, { waitForAck: true })
          .catch((e: unknown) => e);
        await first;
        // The Core applied the second update before the close reached it, so its ack
        // arrives after the close.
        streamer.close();
        await second;
        expect(EOF.matches(await pending)).toBe(true);
      });
    });
    describe("excludeGroups", () => {
      test("should filter out frames from a writer whose group matches", async () => {
        const ch = await newVirtualChannel(client);
        const streamer = await client.openStreamer({
          channels: ch.key,
          excludeGroups: [42],
        });
        const writer = await client.openWriter({
          start: TimeStamp.now(),
          channels: ch.key,
          controlSubject: { name: "grouped", group: 42 },
        });
        try {
          await writer.write(ch.key, new Float64Array([1, 2, 3]));
          const result = await Promise.race([
            streamer.read().then((f) => f),
            sleep.sleep(TimeSpan.milliseconds(500)).then(() => null),
          ]);
          expect(result).toBeNull();
        } finally {
          await writer.close();
          streamer.close();
        }
      });

      test("should deliver frames from a writer whose group does not match", async () => {
        const ch = await newVirtualChannel(client);
        const streamer = await client.openStreamer({
          channels: ch.key,
          excludeGroups: [99],
        });
        const writer = await client.openWriter({
          start: TimeStamp.now(),
          channels: ch.key,
          controlSubject: { name: "grouped", group: 42 },
        });
        try {
          await writer.write(ch.key, new Float64Array([1, 2, 3]));
          const d = await streamer.read();
          expect(Array.from(d.get(ch.key))).toEqual([1, 2, 3]);
        } finally {
          await writer.close();
          streamer.close();
        }
      });

      test("should deliver frames from a writer with group 0 even if 0 is excluded", async () => {
        const ch = await newVirtualChannel(client);
        const streamer = await client.openStreamer({
          channels: ch.key,
          excludeGroups: [0],
        });
        const writer = await client.openWriter({
          start: TimeStamp.now(),
          channels: ch.key,
        });
        try {
          await writer.write(ch.key, new Float64Array([1, 2, 3]));
          const d = await streamer.read();
          expect(Array.from(d.get(ch.key))).toEqual([1, 2, 3]);
        } finally {
          await writer.close();
          streamer.close();
        }
      });
    });

    describe("downsampling", () => {
      // The wire field is unsigned, so a factor the schema lets through would be
      // reinterpreted by the Core instead of rejected.
      test.each([-1, 1.5, 2 ** 32])("rejects a factor of %s", (factor) => {
        expect(() =>
          framer.streamerConfigZ.parse({ channels: [], downsampleFactor: factor }),
        ).toThrow();
      });
      test("downsample factor of 1", async () => {
        const ch = await newVirtualChannel(client);
        const streamer = await client.openStreamer({
          channels: ch.key,
          downsampleFactor: 1,
        });
        const writer = await client.openWriter({
          start: TimeStamp.now(),
          channels: ch.key,
        });
        try {
          await writer.write(ch.key, new Float64Array([1, 2, 3, 4, 5]));
        } finally {
          await writer.close();
        }
        const d = await streamer.read();
        expect(Array.from(d.get(ch.key))).toEqual([1, 2, 3, 4, 5]);
      });
      test("downsample factor of 2", async () => {
        const ch = await newVirtualChannel(client);
        const streamer = await client.openStreamer({
          channels: ch.key,
          downsampleFactor: 2,
        });
        const writer = await client.openWriter({
          start: TimeStamp.now(),
          channels: ch.key,
        });
        try {
          await writer.write(ch.key, new Float64Array([1, 2, 3, 4, 5, 6, 7, 8, 9, 10]));
        } finally {
          await writer.close();
        }
        const d = await streamer.read();
        expect(Array.from(d.get(ch.key))).toEqual([1, 3, 5, 7, 9]);
      });
      test("downsample factor of 10", async () => {
        const ch = await newVirtualChannel(client);
        const streamer = await client.openStreamer({
          channels: ch.key,
          downsampleFactor: 10,
        });
        const writer = await client.openWriter({
          start: TimeStamp.now(),
          channels: ch.key,
        });
        try {
          await writer.write(ch.key, new Float64Array([1, 2, 3, 4, 5, 6, 7, 8, 9, 10]));
        } finally {
          await writer.close();
        }
        const d = await streamer.read();
        expect(Array.from(d.get(ch.key))).toEqual([1]);
      });
    });

    describe("throttling", () => {
      test("throttle at 60Hz", async () => {
        const ch = await newVirtualChannel(client);
        const streamer = await client.openStreamer({
          channels: ch.key,
          throttleRate: 60,
        });
        const writer = await client.openWriter({
          start: TimeStamp.now(),
          channels: ch.key,
        });
        try {
          const start = TimeStamp.now();
          for (let i = 0; i < 10; i++) {
            await writer.write(ch.key, new Float64Array([i]));
            await sleep.sleep(TimeSpan.milliseconds(5));
          }

          const frame = await streamer.read();
          expect(frame.get(ch.key).length).toBeGreaterThan(0);
          // Should take at least the throttle period
          expect(TimeStamp.since(start).milliseconds).toBeGreaterThanOrEqual(16); // ~1/60Hz
        } finally {
          await writer.close();
          streamer.close();
        }
      });

      test("no throttling with rate of 0", async () => {
        const ch = await newVirtualChannel(client);
        const streamer = await client.openStreamer({
          channels: ch.key,
          throttleRate: 0,
        });
        const writer = await client.openWriter({
          start: TimeStamp.now(),
          channels: ch.key,
        });
        try {
          await writer.write(ch.key, new Float64Array([1, 2, 3]));
          const d = await streamer.read();
          expect(Array.from(d.get(ch.key))).toEqual([1, 2, 3]);
        } finally {
          await writer.close();
          streamer.close();
        }
      });

      test("combine throttling and downsampling", async () => {
        const ch = await newVirtualChannel(client);
        const streamer = await client.openStreamer({
          channels: ch.key,
          downsampleFactor: 2,
          throttleRate: 10,
        });
        const writer = await client.openWriter({
          start: TimeStamp.now(),
          channels: ch.key,
        });
        try {
          await writer.write(ch.key, new Float64Array([1, 2, 3, 4, 5, 6]));
          const d = await streamer.read();
          expect(Array.from(d.get(ch.key))).toEqual([1, 3, 5]);
        } finally {
          await writer.close();
          streamer.close();
        }
      });
    });

    describe("calculations", () => {
      test("basic calculated channel streaming", async () => {
        const [channelA, channelB] = await Promise.all([
          newStoredChannel(client),
          newStoredChannel(client),
        ]);

        const calcChannel = await newCalculatedChannel(
          client,
          `return ${channelA.name} + ${channelB.name}`,
        );

        const streamer = await client.openStreamer(calcChannel.key);
        await sleep.sleep(TimeSpan.milliseconds(10));

        const startTime = TimeStamp.now();
        const writer = await client.openWriter({
          start: startTime,
          channels: [channelA.key, channelB.key],
        });

        try {
          // Write test values - each source gets 2.5 so sum should be 5.0
          await writer.write({
            time: [startTime],
            [channelA.key]: new Float64Array([2.5]),
            [channelB.key]: new Float64Array([2.5]),
          });

          const frame = await streamer.read();

          const calcData = Array.from(frame.get(calcChannel.key));
          expect(calcData).toEqual([5.0]);
        } finally {
          await writer.close();
          streamer.close();
        }
      });

      it.each([0, 60])(
        "should stream each stamp once beside a calculation at a throttle of %i",
        async (rate) => {
          const data = await newStoredChannel(client);
          const calc = await newCalculatedChannel(client, `return ${data.name} * 2`);
          const nested = await newCalculatedChannel(client, `return ${calc.name} + 1`);
          const streamer = await client.openStreamer({
            channels: [data.key, calc.key, nested.key],
            throttleRate: rate,
          });
          const start = TimeStamp.now();
          const writer = await client.openWriter({ start, channels: data.key });
          const COUNT = 50;
          const stampOf = (sample: number): bigint =>
            start.add(TimeSpan.seconds(sample)).valueOf();
          const stamps: bigint[] = [];
          let last = -1;
          try {
            for (let i = 0; i < COUNT; i++) {
              await writer.write({
                time: [start.add(TimeSpan.seconds(i))],
                [data.key]: new Float64Array([i]),
              });
              await sleep.sleep(TimeSpan.milliseconds(2));
            }
            while (last < COUNT - 1) {
              const frame = await streamer.read();
              if (frame.get(data.key).length > 0)
                stamps.push(...(Array.from(frame.time(data.key)) as bigint[]));
              for (const [key, sampleOf] of [
                [calc.key, (v: number) => v / 2],
                [nested.key, (v: number) => (v - 1) / 2],
              ] as const) {
                const values = Array.from(frame.get(key)).map(Number);
                if (values.length === 0) continue;
                expect(Array.from(frame.time(key))).toEqual(
                  values.map((v) => stampOf(sampleOf(v))),
                );
                if (key === nested.key) last = sampleOf(values[values.length - 1]);
              }
            }
            expect(stamps).toEqual(Array.from({ length: COUNT }, (_, i) => stampOf(i)));
          } finally {
            await writer.close();
            streamer.close();
          }
        },
      );

      it("should stream each sample of a timestamp channel once beside a calculation of it", async () => {
        const times = await newStoredChannel(client, DataType.TIMESTAMP);
        const calc = await newCalculatedChannel(client, `return ${times.name}`);
        const streamer = await client.openStreamer([times.key, calc.key]);
        const start = TimeStamp.now();
        const writer = await client.openWriter({ start, channels: times.key });
        const sent = Array.from({ length: 20 }, (_, i) =>
          start.add(TimeSpan.seconds(i)).valueOf(),
        );
        const received: bigint[] = [];
        const calculated: bigint[] = [];
        try {
          for (const stamp of sent) {
            await writer.write({ time: [stamp], [times.key]: [stamp] });
            await sleep.sleep(TimeSpan.milliseconds(2));
          }
          while (calculated.at(-1) !== sent.at(-1)) {
            const frame = await streamer.read();
            received.push(...(Array.from(frame.get(times.key)) as bigint[]));
            calculated.push(...(Array.from(frame.get(calc.key)) as bigint[]));
          }
          expect(received).toEqual(sent);
          expect(calculated).toEqual(sent);
        } finally {
          await writer.close();
          streamer.close();
        }
      });

      test("calculated channel with constant", async () => {
        const baseChannel = await newStoredChannel(client);

        const calcChannel = await newCalculatedChannel(
          client,
          `return ${baseChannel.name} + 5`,
        );

        const streamer = await client.openStreamer(calcChannel.key);
        await sleep.sleep(TimeSpan.milliseconds(20));

        const startTime = TimeStamp.now();
        const writer = await client.openWriter({
          start: startTime,
          channels: [baseChannel.key],
        });

        try {
          const timestamps = [
            startTime,
            new TimeStamp(startTime.valueOf() + BigInt(1000000000)),
            new TimeStamp(startTime.valueOf() + BigInt(2000000000)),
          ];

          await writer.write({
            time: timestamps,
            [baseChannel.key]: new Float64Array([1, 2, 3]),
          });

          const frame = await streamer.read();
          const calcData = Array.from(frame.get(calcChannel.key));
          expect(calcData).toEqual([6, 7, 8]); // Original values + 5
        } finally {
          await writer.close();
          streamer.close();
        }
      });

      test("calculated channel with multiple operations", async () => {
        const [channelA, channelB] = await Promise.all([
          newStoredChannel(client),
          newStoredChannel(client),
        ]);

        const calcChannel = await newCalculatedChannel(
          client,
          `return (${channelA.name} * 2) + (${channelB.name} / 2)`,
        );

        const streamer = await client.openStreamer(calcChannel.key);
        await sleep.sleep(TimeSpan.milliseconds(5));

        const startTime = TimeStamp.now();
        const writer = await client.openWriter({
          start: startTime,
          channels: [channelA.key, channelB.key],
        });

        try {
          await writer.write({
            time: [startTime],
            [channelA.key]: new Float64Array([2.0]), // Will be multiplied by 2 = 4.0
            [channelB.key]: new Float64Array([4.0]), // Will be divided by 2 = 2.0
          });

          const frame = await streamer.read();
          const calcData = Array.from(frame.get(calcChannel.key));
          expect(calcData).toEqual([6.0]); // (2.0 * 2) + (4.0 / 2) = 4.0 + 2.0 = 6.0
        } finally {
          await writer.close();
          streamer.close();
        }
      });
    });
  });

  class MockStreamer implements framer.Streamer {
    declare [Symbol.dispose]: () => void;
    declare [Symbol.asyncDispose]: () => Promise<void>;
    static {
      disposable.implement(this);
    }

    keys: channel.Key[] = [];
    updateMock = vi.fn();
    readMock = vi.fn();
    closeMock = vi.fn();
    responses: [framer.Frame, Error | null][] = [];
    updateErrors: (Error | null)[] = [];

    update(channels: channel.Params): Promise<void> {
      if (this.updateErrors.length > 0) {
        const err = this.updateErrors.shift()!;
        if (err) throw err;
      }
      this.updateMock(channels);
      return Promise.resolve();
    }

    close(): void {
      this.closeMock();
    }

    async read(): Promise<framer.Frame> {
      this.readMock();
      if (this.responses.length === 0) throw new EOF();
      const [frame, err] = this.responses.shift()!;
      if (err) throw err;
      return frame;
    }

    async next(): Promise<IteratorResult<framer.Frame, any>> {
      try {
        const fr = await this.read();
        return { done: false, value: fr };
      } catch (err) {
        if (EOF.matches(err)) return { done: true, value: undefined };
        throw errors.fromUnknown(err);
      }
    }

    [Symbol.asyncIterator](): AsyncIterator<framer.Frame, any, undefined> {
      return this;
    }
  }

  // Pins silent-death detection on /frame/stream: the client's keep-alive fails a
  // silent read with Unreachable instead of hanging forever, which the hardened
  // streamer turns into a reconnect.
  describe("keep alive", () => {
    // The Core's minimum interval, so the specs pin the fastest detection a client can
    // get.
    const TIMEOUT = TimeSpan.seconds(3);
    const KEEP_ALIVE = { interval: TimeSpan.seconds(1), timeout: TIMEOUT };
    // A spy whose reached(n) resolves on its nth call. Only the spec timeout bounds the
    // wait, as a slow Core delays a reconnect but does not stop it.
    const createCounter = <Args extends unknown[]>(
      impl: (...args: Args) => void = () => {},
    ) => {
      let count = 0;
      const waiters: Array<{ n: number; resolve: () => void }> = [];
      const fn = vi.fn((...args: Args) => {
        impl(...args);
        count++;
        waiters.filter(({ n }) => count >= n).forEach(({ resolve }) => resolve());
      });
      const reached = async (n: number): Promise<void> => {
        if (count >= n) return;
        await new Promise<void>((resolve) => waiters.push({ n, resolve }));
      };
      return { fn, reached };
    };
    const createStalledClient = async () =>
      await createProxiedTestClient({ streamKeepAlive: KEEP_ALIVE, onRetry: quiet });

    it("should keep keep-alives out of the frames a streamer serves", async () => {
      const keptAlive = createTestClient({ streamKeepAlive: KEEP_ALIVE });
      const ch = await newVirtualChannel(client);
      await using streamer = await keptAlive.openStreamer(ch.key);
      // Let several keep-alives arrive before the frame.
      await sleep.sleep(KEEP_ALIVE.interval.mult(2.5));
      await write(ch, [1, 2, 3]);
      const frame = await streamer.read();
      expect(Array.from(frame.get(ch.key))).toEqual([1, 2, 3]);
    });

    it("should reject an interval below the Core's minimum", async () => {
      // The client's own change stream fails to open too, so it reports nothing.
      const fast = createTestClient({
        streamKeepAlive: { interval: TimeSpan.milliseconds(500) },
        cache: false,
        onInternalError: quiet,
      });
      const ch = await newVirtualChannel(client);
      await expect(fast.openStreamer(ch.key)).rejects.toThrow(
        "keep_alive: must be greater than or equal to 1s",
      );
    });

    it("should reject a silent read with Unreachable after the timeout", async () => {
      const { proxy, client: proxied } = await createStalledClient();
      const ch = await newVirtualChannel(client);
      const streamer = await proxied.openStreamer(ch.key);
      expect(proxy.blackholeStreams()).toBeGreaterThan(0);
      const started = performance.now();
      await expect(streamer.read()).rejects.toSatisfy(
        (exc) =>
          Unreachable.matches(exc) &&
          exc.message === `stream received no keep-alive for ${TIMEOUT.toString()}`,
      );
      // An instant rejection would mean the deadline armed wrong, not that silence was
      // detected.
      expect(performance.now() - started).toBeGreaterThanOrEqual(
        TIMEOUT.milliseconds - 50,
      );
      streamer.close();
    }, 30_000);

    it("should reject an acked update that follows a failed read", async () => {
      const { proxy, client: proxied } = await createStalledClient();
      const ch = await newVirtualChannel(client);
      const streamer = await proxied.openStreamer({ channels: [] });
      expect(proxy.blackholeStreams()).toBeGreaterThan(0);
      const err = await streamer.read().catch((e: unknown) => e);
      expect(Unreachable.matches(err)).toBe(true);
      await expect(streamer.update(ch.key, { waitForAck: true })).rejects.toBe(err);
      streamer.close();
    }, 30_000);

    it("should reconnect and resume streaming after a silent death", async () => {
      const { proxy, client: proxied } = await createStalledClient();
      const ch = await newVirtualChannel(client);
      const onDrop = createCounter<[Error]>();
      const onReopen = createCounter();
      const hardened = await framer.HardenedStreamer.open(
        async (cfg) => await proxied.openStreamer(cfg),
        { channels: ch.key },
        {
          breaker: FAST_RETRY,
          onReopen: onReopen.fn,
          onDrop: onDrop.fn,
          onRetry: quiet,
        },
      );
      // A spec that times out never leaves its body, so a using block would leave the
      // streamer retrying.
      onTestFinished(() => hardened.close());
      await write(ch, [1]);
      expect(Array.from((await hardened.read()).get(ch.key))).toEqual([1]);
      expect(proxy.blackholeStreams()).toBeGreaterThan(0);
      // The proxy still forwards new connections, so the deadline trip inside this
      // read reconnects and the read stays pending for the next frame.
      const pending = hardened.read();
      // Closing the streamer at the end rejects a read that never got its frame.
      pending.catch(() => {});
      await onDrop.reached(1);
      expect(Unreachable.matches(onDrop.fn.mock.calls[0][0])).toBe(true);
      await onReopen.reached(1);
      await write(ch, [2]);
      expect(Array.from((await pending).get(ch.key))).toEqual([2]);
    }, 30_000);

    it("should retry a reconnect that cannot open during a long stall", async () => {
      const { proxy, client: proxied } = await createProxiedTestClient({
        onRetry: quiet,
        streamOpenTimeout: TimeSpan.milliseconds(500),
        streamKeepAlive: KEEP_ALIVE,
      });
      const ch = await newVirtualChannel(client);
      const onDrop = createCounter<[Error]>();
      const onReopen = createCounter();
      const onRetry = createCounter<[Error]>();
      const hardened = await framer.HardenedStreamer.open(
        async (cfg) => await proxied.openStreamer(cfg),
        { channels: ch.key },
        {
          breaker: FAST_RETRY,
          onReopen: onReopen.fn,
          onDrop: onDrop.fn,
          onRetry: onRetry.fn,
        },
      );
      onTestFinished(() => hardened.close());
      const unstall = proxy.stallNewConnections();
      expect(proxy.blackholeStreams()).toBeGreaterThan(0);
      const pending = hardened.read();
      pending.catch(() => {});
      await onDrop.reached(1);
      // Each open times out on the stalled link, and the streamer retries it.
      await onRetry.reached(3);
      expect(onReopen.fn).not.toHaveBeenCalled();
      unstall();
      await onReopen.reached(1);
      await write(ch, [1]);
      expect(Array.from((await pending).get(ch.key))).toEqual([1]);
    }, 30_000);

    it("should detect a stall that starts right after a reconnect", async () => {
      const { proxy, client: proxied } = await createStalledClient();
      const ch = await newVirtualChannel(client);
      const onDrop = createCounter<[Error]>();
      // The first reopen stalls at once, before its first periodic keep-alive.
      let stallOnReopen = true;
      const onReopen = createCounter(() => {
        if (stallOnReopen) proxy.blackholeStreams();
      });
      const hardened = await framer.HardenedStreamer.open(
        async (cfg) => await proxied.openStreamer(cfg),
        { channels: ch.key },
        {
          breaker: FAST_RETRY,
          onReopen: onReopen.fn,
          onDrop: onDrop.fn,
          onRetry: quiet,
        },
      );
      onTestFinished(() => hardened.close());
      expect(proxy.blackholeStreams()).toBeGreaterThan(0);
      const pending = hardened.read();
      pending.catch(() => {});
      await onDrop.reached(1);
      await onReopen.reached(1);
      stallOnReopen = false;
      await onDrop.reached(2);
      expect(Unreachable.matches(onDrop.fn.mock.calls[1][0])).toBe(true);
      await onReopen.reached(2);
      await write(ch, [1]);
      expect(Array.from((await pending).get(ch.key))).toEqual([1]);
    }, 45_000);

    it("should reject a pending update ack when the read fails", async () => {
      const { proxy, client: proxied } = await createStalledClient();
      const ch = await newVirtualChannel(client);
      const streamer = await proxied.openStreamer({ channels: [] });
      expect(proxy.blackholeStreams()).toBeGreaterThan(0);
      const read = streamer.read().catch((e: unknown) => e);
      const update = streamer
        .update(ch.key, { waitForAck: true })
        .catch((e: unknown) => e);
      const err = await read;
      expect(Unreachable.matches(err)).toBe(true);
      expect(await update).toBe(err);
      streamer.close();
    }, 30_000);

    it("should leave a silent read pending when keep-alive is disabled", async () => {
      const { proxy, client: proxied } = await createProxiedTestClient({
        streamKeepAlive: {
          interval: TimeSpan.ZERO,
          timeout: TimeSpan.milliseconds(100),
        },
        onRetry: quiet,
      });
      const ch = await newVirtualChannel(client);
      const streamer = await proxied.openStreamer(ch.key);
      expect(proxy.blackholeStreams()).toBeGreaterThan(0);
      // Without keep-alives the read has no deadline, as against a Core that predates
      // them, so it hangs.
      const pending = streamer.read();
      pending.catch(() => {});
      const result = await Promise.race([
        pending.then(() => "settled"),
        sleep.sleep(TimeSpan.seconds(1)).then(() => "pending"),
      ]);
      expect(result).toEqual("pending");
      streamer.close();
    });
  });

  describe("hardened", () => {
    it("should correctly call the underlying streamer methods", async () => {
      const streamer = new MockStreamer();
      const openMock = vi.fn();
      const config = { channels: [1, 2, 3] };
      const fr = new framer.Frame({ 1: new Series([1]) });
      const hardened = await framer.HardenedStreamer.open(
        async (cfg) => {
          openMock(cfg);
          const cfg_ = framer.streamerConfigZ.parse(cfg);
          streamer.responses = [[fr, null]];
          streamer.keys = cfg_.channels as channel.Key[];
          return streamer;
        },
        { channels: [1, 2, 3] },
      );
      expect(hardened.keys).toEqual([1, 2, 3]);
      expect(openMock).toHaveBeenCalledWith(config);
      await hardened.update([1, 2, 3]);
      expect(streamer.updateMock).toHaveBeenCalledWith([1, 2, 3]);
      const fr2 = await hardened.read();
      expect(streamer.readMock).toHaveBeenCalled();
      expect(fr2).toEqual(fr);
      hardened.close();
      expect(streamer.closeMock).toHaveBeenCalled();
    });

    it("should close the wrapped streamer at the end of a using block", async () => {
      const streamer = new MockStreamer();
      {
        using _ = await framer.HardenedStreamer.open(async () => streamer, {
          channels: [1],
        });
      }
      expect(streamer.closeMock).toHaveBeenCalledTimes(1);
    });

    it("should close the wrapped streamer once when closed before disposal", async () => {
      const streamer = new MockStreamer();
      {
        await using hardened = await framer.HardenedStreamer.open(
          async () => streamer,
          { channels: [1] },
        );
        hardened.close();
      }
      expect(streamer.closeMock).toHaveBeenCalledTimes(1);
    });

    it("should correctly iterate over the streamer and end after close", async () => {
      const streamer = new MockStreamer();
      const fr = new framer.Frame({ 1: new Series([1]) });
      const fr2 = new framer.Frame({ 1: new Series([2]) });
      streamer.responses = [
        [fr, null],
        [fr2, null],
      ];
      const hardened = await framer.HardenedStreamer.open(async () => streamer, {
        channels: [1],
      });
      const first = await hardened.next();
      expect(first.value).toEqual(fr);
      const second = await hardened.next();
      expect(second.value).toEqual(fr2);
      hardened.close();
      const third = await hardened.next();
      expect(third.done).toBe(true);
      expect(streamer.readMock).toHaveBeenCalledTimes(2);
    });

    it("should reconnect when the server ends the stream unexpectedly", async () => {
      const streamer1 = new MockStreamer();
      const streamer2 = new MockStreamer();
      const fr1 = new framer.Frame({ 1: new Series([1]) });
      const fr2 = new framer.Frame({ 1: new Series([2]) });
      // streamer1 EOFs after one frame without the client asking for it
      streamer1.responses = [[fr1, null]];
      streamer2.responses = [[fr2, null]];
      const onDrop = vi.fn();
      let count = 0;
      const hardened = await framer.HardenedStreamer.open(
        async () => {
          count++;
          if (count === 1) return streamer1;
          return streamer2;
        },
        { channels: [1] },
        { onDrop },
      );
      expect(await hardened.read()).toEqual(fr1);
      expect(await hardened.read()).toEqual(fr2);
      expect(onDrop).toHaveBeenCalledTimes(1);
      expect(count).toBe(2);
    });

    it("should back off when reopened streams die immediately", async () => {
      let opens = 0;
      const hardened = await framer.HardenedStreamer.open(
        async () => {
          opens++;
          // no responses: every stream EOFs on its first read
          return new MockStreamer();
        },
        { channels: [1] },
        { breaker: { baseInterval: TimeSpan.milliseconds(30), jitter: 0 } },
      );
      const pending = hardened.read().catch((e: unknown) => e);
      await sleep.sleep(TimeSpan.milliseconds(150));
      // a hot loop would dial hundreds of times in this window
      expect(opens).toBeLessThan(6);
      hardened.close();
      expect(EOF.matches(await pending)).toBe(true);
    });

    it("should interrupt a pending reconnect backoff on close", async () => {
      const streamer1 = new MockStreamer();
      const fr1 = new framer.Frame({ 1: new Series([1]) });
      streamer1.responses = [
        [fr1, null],
        [fr1, new Unreachable({ message: "down" })],
      ];
      let opens = 0;
      const hardened = await framer.HardenedStreamer.open(
        async () => {
          opens++;
          if (opens === 1) return streamer1;
          throw new Unreachable({ message: "still down" });
        },
        { channels: [1] },
        { breaker: { baseInterval: TimeSpan.seconds(60) } },
      );
      expect(await hardened.read()).toEqual(fr1);
      // drops, fails one reopen, then sleeps out the 60s backoff
      const pending = hardened.read().catch((e: unknown) => e);
      await sleep.sleep(TimeSpan.milliseconds(20));
      const start = performance.now();
      hardened.close();
      expect(EOF.matches(await pending)).toBe(true);
      expect(performance.now() - start).toBeLessThan(1000);
      const settled = opens;
      await sleep.sleep(TimeSpan.milliseconds(50));
      expect(opens).toBe(settled);
    });

    it("should not report a failed reconnect when closed during the backoff", async () => {
      const streamer1 = new MockStreamer();
      const fr1 = new framer.Frame({ 1: new Series([1]) });
      streamer1.responses = [
        [fr1, null],
        [fr1, new Unreachable({ message: "down" })],
      ];
      let opens = 0;
      const onRetry = vi.fn<(error: Error) => void>();
      const hardened = await framer.HardenedStreamer.open(
        async () => {
          opens++;
          if (opens === 1) return streamer1;
          throw new Unreachable({ message: "still down" });
        },
        { channels: [1] },
        {
          breaker: {
            baseInterval: TimeSpan.seconds(60),
            maxInterval: TimeSpan.milliseconds(5),
          },
          onRetry,
        },
      );
      expect(await hardened.read()).toEqual(fr1);
      // maxInterval also sets stableAfter, so a stream older than it counts as
      // healthy: the drop skips the pre-loop backoff and reaches the retry
      // loop's own, which still sleeps the full baseInterval on its first wait.
      await sleep.sleep(TimeSpan.milliseconds(20));
      const pending = hardened.read().catch((e: unknown) => e);
      await expect.poll(() => opens).toBe(2);
      hardened.close();
      expect(EOF.matches(await pending)).toBe(true);
      expect(onRetry).not.toHaveBeenCalled();
    });

    it("should not throw when closed while reconnecting", async () => {
      const streamer1 = new MockStreamer();
      const fr1 = new framer.Frame({ 1: new Series([1]) });
      streamer1.responses = [
        [fr1, null],
        [fr1, new Unreachable({ message: "down" })],
      ];
      let opens = 0;
      const hardened = await framer.HardenedStreamer.open(
        async () => {
          opens++;
          if (opens === 1) return streamer1;
          throw new Unreachable({ message: "still down" });
        },
        { channels: [1] },
        { breaker: { baseInterval: TimeSpan.seconds(60) } },
      );
      expect(await hardened.read()).toEqual(fr1);
      const pending = hardened.read().catch((e: unknown) => e);
      await sleep.sleep(TimeSpan.milliseconds(20));
      expect(() => hardened.close()).not.toThrow();
      expect(() => hardened.close()).not.toThrow();
      expect(EOF.matches(await pending)).toBe(true);
    });

    it("should try to re-open the streamer when read fails", async () => {
      const streamer1 = new MockStreamer();
      const streamer2 = new MockStreamer();
      const fr1 = new framer.Frame({ 1: new Series([1]) });
      const fr2 = new framer.Frame({ 1: new Series([2]) });
      streamer1.responses = [
        [fr1, null],
        [fr2, new Unreachable({ message: "cat" })],
      ];
      streamer2.responses = [[fr2, null]];
      let count = 0;
      const openerMock = vi.fn();
      const hardened = await framer.HardenedStreamer.open(
        async () => {
          count++;
          openerMock();
          if (count === 1) return streamer1;
          return streamer2;
        },
        {
          channels: [1],
        },
      );
      const fr = await hardened.read();
      expect(streamer1.readMock).toHaveBeenCalledTimes(1);
      expect(fr).toEqual(fr1);
      const fr3 = await hardened.read();
      expect(fr3).toEqual(fr2);
      expect(streamer2.readMock).toHaveBeenCalledTimes(1);
      expect(openerMock).toHaveBeenCalledTimes(2);
    });

    it("should reopen with the untimed keys of the last update", async () => {
      const streamer1 = new MockStreamer();
      const streamer2 = new MockStreamer();
      const fr = new framer.Frame({ 1: new Series([1]) });
      streamer1.responses = [[fr, new Unreachable({ message: "cat" })]];
      streamer2.responses = [[fr, null]];
      const configs: framer.StreamerConfig[] = [];
      const hardened = await framer.HardenedStreamer.open(
        async (config) => {
          configs.push(structuredClone(config));
          return configs.length === 1 ? streamer1 : streamer2;
        },
        { channels: [1, 2] },
      );
      await hardened.update([1, 2], { untimedKeys: [2] });
      await hardened.read();
      expect(configs).toHaveLength(2);
      expect(configs[1]).toMatchObject({ channels: [1, 2], untimedKeys: [2] });
      hardened.close();
    });

    it("should repeatedly try re-opening the streamer when read fails", async () => {
      const streamer1 = new MockStreamer();
      const streamer5 = new MockStreamer();
      const fr1 = new framer.Frame({ 1: new Series([1]) });
      const fr5 = new framer.Frame({ 1: new Series([4]) });
      streamer1.responses = [
        [fr1, null],
        [fr5, new Unreachable({ message: "cat" })],
      ];
      streamer5.responses = [[fr5, null]];
      const openerMock = vi.fn();
      const onRetry = vi.fn<(error: Error) => void>();
      let count = 0;
      const hardened = await framer.HardenedStreamer.open(
        async () => {
          count++;
          openerMock();
          if (count === 1) return streamer1;
          if (count < 5) throw new Unreachable({ message: "very unreachable" });
          return streamer5;
        },
        { channels: [1] },
        { breaker: { baseInterval: TimeSpan.milliseconds(1) }, onRetry },
      );
      const fr = await hardened.read();
      expect(fr).toEqual(fr1);
      const fr2 = await hardened.read();
      expect(fr2).toEqual(fr5);
      expect(openerMock).toHaveBeenCalledTimes(5);
      expect(onRetry).toHaveBeenCalledTimes(3);
    });

    it("should rethrow the error when the breaker exceeds the max retries", async () => {
      const streamer = new MockStreamer();
      const fr = new framer.Frame({ 1: new Series([1]) });
      streamer.responses = [[fr, null]];
      const openerMock = vi.fn();
      const onRetry = vi.fn<(error: Error) => void>();
      await expect(
        framer.HardenedStreamer.open(
          async () => {
            openerMock();
            throw new Unreachable({ message: "very unreachable" });
          },
          { channels: [1] },
          {
            breaker: { maxRetries: 3, baseInterval: TimeSpan.milliseconds(1) },
            onRetry,
          },
        ),
      ).rejects.toThrow("very unreachable");
      expect(onRetry).toHaveBeenCalledTimes(3);
    });

    it("should retry an open the auth middleware could not refresh", async () => {
      const openerMock = vi.fn();
      const onRetry = vi.fn<(error: Error) => void>();
      await expect(
        framer.HardenedStreamer.open(
          async () => {
            openerMock();
            throw new ExpiredTokenError("token expired");
          },
          { channels: [1] },
          {
            breaker: { maxRetries: 2, baseInterval: TimeSpan.milliseconds(1) },
            onRetry,
          },
        ),
      ).rejects.toThrow(ExpiredTokenError);
      expect(openerMock.mock.calls.length).toBeGreaterThan(1);
      expect(onRetry).toHaveBeenCalled();
    });

    it("should give up on the first denial instead of retrying", async () => {
      const openerMock = vi.fn();
      await expect(
        framer.HardenedStreamer.open(
          async () => {
            openerMock();
            throw new AccessDeniedError("no permission to stream");
          },
          { channels: [1] },
          { breaker: { maxRetries: 3, baseInterval: TimeSpan.milliseconds(1) } },
        ),
      ).rejects.toThrow(AccessDeniedError);
      expect(openerMock).toHaveBeenCalledTimes(1);
    });

    it("should give up on rejected credentials instead of retrying", async () => {
      const openerMock = vi.fn();
      await expect(
        framer.HardenedStreamer.open(
          async () => {
            openerMock();
            throw new AuthError("invalid credentials");
          },
          { channels: [1] },
          { breaker: { maxRetries: 3, baseInterval: TimeSpan.milliseconds(1) } },
        ),
      ).rejects.toThrow(AuthError);
      expect(openerMock).toHaveBeenCalledTimes(1);
    });

    it("should keep retrying an ended session", async () => {
      const openerMock = vi.fn();
      await expect(
        framer.HardenedStreamer.open(
          async () => {
            openerMock();
            throw new SessionEndedError("session ended");
          },
          { channels: [1] },
          {
            breaker: { maxRetries: 2, baseInterval: TimeSpan.milliseconds(1) },
            onRetry: quiet,
          },
        ),
      ).rejects.toThrow(SessionEndedError);
      expect(openerMock).toHaveBeenCalledTimes(3);
    });

    it("should give up on the first license refusal instead of retrying", async () => {
      const openerMock = vi.fn();
      await expect(
        framer.HardenedStreamer.open(
          async () => {
            openerMock();
            throw new MissingLicenseError("No license is active on this Core");
          },
          { channels: [1] },
          { breaker: { maxRetries: 3, baseInterval: TimeSpan.milliseconds(1) } },
        ),
      ).rejects.toThrow(MissingLicenseError);
      expect(openerMock).toHaveBeenCalledTimes(1);
    });

    it("should fire onDrop when the stream fails and onReopen after recovery", async () => {
      const streamer1 = new MockStreamer();
      const streamer2 = new MockStreamer();
      const fr1 = new framer.Frame({ 1: new Series([1]) });
      const fr2 = new framer.Frame({ 1: new Series([2]) });
      streamer1.responses = [
        [fr1, null],
        [fr2, new Unreachable({ message: "cat" })],
      ];
      streamer2.responses = [[fr2, null]];
      const onDrop = vi.fn();
      const onReopen = vi.fn();
      let count = 0;
      const hardened = await framer.HardenedStreamer.open(
        async () => {
          count++;
          if (count === 1) return streamer1;
          return streamer2;
        },
        { channels: [1] },
        { onReopen, onDrop },
      );
      expect(onDrop).not.toHaveBeenCalled();
      expect(onReopen).not.toHaveBeenCalled();
      await hardened.read();
      await hardened.read();
      expect(onDrop).toHaveBeenCalledTimes(1);
      expect(onDrop.mock.calls[0][0]).toBeInstanceOf(Error);
      expect(onReopen).toHaveBeenCalledTimes(1);
    });

    it("should retry update when the underlying streamer fails", async () => {
      const streamer1 = new MockStreamer();
      streamer1.updateErrors = [null, new Unreachable({ message: "cat" })];
      const streamer2 = new MockStreamer();
      const fr1 = new framer.Frame({ 1: new Series([1]) });
      const fr2 = new framer.Frame({ 1: new Series([2]) });
      streamer1.responses = [[fr1, null]];
      streamer2.responses = [[fr2, null]];
      let count = 0;
      const openerMock = vi.fn();
      const hardened = await framer.HardenedStreamer.open(
        async () => {
          count++;
          openerMock();
          if (count === 1) return streamer1;
          return streamer2;
        },
        { channels: [1] },
      );

      await hardened.update([1, 2]);
      expect(streamer1.updateMock).toHaveBeenCalledWith([1, 2]);

      await hardened.update([2, 3]);
      expect(openerMock).toHaveBeenCalledTimes(2);
    });

    it("should rethrow a definitive update rejection and keep its channels", async () => {
      const rejected = new AccessDeniedError("no access to channel 2");
      const streamer1 = new MockStreamer();
      streamer1.updateErrors = [rejected];
      streamer1.responses = [
        [new framer.Frame(), new Unreachable({ message: "down" })],
      ];
      const streamer2 = new MockStreamer();
      const fr = new framer.Frame({ 1: new Series([1]) });
      streamer2.responses = [[fr, null]];
      const opened: channel.Params[] = [];
      const onDrop = vi.fn();
      const hardened = await framer.HardenedStreamer.open(
        async (config) => {
          opened.push(framer.streamerConfigZ.parse(config).channels);
          return opened.length === 1 ? streamer1 : streamer2;
        },
        { channels: [1] },
        { onDrop, breaker: FAST_RETRY, onRetry: quiet },
      );
      await expect(hardened.update([1, 2])).rejects.toThrow(rejected);
      expect(onDrop).not.toHaveBeenCalled();
      expect(await hardened.read()).toBe(fr);
      expect(opened).toEqual([[1], [1]]);
      hardened.close();
    });

    it("should retry an acked update on the reopened stream", async () => {
      const streamer1 = new MockStreamer();
      streamer1.updateErrors = [new Unreachable({ message: "down" })];
      const streamer2 = new MockStreamer();
      const update2 = vi.spyOn(streamer2, "update");
      let opens = 0;
      const hardened = await framer.HardenedStreamer.open(
        async () => (++opens === 1 ? streamer1 : streamer2),
        { channels: [1] },
        { breaker: FAST_RETRY, onRetry: quiet },
      );
      await hardened.update([1, 2], { waitForAck: true });
      expect(update2).toHaveBeenCalledWith([1, 2], { waitForAck: true });
      hardened.close();
    });

    it("should reconnect when the Core ends the stream during an update", async () => {
      const streamer1 = new MockStreamer();
      streamer1.updateErrors = [new EOF()];
      const streamer2 = new MockStreamer();
      const update2 = vi.spyOn(streamer2, "update");
      let opens = 0;
      const hardened = await framer.HardenedStreamer.open(
        async () => (++opens === 1 ? streamer1 : streamer2),
        { channels: [1] },
        { breaker: FAST_RETRY, onRetry: quiet },
      );
      await hardened.update([1, 2], { waitForAck: true });
      expect(update2).toHaveBeenCalledWith([1, 2], { waitForAck: true });
      expect(opens).toBe(2);
      hardened.close();
    });

    it("should not leak a stream when an update races a reconnect", async () => {
      const streamer1 = new MockStreamer();
      const fr1 = new framer.Frame({ 1: new Series([1]) });
      streamer1.responses = [
        [fr1, null],
        [fr1, new Unreachable({ message: "down" })],
      ];
      const streamer2 = new MockStreamer();
      streamer2.read = async () => await new Promise<never>(() => {});
      const pendingOpens: ((s: framer.Streamer) => void)[] = [];
      let opens = 0;
      const onDrop = vi.fn();
      const hardened = await framer.HardenedStreamer.open(
        async () => {
          opens++;
          if (opens === 1) return streamer1;
          return await new Promise<framer.Streamer>((resolve) =>
            pendingOpens.push(resolve),
          );
        },
        { channels: [1] },
        { breaker: { maxInterval: TimeSpan.milliseconds(5), jitter: 0 }, onDrop },
      );
      expect(await hardened.read()).toEqual(fr1);
      // Age the stream past stableAfter so the reconnect skips the backoff sleep.
      await sleep.sleep(TimeSpan.milliseconds(10));
      void hardened.read().catch(() => {});
      await expect.poll(() => opens).toBe(2);
      const updateP = hardened.update([1, 2]);
      await sleep.sleep(TimeSpan.milliseconds(20));
      expect(opens).toBe(2);
      pendingOpens[0](streamer2);
      await updateP;
      expect(streamer2.updateMock).toHaveBeenCalledWith([1, 2]);
      expect(opens).toBe(2);
      expect(onDrop).toHaveBeenCalledTimes(1);
      hardened.close();
      expect(streamer1.closeMock).toHaveBeenCalled();
      expect(streamer2.closeMock).toHaveBeenCalled();
    });

    it("should reject every joiner when a shared reconnect fails", async () => {
      const streamer1 = new MockStreamer();
      const fr1 = new framer.Frame({ 1: new Series([1]) });
      streamer1.responses = [
        [fr1, null],
        [fr1, new Unreachable({ message: "down" })],
      ];
      const pendingOpens: ((e: Error) => void)[] = [];
      let opens = 0;
      const hardened = await framer.HardenedStreamer.open(
        async () => {
          opens++;
          if (opens === 1) return streamer1;
          return await new Promise<framer.Streamer>((_, reject) =>
            pendingOpens.push(reject),
          );
        },
        { channels: [1] },
        { breaker: { maxInterval: TimeSpan.milliseconds(5), jitter: 0 } },
      );
      expect(await hardened.read()).toEqual(fr1);
      await sleep.sleep(TimeSpan.milliseconds(10));
      const readP = hardened.read().catch((e: unknown) => e);
      await expect.poll(() => opens).toBe(2);
      const updateP = hardened.update([1, 2]).catch((e: unknown) => e);
      const denied = new AccessDeniedError("no permission to stream");
      pendingOpens[0](denied);
      expect(await readP).toBe(denied);
      expect(await updateP).toBe(denied);
      hardened.close();
    });
  });

  describe("hardened missed hook", () => {
    it("should hand the config's onMissed to every stream it opens", async () => {
      const configs: framer.StreamerConfig[] = [];
      const onMissed = vi.fn();
      const reopened = new MockStreamer();
      reopened.responses.push([new framer.Frame(), null]);
      const streams = [new MockStreamer(), reopened];
      const hardened = new framer.HardenedStreamer(
        async (config) => {
          configs.push(config);
          return streams.shift() ?? new MockStreamer();
        },
        { channels: [1], onMissed },
        { breaker: { baseInterval: TimeSpan.milliseconds(1) } },
      );
      await hardened.start();
      await hardened.read();
      expect(configs).toHaveLength(2);
      configs.forEach((config) => {
        if (typeof config === "object" && "onMissed" in config) config.onMissed?.();
      });
      expect(onMissed).toHaveBeenCalledTimes(2);
      hardened.close();
    });
  });

  describe("observable", () => {
    it("should notify observers when frames are received", async () => {
      const mockStreamer = new MockStreamer();
      const frame1 = new framer.Frame({ 1: new Series([1, 2, 3]) });
      const frame2 = new framer.Frame({ 1: new Series([4, 5, 6]) });

      mockStreamer.responses = [
        [frame1, null],
        [frame2, null],
      ];
      mockStreamer.keys = [1];

      const observable = new framer.ObservableStreamer(mockStreamer);

      const receivedFrames: framer.Frame[] = [];
      observable.onChange((frame) => {
        receivedFrames.push(frame);
      });

      await expect.poll(() => receivedFrames.length).toBe(2);
      expect(receivedFrames[0]).toEqual(frame1);
      expect(receivedFrames[1]).toEqual(frame2);

      await observable.close();
      expect(mockStreamer.closeMock).toHaveBeenCalled();
    });

    it("should close at the end of an await using block", async () => {
      const mockStreamer = new MockStreamer();
      {
        await using _ = new framer.ObservableStreamer(mockStreamer);
      }
      expect(mockStreamer.closeMock).toHaveBeenCalledTimes(1);
    });

    test("should apply transform function to frames", async () => {
      const mockStreamer = new MockStreamer();
      const frame1 = new framer.Frame({ 1: new Series([1, 2, 3]) });
      const frame2 = new framer.Frame({ 1: new Series([4, 5, 6]) });

      mockStreamer.responses = [
        [frame1, null],
        [frame2, null],
      ];
      mockStreamer.keys = [1];

      const transform = (frame: framer.Frame): [number, true] | [null, false] => {
        try {
          const data = Array.from(frame.get(1));
          const firstValue = data[0] as number;
          return [firstValue, true];
        } catch {
          return [null, false];
        }
      };

      const observable = new framer.ObservableStreamer(mockStreamer, transform);

      const receivedValues: number[] = [];
      observable.onChange((value) => {
        if (value !== null) receivedValues.push(value);
      });

      await expect.poll(() => receivedValues.length).toBe(2);
      expect(receivedValues[0]).toBe(1);
      expect(receivedValues[1]).toBe(4);

      await observable.close();
    });

    test("should handle multiple observers", async () => {
      const mockStreamer = new MockStreamer();
      const frame1 = new framer.Frame({ 1: new Series([10, 20]) });

      mockStreamer.responses = [[frame1, null]];
      mockStreamer.keys = [1];

      const observable = new framer.ObservableStreamer(mockStreamer);

      const observer1Results: framer.Frame[] = [];
      const observer2Results: framer.Frame[] = [];

      observable.onChange((frame) => {
        observer1Results.push(frame);
      });

      observable.onChange((frame) => {
        observer2Results.push(frame);
      });

      await expect.poll(() => observer1Results.length).toBe(1);
      expect(observer2Results).toHaveLength(1);
      expect(observer1Results[0]).toEqual(frame1);
      expect(observer2Results[0]).toEqual(frame1);

      await observable.close();
    });

    test("should update channels on underlying streamer", async () => {
      const mockStreamer = new MockStreamer();
      mockStreamer.keys = [1, 2];

      const observable = new framer.ObservableStreamer(mockStreamer);

      await observable.update([3, 4, 5]);

      expect(mockStreamer.updateMock).toHaveBeenCalledWith([3, 4, 5]);

      await observable.close();
    });

    test("should handle empty frame stream gracefully", async () => {
      const mockStreamer = new MockStreamer();
      mockStreamer.keys = [1];

      const observable = new framer.ObservableStreamer(mockStreamer);

      const receivedFrames: framer.Frame[] = [];
      observable.onChange((frame) => {
        receivedFrames.push(frame);
      });

      await expect.poll(() => receivedFrames.length).toBe(0);
      expect(receivedFrames).toHaveLength(0);

      await observable.close();
    });

    test("should properly close and cleanup resources", async () => {
      const mockStreamer = new MockStreamer();
      const frame1 = new framer.Frame({ 1: new Series([1]) });

      mockStreamer.responses = [[frame1, null]];
      mockStreamer.keys = [1];

      const observable = new framer.ObservableStreamer(mockStreamer);

      const receivedFrames: framer.Frame[] = [];
      observable.onChange((frame) => {
        receivedFrames.push(frame);
      });

      await observable.close();

      expect(mockStreamer.closeMock).toHaveBeenCalled();
    });

    test("should report the failure that ended the stream", async () => {
      const mockStreamer = new MockStreamer();
      mockStreamer.responses = [
        [new framer.Frame(), new AccessDeniedError("access revoked")],
      ];
      const onDead = vi.fn();
      const observable = new framer.ObservableStreamer(mockStreamer, undefined, onDead);

      await expect.poll(() => onDead.mock.calls.length).toBe(1);
      expect(AccessDeniedError.matches(onDead.mock.calls[0][0])).toBe(true);

      await observable.close();
    });

    test("should not report a stream the caller closed", async () => {
      const mockStreamer = new MockStreamer();
      const onDead = vi.fn();
      const observable = new framer.ObservableStreamer(mockStreamer, undefined, onDead);

      await observable.close();

      expect(onDead).not.toHaveBeenCalled();
    });
  });
});

describe("update against a local server", () => {
  // Wire byte that marks a JSON message from the Core.
  const LOW_PERF_SPECIAL_CHAR = 254;
  const requestZ = z.object({
    payload: z.object({ ackRequested: z.boolean().optional() }).optional(),
  });

  let server: WebSocketServer;
  let connected: Promise<WebSocket>;

  const retrieveChannels: framer.ChannelRetriever = async (params) =>
    array
      .toArray(params)
      .map((key) =>
        channel.payloadZ.parse({ key, name: id.create(), dataType: "float32" }),
      );

  const reply = (ws: WebSocket, msg: object): void =>
    ws.send(
      Buffer.concat([
        Buffer.from([LOW_PERF_SPECIAL_CHAR]),
        Buffer.from(JSON.stringify(msg)),
      ]),
    );

  const replyData = (ws: WebSocket, extra: object = {}): void =>
    reply(ws, { type: "data", payload: { frame: { keys: [], series: [] }, ...extra } });

  // Calls onAckRequest for each update that asks for an ack.
  const open = async (onAckRequest: (ws: WebSocket) => void, onMissed?: () => void) => {
    const { port } = server.address() as AddressInfo;
    const ws = new WebSocketClient({
      endpoint: new url.URL({ host: "127.0.0.1", port }),
      codec: new binary.JSONCodec(),
    });
    const codec = new binary.JSONCodec();
    void connected.then((sock) =>
      sock.on("message", (data: Buffer) => {
        if (codec.decode(data, requestZ).payload?.ackRequested === true)
          onAckRequest(sock);
      }),
    );
    return await framer.openStreamer(retrieveChannels, ws, {
      channels: [1],
      onMissed,
    });
  };

  beforeEach(async () => {
    server = new WebSocketServer({ port: 0, host: "127.0.0.1" });
    connected = new Promise((resolve) =>
      server.on("connection", (ws) => {
        reply(ws, { type: "open", payload: null });
        ws.once("message", () => replyData(ws));
        resolve(ws);
      }),
    );
    await new Promise((resolve) => server.on("listening", resolve));
  });

  afterEach(async () => {
    server.clients.forEach((ws) => ws.terminate());
    await new Promise((resolve) => server.close(resolve));
  });

  it("should resolve once the Core acks the update", async () => {
    const streamer = await open((ws) => replyData(ws, { ack: true }));
    const reading = streamer.read();
    await streamer.update([2], { waitForAck: true });
    expect(streamer.keys).toEqual([2]);
    server.clients.forEach((ws) => ws.terminate());
    await expect(reading).rejects.toThrow(StreamClosed);
  });

  it("should reject with the read error when the stream fails first", async () => {
    const streamer = await open((ws) => ws.terminate());
    const reading = streamer.read();
    await expect(streamer.update([2], { waitForAck: true })).rejects.toThrow(
      StreamClosed,
    );
    await expect(reading).rejects.toThrow(StreamClosed);
  });

  it("should ask for missed markers when onMissed is set", async () => {
    const openRequest = async (onMissed?: () => void): Promise<unknown> => {
      const first = connected.then(
        async (ws) =>
          await new Promise<Buffer>((resolve) => ws.once("message", resolve)),
      );
      const streamer = await open(() => {}, onMissed);
      const data = await first;
      streamer.close();
      return new binary.JSONCodec().decode(data, z.object({ payload: z.unknown() }))
        .payload;
    };
    expect(await openRequest(() => {})).toMatchObject({ missedRequested: true });
  });

  it("should call onMissed for a missed marker and keep reading", async () => {
    const onMissed = vi.fn();
    const streamer = await open(() => {}, onMissed);
    const ws = await connected;
    replyData(ws, { missed: true });
    replyData(ws);
    const frame = await streamer.read();
    expect(onMissed).toHaveBeenCalledTimes(1);
    expect(onMissed).toHaveBeenCalledWith(undefined);
    expect(frame.keys).toEqual([]);
    streamer.close();
  });

  it("should pass the lost time range of each channel to onMissed", async () => {
    const onMissed = vi.fn();
    const streamer = await open(() => {}, onMissed);
    const ws = await connected;
    replyData(ws, {
      missed: true,
      missed_ranges: { 1: { start: "10", end: "20" }, 2: { start: "0", end: "0" } },
    });
    replyData(ws);
    await streamer.read();
    expect(onMissed).toHaveBeenCalledWith(
      new Map([
        [1, new TimeRange(10, 20)],
        [2, TimeRange.ZERO],
      ]),
    );
    streamer.close();
  });

  it("should reject an update sent after close", async () => {
    const streamer = await open(() => {});
    streamer.close();
    await expect(streamer.update([2], { waitForAck: true })).rejects.toThrow(
      StreamClosed,
    );
    await expect(streamer.update([3])).rejects.toThrow(StreamClosed);
  });
});

describe("open against a server that never acks", () => {
  let server: WebSocketServer;
  let received: string[];

  beforeEach(async () => {
    received = [];
    server = new WebSocketServer({ port: 0, host: "127.0.0.1" });
    // Opens the transport with keep-alives, then goes silent and never answers the
    // streamer's open request.
    server.on("connection", (ws) => {
      ws.send('{"type":"keep_alive","elapsed":0}');
      // The leading byte marks a JSON message from the Core.
      ws.send(Buffer.concat([Buffer.from([254]), Buffer.from('{"type":"open"}')]));
      ws.on("message", (data: Buffer) => received.push(data.toString()));
    });
    await new Promise((resolve) => server.on("listening", resolve));
  });

  afterEach(async () => {
    server.clients.forEach((ws) => ws.terminate());
    await new Promise((resolve) => server.close(resolve));
  });

  it("should reject with Unreachable", async () => {
    const { port } = server.address() as AddressInfo;
    const timeout = TimeSpan.milliseconds(100);
    const ws = new WebSocketClient({
      endpoint: new url.URL({ host: "127.0.0.1", port }),
      codec: new binary.JSONCodec(),
      keepAlive: { interval: TimeSpan.milliseconds(50), timeout },
    });
    const retrieveChannels: framer.ChannelRetriever = async (params) =>
      array
        .toArray(params)
        .map((key) =>
          channel.payloadZ.parse({ key, name: id.create(), dataType: "float32" }),
        );
    await expect(
      framer.openStreamer(retrieveChannels, ws, { channels: [1] }),
    ).rejects.toSatisfy(
      (exc) =>
        Unreachable.matches(exc) &&
        exc.message === `stream received no keep-alive for ${timeout.toString()}`,
    );
    expect(received.length).toBeGreaterThan(0);
  });
});

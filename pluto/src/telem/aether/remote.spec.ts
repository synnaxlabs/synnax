// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type channel,
  DataType,
  framer,
  NotFoundError,
  type status as cstatus,
  ValidationError,
} from "@synnaxlabs/client";
import {
  createTestClient,
  newCalculatedChannel,
  SyntheticCore,
  type SyntheticCoreProps,
} from "@synnaxlabs/client/testutil";
import {
  bounds,
  type breaker,
  dynamicWindow,
  Rate,
  type Reduction,
  scale,
  Series,
  sleep,
  staticWindow,
  TimeRange,
  TimeSpan,
  TimeStamp,
  unit,
} from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { afterEach, assert, describe, expect, it, vi } from "vitest";

import { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";
import { line } from "@/vis/line/aether";

const RATE = Rate.hz(100);
const START = TimeStamp.seconds(1_000_000);
const NOW = START.add(TimeSpan.minutes(10));
// The newest sample the Core holds at NOW.
const NEWEST = 59_999;
// A historical window: it ends before the samples the Core can still commit.
const HOME = new TimeRange(START, NOW.sub(TimeSpan.seconds(2)));
const POLL = { timeout: 5000, interval: 5 };
const BREAKER: breaker.Config = {
  baseInterval: TimeSpan.milliseconds(10),
  maxInterval: TimeSpan.milliseconds(50),
};
const OPTIONS: Partial<framer.FeedProps> = {
  batchDebounce: TimeSpan.milliseconds(5),
  removalDelay: TimeSpan.ZERO,
  breaker: BREAKER,
};

const createCore = (props: Partial<SyntheticCoreProps> = {}): SyntheticCore =>
  new SyntheticCore({ rate: RATE, start: START, now: NOW, ...props });

// The newest stored sample of a channel, as the Core reads it.
const newest = (core: SyntheticCore, key: channel.Key): Series =>
  core.readLatest([key], 1).get(key).series[0];

const ns = (t: TimeStamp): number => Number(t.valueOf());

// Returns the separate lines that x and y draw: their ops less the bridges that join
// them.
const linesOf = (x: telem.ChannelData, y: telem.ChannelData): number => {
  const { data, stretches } = y.value();
  const ops = line.buildDrawOperations(
    x.value().data[1],
    data[1],
    line.DEFAULT_OVERLAP_THRESHOLD,
    stretches,
  );
  return ops.length - line.bridgeVertices(ops, scale.XY.IDENTITY).length / 4;
};

describe("remote", () => {
  const closers: Array<() => Promise<void> | void> = [];
  afterEach(async () => {
    for (const close of closers.splice(0).reverse()) await close();
  });

  // Connects to the Core as the telemetry provider does, with fast batches and retries.
  const connect = (
    core: SyntheticCore,
    props: Partial<framer.FeedProps> = {},
  ): telem.Client => {
    const client = telemTest.createClient(core, { ...OPTIONS, ...props });
    closers.push(async () => await client.feed.close());
    return client;
  };

  describe("channel values", () => {
    const createNumber = (
      client: telem.Client | null,
      ch: channel.Key,
      options?: telem.CreateOptions,
      breakerConfig: breaker.Config = BREAKER,
    ): telem.NumberSource => {
      const spec = telem.streamChannelValue({ channel: ch });
      const source = new telem.RemoteFactory(client, breakerConfig).create(
        spec,
        options,
      ) as telem.NumberSource;
      closers.push(() => source.cleanup?.());
      return source;
    };

    const createString = (
      client: telem.Client | null,
      ch: channel.Key,
    ): telem.StringSource => {
      const spec = telem.streamChannelStringValue({ channel: ch });
      const source = new telem.RemoteFactory(client, BREAKER).create(
        spec,
      ) as telem.StringSource;
      closers.push(() => source.cleanup?.());
      return source;
    };

    it("should read NaN for a zero channel", () => {
      const source = createNumber(connect(createCore()), 0);
      const { data, status } = source.value();
      expect(data).toBeNaN();
      expect(status.variant).toBe("success");
    });

    it("should read an empty string for a zero channel", () => {
      expect(createString(connect(createCore()), 0).value().data).toBe("");
    });

    it("should report loading until the newest stored sample lands", async () => {
      const core = createCore();
      const { key } = core.data[0];
      const source = createNumber(connect(core), key);
      const first = source.value();
      expect(first.data).toBeNaN();
      expect(first.status.variant).toBe("loading");
      await expect.poll(() => source.value().status.variant, POLL).toBe("success");
      expect(source.value().data).toBe(newest(core, key).at(-1));
    });

    it("should read a float32 as the shortest number that names it on request", async () => {
      const core = createCore();
      const { key } = core.data[0];
      const factory = new telem.RemoteFactory(connect(core), BREAKER);
      const create = (shortest?: boolean): telem.NumberSource => {
        const spec = telem.streamChannelValue({ channel: key, shortest });
        const source = factory.create(spec) as telem.NumberSource;
        closers.push(() => source.cleanup?.());
        return source;
      };
      const [exact, short] = [create(), create(true)];
      const read = (): number[] => [exact.value().data, short.value().data];
      await expect.poll(() => read().every(Number.isFinite), POLL).toBe(true);
      const [sample, number] = read();
      expect(sample).toBe(newest(core, key).at(-1));
      expect(number).not.toBe(sample);
      expect(String(number)).toBe(newest(core, key).asString(-1));
      expect(Math.fround(number)).toBe(sample);
      const props = { channel: key, shortest: true };
      expect(short.update?.(props)).toBe(true);
      expect(short.update?.({ ...props, shortest: false })).toBe(false);
    });

    it("should read a number that no float32 holds as it is", async () => {
      const core = createCore();
      const { key } = core.data[0];
      core.retype(key, DataType.INT64);
      const source = new telem.RemoteFactory(connect(core), BREAKER).create(
        telem.streamChannelValue({ channel: key, shortest: true }),
      ) as telem.NumberSource;
      closers.push(() => source.cleanup?.());
      await expect.poll(() => source.value().data, POLL).not.toBeNaN();
      expect(source.value().data).toBe(Number(newest(core, key).at(-1)));
    });

    it("should notify once for the stored sample and each live one", async () => {
      const core = createCore();
      const { key } = core.data[0];
      const source = createNumber(connect(core), key);
      const handler = vi.fn();
      source.onChange(handler);
      source.value();
      await expect.poll(() => handler.mock.calls.length, POLL).toBe(1);
      expect(source.value().data).toBe(newest(core, key).at(-1));
      core.advance(RATE.period);
      await expect.poll(() => handler.mock.calls.length, POLL).toBe(2);
      const latest = newest(core, key).at(-1);
      expect(source.value().data).toBe(latest);
      expect(latest).not.toBe(newest(createCore(), key).at(-1));
    });

    it("should notify a live sample that a read converted first", async () => {
      const core = createCore({ channels: 2 });
      const client = connect(core);
      const [a, b] = core.data.map(({ key }) => createNumber(client, key));
      const heard = [vi.fn(), vi.fn()];
      // Each notice reads the other source, as a pipeline over both does.
      a.onChange(() => {
        heard[0]();
        b.value();
      });
      b.onChange(() => {
        heard[1]();
        a.value();
      });
      a.value();
      b.value();
      const counts = () => heard.map((h) => h.mock.calls.length);
      await expect.poll(counts, POLL).toEqual([1, 1]);
      core.advance(RATE.period);
      await expect.poll(counts, POLL).toEqual([2, 2]);
    });

    it("should notify a rewrite of the newest sample at its end and count", async () => {
      const core = createCore();
      const { key } = core.data[0];
      let reads = 0;
      const client = connect(core, {
        readLatest: async (keys, count, tr) => {
          reads++;
          return core.readLatest(keys, count, tr);
        },
      });
      const source = createNumber(client, key);
      const handler = vi.fn();
      source.onChange(handler);
      source.value();
      await expect.poll(() => handler.mock.calls.length, POLL).toBe(1);
      const { end, appended } = source.value();
      await expect.poll(() => core.streams(core.historyChange.key), POLL).toBe(true);
      core.rewrite(key, new TimeRange(START, core.now()), 10);
      await expect.poll(() => reads, POLL).toBe(2);
      const rewritten = newest(core, key).at(-1);
      await expect.poll(() => source.value().data, POLL).toBe(rewritten);
      expect(handler).toHaveBeenCalledTimes(2);
      expect(source.value().end).toEqual(end);
      expect(source.value().appended).toBe(appended);
    });

    it("should clear a value once a history change deletes its samples", async () => {
      const core = createCore();
      const { key } = core.data[0];
      let deleted = false;
      const client = connect(core, {
        readLatest: async (keys, count, tr) =>
          deleted ? new framer.Frame() : core.readLatest(keys, count, tr),
      });
      const source = createNumber(client, key);
      const handler = vi.fn();
      source.onChange(handler);
      source.value();
      await expect.poll(() => handler.mock.calls.length, POLL).toBe(1);
      await expect.poll(() => core.streams(core.historyChange.key), POLL).toBe(true);
      // The Core deletes every sample, so its reads return none.
      deleted = true;
      core.rewrite(key, new TimeRange(START, core.now()), 0);
      await expect.poll(() => handler.mock.calls.length, POLL).toBe(2);
      const { data, status, end } = source.value();
      expect(data).toBeNaN();
      expect(status.variant).toBe("success");
      expect(end).toBeUndefined();
    });

    it("should report no arrival before the first sample of a channel", async () => {
      const core = createCore({ now: START });
      const source = createNumber(connect(core), core.data[0].key);
      const handler = vi.fn();
      source.onChange(handler);
      await expect.poll(() => source.value().status.variant, POLL).toBe("success");
      expect(source.value().data).toBeNaN();
      expect(handler).not.toHaveBeenCalled();
      core.advance(RATE.period);
      await expect.poll(() => handler.mock.calls.length, POLL).toBe(1);
      expect(source.value().data).not.toBeNaN();
    });

    it("should count each streamed sample as appended", async () => {
      const core = createCore();
      const { key } = core.data[0];
      const source = createNumber(connect(core), key);
      await expect.poll(() => source.value().status.variant, POLL).toBe("success");
      const { appended = 0 } = source.value();
      await expect.poll(() => core.streams(key), POLL).toBe(true);
      core.advance(RATE.period);
      await expect.poll(() => source.value().appended, POLL).toBe(appended + 1);
    });

    it("should report the end of the newest sample", async () => {
      const core = createCore();
      const { key } = core.data[0];
      const source = createNumber(connect(core), key);
      await expect.poll(() => source.value().status.variant, POLL).toBe("success");
      expect(source.value().end).toEqual(newest(core, key).timeRange.end);
      core.advance(RATE.period);
      const { end } = newest(core, key).timeRange;
      await expect.poll(() => source.value().end, POLL).toEqual(end);
    });

    it("should convert a sample once however often it is read", async () => {
      const core = createCore({ text: (i) => `sample ${i}` });
      const { key } = core.data[0];
      core.retype(key, DataType.STRING);
      const source = createString(connect(core), key);
      await expect.poll(() => source.value().data, POLL).toBe(`sample ${NEWEST}`);
      const asString = vi.spyOn(Series.prototype, "asString");
      try {
        for (let i = 0; i < 10; i++) source.value();
        expect(asString).not.toHaveBeenCalled();
        core.advance(RATE.period);
        await expect.poll(() => source.value().data, POLL).toBe(`sample ${NEWEST + 1}`);
        for (let i = 0; i < 10; i++) source.value();
        expect(asString).toHaveBeenCalledTimes(1);
      } finally {
        asString.mockRestore();
      }
    });

    it("should keep the spaces and punctuation of a string sample", async () => {
      const core = createCore({ text: (i) => `valve ${i}: open, 3.5 bar!` });
      const { key } = core.data[0];
      core.retype(key, DataType.STRING);
      const source = createString(connect(core), key);
      await expect
        .poll(() => source.value().data, POLL)
        .toBe(`valve ${NEWEST}: open, 3.5 bar!`);
    });

    describe("sample", () => {
      const createSample = (
        core: SyntheticCore,
        ch: channel.Key,
        units?: string,
      ): telem.Source<number | string> => {
        const spec = telem.streamChannelSample({ channel: ch, units });
        const source = new telem.RemoteFactory(connect(core), BREAKER).create(
          spec,
        ) as telem.Source<number | string>;
        closers.push(() => source.cleanup?.());
        return source;
      };

      it("should read a number as a number", async () => {
        const core = createCore();
        const { key } = core.data[0];
        const source = createSample(core, key);
        await expect
          .poll(() => source.value().data, POLL)
          .toBe(newest(core, key).at(-1));
      });

      it("should convert a number to the unit asked", async () => {
        const core = createCore();
        const { key } = core.data[0];
        core.setUnit(key, "bar");
        const delta = 4.2 - Number(newest(core, key).at(-1, true));
        core.rewrite(key, new TimeRange(START, core.now()), delta);
        const source = createSample(core, key, "kPa");
        await expect.poll(() => source.value().data, POLL).toBe(420);
      });

      it("should read a string as text", async () => {
        const core = createCore({ text: (i) => `sample ${i}` });
        const { key } = core.data[0];
        core.retype(key, DataType.STRING);
        const source = createSample(core, key);
        await expect.poll(() => source.value().data, POLL).toBe(`sample ${NEWEST}`);
      });
    });

    it("should read a bytes channel as text", async () => {
      const core = createCore({ text: (i) => `sample ${i}` });
      const { key } = core.data[0];
      core.retype(key, DataType.BYTES);
      const source = createString(connect(core), key);
      await expect.poll(() => source.value().data, POLL).toBe(`sample ${NEWEST}`);
    });

    // A one-byte sample must read as its text "7", not as its byte value 55.
    it("should read the text of a bytes channel as a number", async () => {
      const core = createCore({ text: () => "7" });
      const { key } = core.data[0];
      core.retype(key, DataType.BYTES);
      const source = createNumber(connect(core), key);
      await expect.poll(() => source.value().data, POLL).toBe(7);
    });

    it("should read a sample that is a bigint as a number", async () => {
      const core = createCore();
      const { key } = core.index;
      const source = createNumber(connect(core), key);
      await expect
        .poll(() => source.value().data, POLL)
        .toBe(Number(newest(core, key).at(-1)));
    });

    it("should read a numeric channel as text", async () => {
      const core = createCore();
      const { key } = core.data[0];
      const source = createString(connect(core), key);
      await expect
        .poll(() => source.value().data, POLL)
        .toBe(newest(core, key).asString(-1));
    });

    it("should stop on cleanup and subscribe again on the next read", async () => {
      const core = createCore();
      const client = connect(core);
      const { key } = core.data[0];
      const source = createNumber(client, key);
      const witness = createNumber(client, key);
      await expect.poll(() => source.value().status.variant, POLL).toBe("success");
      await expect.poll(() => witness.value().status.variant, POLL).toBe("success");
      const handler = vi.fn();
      source.onChange(handler);
      source.cleanup?.();
      core.advance(RATE.period);
      const latest = newest(core, key).at(-1);
      // The witness shares the stream, so the sample reached every subscription.
      await expect.poll(() => witness.value().data, POLL).toBe(latest);
      expect(handler).not.toHaveBeenCalled();
      expect(source.value().status.variant).toBe("loading");
      await expect.poll(() => source.value().data, POLL).toBe(latest);
    });

    it("should show live samples while its history read fails", async () => {
      const core = createCore();
      const { key } = core.data[0];
      const client = connect(core, {
        readLatest: async () => {
          throw new Error("history unavailable");
        },
      });
      const source = createNumber(client, key);
      await expect
        .poll(() => source.value().status.description, POLL)
        .toBe("History unavailable");
      expect(source.value().data).toBeNaN();
      core.advance(RATE.period);
      const latest = newest(core, key).at(-1);
      await expect.poll(() => source.value().data, POLL).toBe(latest);
      expect(source.value().status.variant).toBe("error");
    });

    it("should report a deleted channel and post nothing", async () => {
      const statuses: cstatus.Crude[] = [];
      const client = connect(createCore());
      const retrieve = vi.spyOn(client.channels, "retrieve");
      const source = createNumber(client, 999, {
        onStatusChange: (s) => statuses.push(s),
      });
      const notified = vi.fn();
      source.onChange(notified);
      source.value();
      await expect.poll(() => source.value().status, POLL).toBe(telem.DELETED_STATUS);
      expect(notified).toHaveBeenCalled();
      expect(Number.isNaN(source.value().data)).toBe(true);
      expect(statuses).toEqual([]);
      // A deleted channel never comes back, so the source does not retrieve it again.
      source.value();
      expect(retrieve).toHaveBeenCalledTimes(1);
    });

    it("should report a channel deleted while it streams as deleted", async () => {
      const core = createCore();
      const { key } = core.data[0];
      const statuses: cstatus.Crude[] = [];
      const source = createNumber(connect(core), key, {
        onStatusChange: (s) => statuses.push(s),
      });
      core.advance(RATE.period);
      await expect.poll(() => source.value().data, POLL).toBe(newest(core, key).at(-1));
      const notified = vi.fn();
      source.onChange(notified);
      core.delete(key);
      expect(notified).toHaveBeenCalled();
      expect(source.value().status).toBe(telem.DELETED_STATUS);
      expect(Number.isNaN(source.value().data)).toBe(true);
      expect(statuses).toEqual([]);
    });

    it("should report a channel as deleted when a read finds it gone", async () => {
      const core = createCore();
      const { key } = core.data[0];
      const statuses: cstatus.Crude[] = [];
      const client = connect(core, {
        readLatest: async () => {
          throw new NotFoundError(`channels not found matching [${key}]`);
        },
      });
      const source = createNumber(client, key, {
        onStatusChange: (s) => statuses.push(s),
      });
      source.value();
      await expect.poll(() => source.value().status, POLL).toBe(telem.DELETED_STATUS);
      expect(source.value().data).toBeNaN();
      expect(statuses).toEqual([]);
    });

    it("should report a channel the Core deletes between its retrieve and its watch as deleted", async () => {
      const core = createCore();
      const { key } = core.data[0];
      const statuses: cstatus.Crude[] = [];
      const client = connect(core);
      const retrieve = client.channels.retrieve.bind(client.channels);
      vi.spyOn(client.channels, "retrieve").mockImplementation(async (ch) => {
        const found = await retrieve(ch);
        // The delete lands before the source watches the channel, so no change of
        // the watch reports it.
        core.delete(key);
        return found;
      });
      const source = createNumber(client, key, {
        onStatusChange: (s) => statuses.push(s),
      });
      source.value();
      await expect.poll(() => source.value().status, POLL).toBe(telem.DELETED_STATUS);
      expect(source.value().data).toBeNaN();
      expect(statuses).toEqual([]);
    });

    it("should take a label that changes between the retrieve and the watch of its channel", async () => {
      const core = createCore();
      const { key } = core.data[0];
      core.setUnit(key, "psi");
      const client = connect(core, {
        // A reader that opened before the label keeps the old text.
        readLatest: async (keys, count, tr) => {
          const frame = core.readLatest(keys, count, tr);
          frame.forEach((_, series) => (series.unit = "psi"));
          return frame;
        },
      });
      const retrieve = client.channels.retrieve.bind(client.channels);
      vi.spyOn(client.channels, "retrieve").mockImplementation(async (ch) => {
        const found = await retrieve(ch);
        // The label lands before the source watches the channel, so no change of the
        // watch reports it.
        core.labelUnit(key, "kPa");
        return found;
      });
      const source = createNumber(client, key, {});
      source.value();
      await expect.poll(() => source.value().data, POLL).not.toBeNaN();
      expect(source.value().unit).toBe("kPa");
    });

    it("should retry a channel retrieval that fails to connect", async () => {
      const core = createCore();
      const { key } = core.data[0];
      const client = connect(core);
      let failures = 1;
      const flaky: telem.Client = {
        ...client,
        channels: {
          ...client.channels,
          retrieve: async (ch) => {
            if (failures-- > 0) throw new Error("connection refused");
            return await client.channels.retrieve(ch);
          },
        },
      };
      const statuses: cstatus.Crude[] = [];
      const source = createNumber(flaky, key, {
        onStatusChange: (s) => statuses.push(s),
      });
      // A consumer reads only when the source notifies.
      const heard: number[] = [];
      source.onChange(() => heard.push(source.value().data));
      source.value();
      await expect.poll(() => heard.at(-1), POLL).toBe(newest(core, key).at(-1));
      expect(statuses).toHaveLength(1);
      expect(statuses[0]).toMatchObject({
        variant: "error",
        message: "Failed to stream channel value",
        description: "Connection refused",
      });
    });

    it("should notify when a retry recovers a channel with no samples", async () => {
      const core = createCore({ derived: true });
      const { key } = core.virtual!;
      const client = connect(core);
      let failures = 1;
      const flaky: telem.Client = {
        ...client,
        channels: {
          ...client.channels,
          retrieve: async (ch) => {
            if (failures-- > 0) throw new Error("connection refused");
            return await client.channels.retrieve(ch);
          },
        },
      };
      const source = createNumber(flaky, key);
      // A consumer reads only when the source notifies.
      const heard: string[] = [];
      source.onChange(() => heard.push(source.value().status.variant));
      source.value();
      await expect.poll(() => heard.at(-1), POLL).not.toBe("error");
      expect(heard[0]).toBe("error");
    });

    it("should stop retrieving a channel the Core rejects", async () => {
      const client = connect(createCore());
      const retrieve = vi.fn(async () => {
        throw new ValidationError("bad channel");
      });
      const rejecting: telem.Client = {
        ...client,
        channels: { ...client.channels, retrieve },
      };
      const statuses: cstatus.Crude[] = [];
      const source = createNumber(rejecting, 1, {
        onStatusChange: (s) => statuses.push(s),
      });
      source.value();
      await expect.poll(() => source.value().status.variant, POLL).toBe("error");
      // A retry would come within the breaker's longest interval.
      await sleep.sleep(TimeSpan.milliseconds(50));
      source.value();
      expect(retrieve).toHaveBeenCalledTimes(1);
      expect(statuses).toHaveLength(1);
      expect(statuses[0]).toMatchObject({
        variant: "error",
        message: "Failed to stream channel value",
        description: "Bad channel",
      });
    });

    it("should end a retry wait on cleanup without subscribing", async () => {
      const core = createCore();
      const { key } = core.data[0];
      const client = connect(core);
      const subscribe = vi.spyOn(client.feed, "subscribe");
      let failures = 1;
      const retrieve = vi.fn(async (ch: channel.Key) => {
        if (failures-- > 0) throw new Error("connection refused");
        return await client.channels.retrieve(ch);
      });
      const flaky: telem.Client = {
        ...client,
        channels: { ...client.channels, retrieve } as telem.Client["channels"],
      };
      const statuses: cstatus.Crude[] = [];
      // A wait this long ends only when cleanup wakes it.
      const source = createNumber(
        flaky,
        key,
        { onStatusChange: (s) => statuses.push(s) },
        { baseInterval: TimeSpan.hours(1) },
      );
      source.value();
      await expect.poll(() => statuses.length, POLL).toBe(1);
      const notified = vi.fn();
      source.onChange(notified);
      source.cleanup?.();
      await sleep.sleep(TimeSpan.milliseconds(20));
      expect(retrieve).toHaveBeenCalledTimes(1);
      expect(subscribe).not.toHaveBeenCalled();
      expect(notified).not.toHaveBeenCalled();
    });

    it("should post the error of a channel the Core denies", async () => {
      const core = createCore();
      const { key } = core.data[0];
      core.deny(key);
      const statuses: cstatus.Crude[] = [];
      const source = createNumber(connect(core), key, {
        onStatusChange: (s) => statuses.push(s),
      });
      source.value();
      await expect.poll(() => source.value().status.variant, POLL).toBe("error");
      expect(statuses).toHaveLength(1);
      expect(statuses[0]).toMatchObject({
        variant: "error",
        message: "Failed to stream channel",
        description: `You do not have permission to do that. Access to channel ${key} denied`,
      });
    });
  });

  describe("rolling average", () => {
    // Serves a bytes channel whose samples spell the numbers that text gives, which
    // sets each sample exactly. push adds one sample and waits for it.
    const setup = async (rollingAverage: number, text = (i: number) => `${i}`) => {
      const core = createCore({ text });
      const { key } = core.data[0];
      core.retype(key, DataType.BYTES);
      const client = connect(core);
      const subscribe = vi.spyOn(client.feed, "subscribe");
      const props = { channel: key, rollingAverage };
      const source = new telem.RemoteFactory(client, BREAKER).create(
        telem.streamChannelValue(props),
      ) as telem.NumberSource;
      closers.push(() => source.cleanup?.());
      const handler = vi.fn();
      source.onChange(handler);
      source.value();
      const heard = async (n: number): Promise<void> =>
        await expect.poll(() => handler.mock.calls.length, POLL).toBe(n);
      await heard(1);
      const push = async (): Promise<number> => {
        const next = handler.mock.calls.length + 1;
        core.advance(RATE.period);
        await heard(next);
        return source.value().data;
      };
      return { core, key, props, source, subscribe, heard, push };
    };

    it("should average the last samples, and those it holds before it has enough", async () => {
      const { source, push } = await setup(3);
      expect(source.value().data).toBe(NEWEST);
      expect(await push()).toBe(NEWEST + 0.5);
      expect(await push()).toBe(NEWEST + 1);
      expect(await push()).toBe(NEWEST + 2);
    });

    it("should keep the end and the count of the newest sample", async () => {
      const { core, key, source, push } = await setup(3);
      const { appended = 0 } = source.value();
      await push();
      const { end, appended: next } = source.value();
      expect(end).toEqual(newest(core, key).timeRange.end);
      expect(next).toBe(appended + 1);
    });

    it("should read NaN until a NaN sample leaves the average", async () => {
      const { push } = await setup(2, (i) => (i === NEWEST + 1 ? "NaN" : `${i}`));
      expect(await push()).toBeNaN();
      expect(await push()).toBeNaN();
      expect(await push()).toBe(NEWEST + 2.5);
    });

    it("should add no sample for a rewrite of the newest one", async () => {
      const { core, key, source, push, heard } = await setup(2);
      await push();
      await expect.poll(() => core.streams(core.historyChange.key), POLL).toBe(true);
      core.rewrite(key, new TimeRange(START, core.now()), 10);
      await heard(3);
      expect(source.value().data).toBe(NEWEST + 0.5);
    });

    it("should take a new average in place, and refuse another channel", async () => {
      const { key, props, source, subscribe, push } = await setup(3);
      await push();
      await push();
      expect(source.update?.({ ...props, rollingAverage: 2 })).toBe(true);
      expect(source.value().data).toBe(NEWEST + 1.5);
      expect(source.update?.({ channel: key })).toBe(true);
      expect(source.value().data).toBe(NEWEST + 2);
      expect(subscribe).toHaveBeenCalledTimes(1);
      expect(source.update?.({ ...props, channel: key + 1 })).toBe(false);
    });
  });

  describe("units", () => {
    // Returns a source in units of a channel whose samples are in recorded.
    const setup = async (
      recorded: string,
      props: Partial<Parameters<typeof telem.streamChannelValue>[0]>,
    ) => {
      const core = createCore();
      const { key } = core.data[0];
      core.setUnit(key, recorded);
      const source = new telem.RemoteFactory(connect(core), BREAKER).create(
        telem.streamChannelValue({ channel: key, ...props }),
      ) as telem.NumberSource;
      closers.push(() => source.cleanup?.());
      const handler = vi.fn();
      source.onChange(handler);
      source.value();
      await expect.poll(() => handler.mock.calls.length, POLL).toBe(1);
      const push = async (): Promise<void> => {
        const next = handler.mock.calls.length + 1;
        core.advance(RATE.period);
        await expect.poll(() => handler.mock.calls.length, POLL).toBe(next);
      };
      const recordedValue = (): number => Number(newest(core, key).at(-1, true));
      return { core, key, source, handler, push, recordedValue };
    };

    it("should convert the newest sample from its own unit", async () => {
      const { core, key, source, recordedValue } = await setup("bar", { units: "kPa" });
      core.rewrite(key, new TimeRange(START, core.now()), 4.2 - recordedValue());
      await expect.poll(() => source.value().data, POLL).toBe(420);
      const { unit, converted, mismatched } = source.value();
      expect({ unit, converted, mismatched }).toEqual({
        unit: "kPa",
        converted: true,
        mismatched: false,
      });
    });

    it("should drop the digits that a float32 and a conversion add on request", async () => {
      const { source, recordedValue } = await setup("psi", {
        units: "bar",
        shortest: true,
      });
      const { data } = source.value();
      const toBar = unit.Conversion.between("psi", "bar");
      expect(data).toBe(toBar?.storedSetting(recordedValue(), DataType.FLOAT32));
      expect(String(data).length).toBeLessThan(
        String(toBar?.value(recordedValue())).length,
      );
      expect(Math.fround(toBar?.invert().value(data) ?? NaN)).toBe(recordedValue());
    });

    it("should drop the digits that a whole number and a conversion add on request", async () => {
      const core = createCore();
      const { key } = core.data[0];
      core.setUnit(key, "psi");
      // The synthetic Core cuts the fraction of a sample to store it in an int32.
      const delta = 145.5 - Number(newest(core, key).at(-1, true));
      core.rewrite(key, new TimeRange(START, core.now()), delta);
      core.retype(key, DataType.INT32);
      const factory = new telem.RemoteFactory(connect(core), BREAKER);
      const read = (shortest: boolean): (() => number) => {
        const source = factory.create(
          telem.streamChannelValue({ channel: key, units: "bar", shortest }),
        ) as telem.NumberSource;
        closers.push(() => source.cleanup?.());
        return () => source.value().data;
      };
      await expect.poll(read(true), POLL).toBe(10);
      await expect.poll(read(false), POLL).toBeCloseTo(9.9974, 4);
    });

    it("should drop the digits that a conversion adds to a float64 on request", async () => {
      const core = createCore();
      const { key } = core.data[0];
      core.setUnit(key, "psi");
      core.retype(key, DataType.FLOAT64);
      const sent = unit.Conversion.between("bar", "psi")?.value(0.1) ?? NaN;
      const delta = sent - Number(newest(core, key).at(-1, true));
      core.rewrite(key, new TimeRange(START, core.now()), delta);
      const factory = new telem.RemoteFactory(connect(core), BREAKER);
      const read = (shortest: boolean): (() => number) => {
        const source = factory.create(
          telem.streamChannelValue({ channel: key, units: "bar", shortest }),
        ) as telem.NumberSource;
        closers.push(() => source.cleanup?.());
        return () => source.value().data;
      };
      const [exact, short] = [read(false), read(true)];
      await expect.poll(short, POLL).toBe(0.1);
      await expect.poll(exact, POLL).toBeCloseTo(0.1, 12);
      expect(exact()).not.toBe(0.1);
    });

    it.each([
      ["no unit asked", "psi", "", "psi", false],
      ["the unit that it was recorded in", "psi", "PSI", "PSI", false],
      ["a text that names no unit", "psi", "of water", "of water", false],
      ["a sample with no unit", "", "psi", "psi", false],
      ["a unit of another kind", "psi", "°C", "psi", true],
    ])(
      "should keep the number for %s",
      async (_, recorded, units, unit, mismatched) => {
        const { source, recordedValue } = await setup(recorded, { units });
        expect(source.value()).toMatchObject({
          data: recordedValue(),
          unit,
          converted: false,
          mismatched,
        });
      },
    );

    it("should report no unit before the first sample", () => {
      const core = createCore();
      const source = new telem.RemoteFactory(connect(core), BREAKER).create(
        telem.streamChannelValue({ channel: core.data[0].key, units: "psi" }),
      ) as telem.NumberSource;
      closers.push(() => source.cleanup?.());
      expect(source.value().unit).toBeUndefined();
    });

    it("should follow the unit of the samples while the number stays in its own", async () => {
      const { core, key, source, push, recordedValue } = await setup("bar", {
        units: "kPa",
      });
      core.setUnit(key, "MPa");
      await push();
      expect(source.value().data).toBeCloseTo(recordedValue() * 1_000, 5);
      expect(source.value().unit).toBe("kPa");
    });

    it.each([
      ["the corrected unit", "kPa", "kPa", 1],
      ["no unit", "", "kPa", 1],
      ["another unit", "Pa", "Pa", 1_000],
    ])(
      "should take a corrected label for samples from before it, with %s asked",
      async (_, units, unit, factor) => {
        const { core, key, source, handler, recordedValue } = await setup("psi", {
          units,
        });
        const calls = handler.mock.calls.length;
        core.labelUnit(key, "kPa");
        expect(handler).toHaveBeenCalledTimes(calls + 1);
        expect(source.value().unit).toBe(unit);
        expect(source.value().data).toBeCloseTo(recordedValue() * factor, 5);
      },
    );

    it("should take a new unit in place, with no new sample", async () => {
      const { key, source, handler, recordedValue } = await setup("bar", {
        units: "kPa",
      });
      const calls = handler.mock.calls.length;
      expect(source.update?.({ channel: key, units: "mbar" })).toBe(true);
      expect(source.value().data).toBeCloseTo(recordedValue() * 1_000, 5);
      expect(source.value().unit).toBe("mbar");
      expect(handler).toHaveBeenCalledTimes(calls);
    });

    it("should average the recorded numbers, then convert the average", async () => {
      const { source, push, recordedValue } = await setup("bar", {
        units: "kPa",
        rollingAverage: 2,
      });
      const before = recordedValue();
      await push();
      const mean = (before + recordedValue()) / 2;
      expect(source.value().data).toBeCloseTo(mean * 100, 5);
    });

    it("should start its average again when the unit of the samples changes", async () => {
      const { core, key, source, push, recordedValue } = await setup("bar", {
        units: "kPa",
        rollingAverage: 10,
      });
      await push();
      core.setUnit(key, "MPa");
      await push();
      expect(source.value().data).toBeCloseTo(recordedValue() * 1_000, 5);
    });
  });

  describe("channel points", () => {
    const WINDOW = TimeSpan.minutes(2);

    const create = (
      client: telem.Client | null,
      props: Partial<telem.ChannelPointsProps>,
    ): telem.SeriesSource => {
      const spec = telem.channelPoints({
        channel: 0,
        window: dynamicWindow(WINDOW),
        aggregation: "average",
        ...props,
      });
      const source = new telem.RemoteFactory(client, BREAKER).create(
        spec,
      ) as telem.SeriesSource;
      closers.push(() => source.cleanup?.());
      return source;
    };

    const settle = async (source: telem.SeriesSource, points: number): Promise<void> =>
      await expect
        .poll(() => source.value({ points }).status.variant, POLL)
        .toBe("success");

    it("should serve about its count of points for its window", async () => {
      const core = createCore();
      const { key } = core.data[0];
      const source = create(connect(core), { channel: key });
      expect(source.value({ points: 64 }).status.variant).toBe("loading");
      await settle(source, 64);
      const { data, time, end, aggregation } = source.value({ points: 64 });
      expect(data[1].length).toBeGreaterThanOrEqual(60);
      expect(data[1].length).toBeLessThanOrEqual(72);
      expect(time?.length).toBe(data[1].length);
      // Until a sample streams in, the end is exact to a point's span.
      const last = newest(core, key).timeRange.end;
      expect(end?.after(last)).toBe(false);
      expect(end?.after(last.sub(WINDOW.div(64)))).toBe(true);
      expect(aggregation).toBe("average");
    });

    it("should keep its points while those of a new count load", async () => {
      const core = createCore();
      const source = create(connect(core), { channel: core.data[0].key });
      await settle(source, 64);
      const before = source.value({ points: 64 }).data[1].length;
      expect(source.value({ points: 256 }).data[1].length).toBe(before);
      await expect
        .poll(() => source.value({ points: 256 }).data[1].length, POLL)
        .toBeGreaterThan(200);
    });

    it("should take a new window in place and refuse another channel", async () => {
      const core = createCore({ channels: 2 });
      const props = { channel: core.data[0].key, aggregation: "average" as const };
      const source = create(connect(core), props);
      await settle(source, 64);
      const window = dynamicWindow(TimeSpan.seconds(30));
      expect(source.update?.({ ...props, window })).toBe(true);
      expect(source.value({ points: 64 }).data[1].length).toBeGreaterThan(0);
      expect(source.update?.({ ...props, channel: core.data[1].key, window })).toBe(
        false,
      );
    });

    it("should notify as samples arrive", async () => {
      const core = createCore();
      const { key } = core.data[0];
      const source = create(connect(core), { channel: key });
      const changed = vi.fn();
      source.onChange(changed);
      await settle(source, 64);
      changed.mockClear();
      core.advance(TimeSpan.seconds(5));
      await expect
        .poll(() => source.value({ points: 64 }).end, POLL)
        .toEqual(newest(core, key).timeRange.end);
      expect(changed).toHaveBeenCalled();
    });

    describe("units", () => {
      const read = async (recorded: string, units: string) => {
        const core = createCore();
        const { key } = core.data[0];
        const stored = create(connect(core), { channel: key });
        await settle(stored, 64);
        core.setUnit(key, recorded);
        const source = create(connect(core), { channel: key, units });
        await settle(source, 64);
        const [plain, shown] = [stored, source].map(
          (s) => s.value({ points: 64 }).data,
        );
        return { plain, shown, value: source.value({ points: 64 }) };
      };

      it("should convert its points and their bounds", async () => {
        const { plain, shown } = await read("bar", "kPa");
        expect(shown[1].length).toBe(plain[1].length);
        expect(Number(shown[1].at(0))).toBeCloseTo(Number(plain[1].at(0)) * 100, 4);
        expect(shown[0].upper).toBeCloseTo(plain[0].upper * 100, 4);
        expect(shown[1].series[0].unit).toBe("kPa");
      });

      it("should leave out points whose unit does not convert", async () => {
        const { shown, value } = await read("psi", "°C");
        expect(shown[1].length).toBe(0);
        expect(value.time?.length).toBe(0);
        expect(value.status.variant).toBe("success");
      });

      it("should take a corrected label for points from before it", async () => {
        const core = createCore();
        const { key } = core.data[0];
        core.setUnit(key, "psi");
        const source = create(connect(core), { channel: key, units: "kPa" });
        await settle(source, 64);
        const before = source.value({ points: 64 }).data[0].upper;
        core.labelUnit(key, "kPa");
        const { upper } = source.value({ points: 64 }).data[0];
        expect(upper).toBeCloseTo(before / 6.894757293168361, 4);
      });

      it("should keep points with no unit, or with no unit asked", async () => {
        const unlabeled = await read("", "psi");
        expect(unlabeled.shown[1].length).toBe(unlabeled.plain[1].length);
        const asRecorded = await read("psi", "");
        expect(asRecorded.shown[1].length).toBe(asRecorded.plain[1].length);
      });
    });

    it("should return nothing when no channel is set", () => {
      const source = create(connect(createCore()), {});
      const { data, status } = source.value();
      expect(data[1].length).toBe(0);
      expect(status.variant).toBe("success");
    });
  });

  describe("ChannelData", () => {
    const create = (
      client: telem.Client | null,
      props: Partial<telem.ChannelDataProps>,
      options?: telem.CreateOptions,
    ): telem.ChannelData => {
      const source = new telem.ChannelData(
        client,
        { channel: 0, window: staticWindow(HOME), ...props },
        options,
        BREAKER,
      );
      closers.push(() => source.cleanup());
      return source;
    };

    const settle = async (
      source: telem.ChannelData,
      props?: telem.ValueProps,
    ): Promise<void> =>
      await expect.poll(() => source.value(props).status.variant, POLL).toBe("success");

    it("should take a label that changes between the retrieve and the watch of its channel", async () => {
      const core = createCore();
      const { key } = core.data[0];
      core.setUnit(key, "psi");
      const client = connect(core);
      const retrieve = client.channels.retrieve.bind(client.channels);
      vi.spyOn(client.channels, "retrieve").mockImplementation(async (ch) => {
        const found = await retrieve(ch);
        // The label lands before the source watches the channel, so no change of the
        // watch reports it.
        core.labelUnit(key, "kPa");
        return found;
      });
      const source = create(client, { channel: key });
      await settle(source);
      expect(source.value().labels).toEqual({ 1: "kPa" });
    });

    it("should give the text that the unit of its samples has now", async () => {
      const core = createCore();
      const { key } = core.data[0];
      core.setUnit(key, "psi");
      const source = create(connect(core), { channel: key });
      await settle(source);
      const handler = vi.fn();
      source.onChange(handler);
      core.labelUnit(key, "kPa");
      expect(handler).toHaveBeenCalledTimes(1);
      const { data, labels } = source.value();
      expect(data[1].series.map((s) => telem.unitOf(s, labels))).toContain("kPa");
      expect(data[1].series.map((s) => telem.unitOf(s))).not.toContain("kPa");
    });

    it("should report loading while a span between its series has not loaded", async () => {
      const home = new TimeRange(START, START.add(TimeSpan.hours(1)));
      const core = createCore({ now: home.end });
      const hole = new TimeRange(
        START.add(TimeSpan.minutes(25)),
        START.add(TimeSpan.minutes(35)),
      );
      const { promise: released, resolve: release } = Promise.withResolvers<void>();
      const client = connect(core, {
        readRemote: async (tr, keys, reduction) => {
          if (tr.overlapsWith(hole)) await released;
          return await core.readTimed(tr, keys, reduction);
        },
      });
      const props = { channel: core.data[0].key, window: staticWindow(home) };
      const x = create(client, { ...props, time: true });
      const y = create(client, props);
      // True when the source holds series before and after the hole, and none in it.
      const around = (source: telem.ChannelData): boolean => {
        const { series } = source.value().data[1];
        const before = series.some((s) => s.timeRange.end.beforeEq(hole.start));
        const after = series.some((s) => s.timeRange.start.afterEq(hole.end));
        return before && after && !series.some((s) => s.timeRange.overlapsWith(hole));
      };
      await expect.poll(() => around(y) && around(x), POLL).toBe(true);
      expect([x, y].map((s) => s.value().status.variant)).toEqual([
        "loading",
        "loading",
      ]);
      release();
      await Promise.all([settle(x), settle(y)]);
      expect(linesOf(x, y)).toBe(1);
    });

    it("should draw one line across a view between two samples", async () => {
      // One sample every 2 s, as the Core's metrics write them.
      const core = createCore({ rate: Rate.hz(0.5) });
      const client = connect(core);
      const props = { channel: core.data[0].key, window: staticWindow(HOME) };
      const x = create(client, { ...props, time: true });
      const y = create(client, props);
      const at = (i: number): TimeStamp => START.add(TimeSpan.seconds(2 * i));
      const between = {
        bounds: {
          lower: ns(at(100).add(TimeSpan.milliseconds(500))),
          upper: ns(at(100).add(TimeSpan.milliseconds(1500))),
        },
        points: 1000,
      };
      await expect
        .poll(() => Array.from(x.value(between).data[1], Number), POLL)
        .toEqual([ns(at(100)), ns(at(101))]);
      await expect.poll(() => y.value(between).data[1].length, POLL).toBe(2);
      expect(linesOf(x, y)).toBe(1);
    });

    // Counts the reductions of every read the Core serves.
    const connectCounting = (core: SyntheticCore) => {
      const reductions: Array<Reduction | undefined> = [];
      const client = connect(core, {
        readRemote: async (tr, keys, reduction) => {
          reductions.push(reduction);
          return await core.readTimed(tr, keys, reduction);
        },
      });
      return { client, reductions };
    };

    const view = (start: TimeSpan, end: TimeSpan, points = 1000): telem.ValueProps => ({
      bounds: { lower: ns(START.add(start)), upper: ns(START.add(end)) },
      points,
    });

    it("should return nothing when no channel is set", () => {
      const source = create(connect(createCore()), {});
      const { data, status } = source.value();
      expect(data[0]).toEqual(bounds.INVALID);
      expect(data[1]).toHaveLength(0);
      expect(status.variant).toBe("success");
    });

    it("should draw the home view reduced to about its points", async () => {
      const core = createCore();
      const { client, reductions } = connectCounting(core);
      const y = create(client, { channel: core.data[0].key });
      expect(y.value().status.variant).toBe("loading");
      await settle(y);
      const [, series] = y.value().data;
      expect(series.series.every((s) => s.alignmentMultiple > 1n)).toBe(true);
      // A tile's point limit rounds up to a power of two, so the line draws 1 to 2
      // times its 1000 points.
      expect(series.length).toBeGreaterThan(1000);
      expect(series.length).toBeLessThan(2000);
      expect(series.series[0].timeRange.start).toEqual(START);
      expect(
        series.series.at(-1)?.timeRange.end.afterEq(HOME.end.sub(RATE.period)),
      ).toBe(true);
      expect(reductions.every((r) => r?.variant === "limit")).toBe(true);
    });

    it("should draw a zoomed view at full resolution", async () => {
      const core = createCore();
      const y = create(connect(core), { channel: core.data[0].key });
      await settle(y);
      const zoomed = view(TimeSpan.seconds(60), TimeSpan.seconds(65));
      y.value(zoomed);
      await expect
        .poll(() => {
          const { data, status } = y.value(zoomed);
          return (
            status.variant === "success" &&
            data[1].series.every((s) => s.alignmentMultiple === 1n)
          );
        }, POLL)
        .toBe(true);
      const [, series] = y.value(zoomed).data;
      const span = new TimeRange(
        START.add(TimeSpan.seconds(60)),
        START.add(TimeSpan.seconds(65)),
      );
      expect(series.series.some((s) => s.timeRange.overlapsWith(span))).toBe(true);
      expect(series.length).toBeGreaterThanOrEqual(500);
    });

    it("should draw a zoom out from the samples it holds before the zoom settles", async () => {
      const core = createCore();
      const { client, reductions } = connectCounting(core);
      const y = create(client, { channel: core.data[0].key });
      await settle(y);
      const zoomed = view(TimeSpan.seconds(60), TimeSpan.seconds(65));
      await expect
        .poll(() => {
          const { data, status } = y.value(zoomed);
          return (
            status.variant === "success" &&
            data[1].series.every((s) => s.alignmentMultiple === 1n)
          );
        }, POLL)
        .toBe(true);
      const reads = reductions.length;
      const { bounds: home } = view(TimeSpan.ZERO, HOME.span);
      const [, series] = y.value({ bounds: home }).data;
      expect(series.series[0].timeRange.start).toEqual(START);
      expect(
        series.series.at(-1)?.timeRange.end.afterEq(HOME.end.sub(RATE.period)),
      ).toBe(true);
      await sleep.sleep(TimeSpan.milliseconds(50));
      expect(reductions).toHaveLength(reads);
    });

    it("should read nothing for bounds given without points", async () => {
      const core = createCore();
      const { client, reductions } = connectCounting(core);
      const y = create(client, { channel: core.data[0].key });
      const { bounds: home } = view(TimeSpan.ZERO, HOME.span);
      // The line reads again on every change while its zoom settles.
      const stop = y.onChange(() => y.value({ bounds: home }));
      y.value({ bounds: home });
      await sleep.sleep(TimeSpan.milliseconds(50));
      stop();
      expect(reductions).toHaveLength(0);
      await settle(y, { bounds: home, points: 1000 });
      expect(reductions.length).toBeGreaterThan(0);
    });

    it("should release the series a new view no longer draws", async () => {
      const core = createCore();
      const y = create(connect(core), { channel: core.data[0].key });
      await settle(y);
      const home = y.value().data[1].series;
      expect(home.every((s) => s.refCount === 1)).toBe(true);
      const zoomed = view(TimeSpan.seconds(60), TimeSpan.seconds(65));
      await expect
        .poll(() => y.value(zoomed).data[1].series.some((s) => home.includes(s)), POLL)
        .toBe(false);
      expect(home.every((s) => s.refCount === 0)).toBe(true);
      expect(y.value(zoomed).data[1].series.every((s) => s.refCount === 1)).toBe(true);
    });

    it("should hold the time of the series it draws until a new view replaces it", async () => {
      const core = createCore();
      const y = create(connect(core), { channel: core.data[0].key });
      await settle(y);
      const home = y.value().time!.series;
      expect(home.every((s) => s.refCount === 1)).toBe(true);
      const zoomed = view(TimeSpan.seconds(60), TimeSpan.seconds(65));
      await expect
        .poll(() => y.value(zoomed).time!.series.some((s) => home.includes(s)), POLL)
        .toBe(false);
      expect(home.every((s) => s.refCount === 0)).toBe(true);
      const drawn = y.value(zoomed).time!.series;
      expect(drawn.every((s) => s.refCount === 1)).toBe(true);
      y.cleanup();
      expect(drawn.every((s) => s.refCount === 0)).toBe(true);
    });

    it("should bound an average line by min_max samples of its home view", async () => {
      const core = createCore();
      const y = create(connect(core), {
        channel: core.data[0].key,
        aggregation: "average",
      });
      await settle(y);
      // The Core's min_max groups span each value plus and minus one.
      expect(y.value().data[0].upper).toBeCloseTo(1, 1);
      // The draw bounds the line until the min_max samples load.
      expect(y.value({ extremesKept: true }).data[0].upper).toBeCloseTo(1, 1);
      await expect
        .poll(() => y.value({ extremesKept: true }).data[0].upper, POLL)
        .toBeGreaterThan(1.5);
      const [kept, series] = y.value({ extremesKept: true }).data;
      expect(kept.upper).toBeCloseTo(2, 1);
      expect(kept.lower).toBeCloseTo(-2, 1);
      expect(series).not.toBe(y.value().data[1]);
    });

    it("should report the worse status of its draw and bounds reads", async () => {
      const core = createCore();
      const statuses: cstatus.Crude[] = [];
      const client = connect(core, {
        readRemote: async (tr, keys, reduction) => {
          if (reduction?.variant === "limit" && reduction.aggregation === "min_max")
            throw new ValidationError("min_max reads are down");
          return await core.readTimed(tr, keys, reduction);
        },
      });
      const y = create(
        client,
        { channel: core.data[0].key, aggregation: "average" },
        { onStatusChange: (s) => statuses.push(s) },
      );
      await settle(y);
      await expect
        .poll(() => y.value({ extremesKept: true }).status.variant, POLL)
        .toBe("error");
      expect(y.value().status).toMatchObject({
        message: "Failed to read channel data",
        description: "min_max reads are down",
      });
      expect(statuses).toHaveLength(1);
      expect(statuses[0]).toMatchObject({ variant: "error" });
    });

    it("should bound a line by its draw while reopened bounds load", async () => {
      const core = createCore();
      const y = create(connect(core), {
        channel: core.data[0].key,
        aggregation: "average",
      });
      const b = { extremesKept: true };
      const draw = { points: 1000 };
      await settle(y, draw);
      await expect.poll(() => y.value(b).data[0].upper, POLL).toBeGreaterThan(1.5);
      // Draws with no bounds read between them close the bounds.
      y.value(draw);
      y.value(draw);
      const { data, status } = y.value(b);
      expect(status.variant).toBe("success");
      expect(data[0].upper).toBeCloseTo(1, 1);
      await expect.poll(() => y.value(b).data[0].upper, POLL).toBeGreaterThan(1.5);
    });

    it("should send each subscription only the requests that change", async () => {
      const core = createCore();
      const client = connect(core);
      const subscribe = vi.spyOn(client.feed, "subscribe");
      const y = create(client, { channel: core.data[0].key, aggregation: "average" });
      const draw = { points: 1000 };
      const b = { extremesKept: true };
      await settle(y, draw);
      y.value(b);
      const updates = subscribe.mock.results.map(({ value }) =>
        vi.spyOn(value as framer.Subscription, "update"),
      );
      const counts = () => updates.map((u) => u.mock.calls.length);
      y.value(b);
      y.value(draw);
      expect(counts()).toEqual([0, 0]);
      y.value({ ...b, points: 500 });
      y.value(view(TimeSpan.seconds(60), TimeSpan.seconds(65)));
      expect(counts()).toEqual([1, 1]);
    });

    it("should close bounds that no read used since the last draw", async () => {
      const core = createCore();
      const client = connect(core, {
        readRemote: async (tr, keys, reduction) => {
          if (reduction?.variant === "limit" && reduction.aggregation === "min_max")
            throw new ValidationError("min_max reads are down");
          return await core.readTimed(tr, keys, reduction);
        },
      });
      const y = create(client, { channel: core.data[0].key, aggregation: "average" });
      await settle(y);
      const readBounds = () => y.value({ extremesKept: true }).status.variant;
      await expect.poll(readBounds, POLL).toBe("error");
      const draw = { points: 1000 };
      expect(y.value(draw).status.variant).toBe("error");
      expect(y.value(draw).status.variant).toBe("success");
      await expect.poll(readBounds, POLL).toBe("error");
    });

    it("should report the cache's error for the time of a virtual channel", async () => {
      const core = createCore({ derived: true });
      const x = create(connect(core), {
        channel: core.virtual!.key,
        time: true,
      });
      await expect.poll(() => x.value().status.variant, POLL).toBe("error");
      expect(x.value().status).toMatchObject({
        message: "Failed to read channel data",
        description: "Virtual channel virtual has no samples to draw",
      });
    });

    describe("look-back", () => {
      const at = (seconds: number): TimeStamp => START.add(TimeSpan.seconds(seconds));
      const DRAW = { points: 100, lookBack: 17 };

      // Returns the stamp of the source's first served sample.
      const firstOf = (source: telem.ChannelData): bigint =>
        source.value().time!.series[0].data[0] as bigint;

      // Returns the source's look-back once it serves the one for its settled draw.
      const lookBackOf = async (source: telem.ChannelData): Promise<telem.LookBack> => {
        await settle(source, DRAW);
        await expect
          .poll(
            () => source.value(DRAW).lookBack?.end.valueOf() === firstOf(source),
            POLL,
          )
          .toBe(true);
        return source.value(DRAW).lookBack!;
      };

      // Returns the values the Core stores of the key's count samples before stamp.
      const storedBefore = (core: SyntheticCore, stamp: bigint): number[] => {
        const key = core.data[0].key;
        const tr = new TimeRange(TimeStamp.MIN, new TimeStamp(stamp));
        return Array.from(core.readLatest([key], 17, tr).get(key), Number);
      };

      it("should serve the samples before the draw's first sample", async () => {
        const core = createCore();
        const source = create(connect(core), {
          channel: core.data[0].key,
          window: staticWindow(new TimeRange(at(5), at(10))),
        });
        const { data, time, end } = await lookBackOf(source);
        const first = firstOf(source);
        expect(Array.from(data, Number)).toEqual(storedBefore(core, first));
        expect(time.length).toBe(17);
        expect(time.at(-1, true)).toBeLessThan(first);
        expect(end.valueOf()).toBe(first);
      });

      it("should read the look-back again when the draw's first sample moves", async () => {
        const core = createCore();
        const props = { channel: core.data[0].key };
        const source = create(connect(core), {
          ...props,
          window: staticWindow(new TimeRange(at(5), at(10))),
        });
        const before = await lookBackOf(source);
        source.update({
          ...props,
          window: staticWindow(new TimeRange(at(20), at(25))),
        });
        await expect
          .poll(() => source.value(DRAW).lookBack?.time.at(-1, true), POLL)
          .not.toBe(before.time.at(-1, true));
        const { data } = await lookBackOf(source);
        expect(Array.from(data, Number)).toEqual(storedBefore(core, firstOf(source)));
      });

      it("should keep the last look-back until the read for a moved first sample lands", async () => {
        const core = createCore();
        let held = false;
        const { promise: released, resolve: release } = Promise.withResolvers<void>();
        const client = connect(core, {
          readLatest: async (keys, count, tr) => {
            if (held) await released;
            return await core.readLatestTimed(keys, count, tr);
          },
        });
        const props = { channel: core.data[0].key };
        const source = create(client, {
          ...props,
          window: staticWindow(new TimeRange(at(5), at(10))),
        });
        const before = await lookBackOf(source);
        const beforeSeries = [...before.data.series, ...before.time.series];
        held = true;
        source.update({
          ...props,
          window: staticWindow(new TimeRange(at(20), at(25))),
        });
        await settle(source, DRAW);
        expect(firstOf(source)).toBeGreaterThanOrEqual(at(20).valueOf());
        expect(source.value(DRAW).lookBack).toBe(before);
        release();
        const { data } = await lookBackOf(source);
        expect(Array.from(data, Number)).toEqual(storedBefore(core, firstOf(source)));
        expect(beforeSeries.every((s) => s.refCount === 0)).toBe(true);
      });

      it("should close the look-back at a draw that does not ask for it", async () => {
        const core = createCore();
        const client = connect(core);
        const subscribe = vi.spyOn(client.feed, "subscribe");
        const source = create(client, {
          channel: core.data[0].key,
          window: staticWindow(new TimeRange(at(5), at(10))),
        });
        const { data, time } = await lookBackOf(source);
        const held = [...data.series, ...time.series];
        const index = subscribe.mock.calls.findIndex(
          ([request]) => request.limit.variant === "latest",
        );
        const close = vi.spyOn(subscribe.mock.results[index].value, "close");
        source.value(DRAW);
        expect(close).not.toHaveBeenCalled();
        expect(held.every((s) => s.refCount === 1)).toBe(true);
        source.value({ points: 100 });
        expect(close).toHaveBeenCalledOnce();
        expect(held.every((s) => s.refCount === 0)).toBe(true);
      });
    });

    describe("x channel", () => {
      // Returns a line on b whose x channel is x, once its first draw lands.
      const draw = async (
        core: SyntheticCore,
        client: telem.Client,
        xChannel: channel.Key,
      ): Promise<telem.ChannelData> => {
        const source = create(client, { channel: core.data[1].key, xChannel });
        await settle(source);
        return source;
      };

      // Gives the first data channel timestamps that another clock times, as a device
      // that sends its own time does.
      const createDeviceTime = (): [SyntheticCore, channel.Key] => {
        const core = createCore({ channels: 2 });
        const { key } = core.data[0];
        core.retype(key, DataType.TIMESTAMP);
        const { retrieve } = core.channels;
        core.channels.retrieve = async (k) => {
          const ch = await retrieve(k);
          if (ch.key === key) Object.assign(ch, { dataType: DataType.TIMESTAMP });
          return ch;
        };
        return [core, key];
      };

      it("should draw xy against a channel of numbers", async () => {
        const core = createCore({ channels: 2 });
        const source = await draw(core, connect(core), core.data[0].key);
        expect(source.value().aggregation).toBe("decimate");
      });

      it("should draw xy against a device time without a read of it", async () => {
        const [core, time] = createDeviceTime();
        const client = connect(core);
        const subscribe = vi.spyOn(client.feed, "subscribe");
        const source = await draw(core, client, time);
        expect(source.value().aggregation).toBe("decimate");
        expect(subscribe.mock.calls.some(([r]) => r.keys.includes(time))).toBe(false);
      });
    });

    it("should report no stamps for a channel with no samples", async () => {
      const core = createCore({ start: NOW });
      const source = create(connect(core), { channel: core.index.key });
      await settle(source);
      expect(source.value().stamps).toBe(false);
    });

    it("should report only time and the samples of a clock as stamps", async () => {
      const core = createCore({ channels: 2 });
      const client = connect(core);
      const [a, b] = core.data.map((c) => c.key);
      const time = create(client, { channel: a, time: true });
      const data = create(client, { channel: a });
      const xy = create(client, { channel: b, xChannel: a });
      const clock = create(client, { channel: core.index.key });
      await Promise.all([time, data, xy, clock].map(async (s) => await settle(s)));
      expect([time, data, xy, clock].map((s) => s.value().stamps)).toEqual([
        true,
        false,
        false,
        true,
      ]);
    });

    it("should draw an xy line's home view with decimate at every zoom", async () => {
      const core = createCore({ channels: 2 });
      const [x, y] = core.data.map((c) => c.key);
      const { client, reductions } = connectCounting(core);
      const source = create(client, { channel: y, xChannel: x });
      const home = view(TimeSpan.ZERO, TimeSpan.minutes(10));
      await settle(source, home);
      expect(source.value(home).aggregation).toBe("decimate");
      const [b, series] = source.value(home).data;
      expect(b).toEqual(series.bounds);
      const zoomed = view(TimeSpan.seconds(60), TimeSpan.seconds(65));
      expect(source.value(zoomed).data[1].series).toEqual(series.series);
      expect(source.value({ extremesKept: true }).data[1].series).toEqual(
        series.series,
      );
      expect(reductions.length).toBeGreaterThan(0);
      expect(
        reductions.every((r) => r?.variant === "limit" && r.aggregation === "decimate"),
      ).toBe(true);
    });

    it("should draw a live xy line's history with decimate", async () => {
      const core = createCore({ channels: 2 });
      const [x, y] = core.data.map((c) => c.key);
      const { client, reductions } = connectCounting(core);
      const source = create(client, {
        channel: y,
        xChannel: x,
        window: dynamicWindow(TimeSpan.minutes(5)),
      });
      await settle(source);
      const [, series] = source.value().data;
      expect(series.series.at(-1)?.timeRange.end).toEqual(
        newest(core, y).timeRange.end,
      );
      const reduced = reductions.filter((r) => r != null);
      expect(reduced.length).toBeGreaterThan(0);
      expect(
        reduced.every((r) => r.variant === "limit" && r.aggregation === "decimate"),
      ).toBe(true);
    });

    it("should draw tiles before a live window and raw samples in it", async () => {
      const core = createCore();
      const { key } = core.data[0];
      const y = create(connect(core), {
        channel: key,
        window: dynamicWindow(TimeSpan.minutes(2)),
      });
      const zoomedOut = view(TimeSpan.minutes(2), TimeSpan.minutes(10));
      await settle(y, zoomedOut);
      const drawn = (): Series[] => y.value(zoomedOut).data[1].series;
      expect(drawn().some((s) => s.alignmentMultiple > 1n)).toBe(true);
      expect(drawn().at(-1)?.alignmentMultiple).toBe(1n);
      const last = (): unknown => y.value(zoomedOut).data[1].at(-1);
      expect(last()).toBe(newest(core, key).at(-1));
      core.advance(TimeSpan.seconds(1));
      await expect.poll(last, POLL).toBe(newest(core, key).at(-1));
    });

    it("should read the value bounds of a static window across its view", async () => {
      const core = createCore();
      const client = connect(core);
      const subscribe = vi.spyOn(client.feed, "subscribe");
      const y = create(client, { channel: core.data[0].key, aggregation: "average" });
      await settle(y);
      const lower = ns(START);
      const upper = ns(HOME.end) + ns(new TimeStamp(TimeSpan.minutes(1)));
      y.value({ extremesKept: true, bounds: { lower, upper } });
      const kept = subscribe.mock.calls
        .map(([request]) => request.limit)
        .filter((limit) => limit.variant === "plot" && limit.extremesKept === true);
      expect(kept).toEqual([
        expect.objectContaining({ view: new TimeRange(BigInt(lower), BigInt(upper)) }),
      ]);
    });

    it("should bound the time of a static window by its home view", async () => {
      const core = createCore();
      const x = create(connect(core), {
        channel: core.data[0].key,
        time: true,
      });
      await settle(x);
      expect(x.value().data[0]).toEqual(HOME.numericBounds);
      expect(x.value().edge).toBeUndefined();
    });

    describe("static window that streams", () => {
      // A running range: it started a minute after the Core's first sample, and has no
      // end.
      const FROM = START.add(TimeSpan.minutes(1));
      const OPEN = staticWindow(new TimeRange(FROM, TimeStamp.MAX));

      it("should end its bounds at the newest sample and keep its start", async () => {
        const core = createCore({ end: START.add(TimeSpan.minutes(5)) });
        const { key } = core.data[0];
        const x = create(connect(core), {
          channel: key,
          time: true,
          window: OPEN,
        });
        await settle(x);
        expect(x.value().data[0]).toEqual({
          lower: ns(FROM),
          upper: ns(newest(core, key).timeRange.end),
        });
        expect(x.value().edge).toBe("growing");
      });

      it("should grow its bounds as samples arrive", async () => {
        const core = createCore();
        const { key } = core.data[0];
        const x = create(connect(core), {
          channel: key,
          time: true,
          window: OPEN,
        });
        await settle(x);
        core.advance(TimeSpan.seconds(1));
        const upper = ns(newest(core, key).timeRange.end);
        await expect.poll(() => x.value().data[0].upper, POLL).toBe(upper);
        expect(x.value().data[0].lower).toBe(ns(FROM));
      });

      it("should read its value bounds across the view it is passed", async () => {
        const core = createCore();
        const client = connect(core);
        const subscribe = vi.spyOn(client.feed, "subscribe");
        const { key } = core.data[0];
        const y = create(client, {
          channel: key,
          window: OPEN,
          aggregation: "average",
        });
        await settle(y);
        const upper = ns(newest(core, key).timeRange.end);
        const lower = upper - ns(new TimeStamp(TimeSpan.seconds(30)));
        y.value({ extremesKept: true, bounds: { lower, upper } });
        const kept = subscribe.mock.calls
          .map(([request]) => request.limit)
          .filter((limit) => limit.variant === "plot" && limit.extremesKept === true);
        expect(kept).toEqual([
          expect.objectContaining({
            view: new TimeRange(BigInt(lower), BigInt(upper)),
          }),
        ]);
      });

      it("should draw only the tiles inside the span it is passed", async () => {
        const core = createCore();
        const client = connect(core);
        const subscribe = vi.spyOn(client.feed, "subscribe");
        const y = create(client, { channel: core.data[0].key, window: OPEN });
        const lower = ns(FROM);
        const upper = lower + ns(new TimeStamp(TimeSpan.minutes(1)));
        await expect
          .poll(() => {
            y.value({
              bounds: { lower, upper },
              points: 100,
              span: { lower, upper: Infinity },
            });
            return subscribe.mock.calls.length;
          }, POLL)
          .toBeGreaterThan(0);
        expect(subscribe.mock.calls[0][0].limit).toEqual(
          expect.objectContaining({
            bound: new TimeRange(BigInt(lower), TimeStamp.MAX),
          }),
        );
      });

      it("should have no bounds for a range that has not started", async () => {
        const core = createCore();
        const x = create(connect(core), {
          channel: core.data[0].key,
          time: true,
          window: staticWindow(new TimeRange(TimeStamp.MAX, TimeStamp.MAX)),
        });
        await settle(x);
        expect(x.value().data[0]).toEqual(bounds.INVALID);
      });

      it("should end its bounds at the newest sample before a planned end", async () => {
        const core = createCore();
        const { key } = core.data[0];
        const end = NOW.add(TimeSpan.hours(1));
        const x = create(connect(core), {
          channel: key,
          time: true,
          window: staticWindow(new TimeRange(FROM, end)),
        });
        await settle(x);
        expect(x.value().data[0]).toEqual({
          lower: ns(FROM),
          upper: ns(newest(core, key).timeRange.end),
        });
      });
    });

    describe("update", () => {
      const SHORT = new TimeRange(START, START.add(TimeSpan.minutes(5)));

      it("should keep its samples while those of a new window load", async () => {
        const core = createCore();
        const props = { channel: core.data[0].key, time: true };
        const x = create(connect(core), props);
        await settle(x);
        expect(x.update({ ...props, window: staticWindow(SHORT) })).toBe(true);
        const { data } = x.value();
        expect(data[0]).toEqual(SHORT.numericBounds);
        expect(data[1].length).toBeGreaterThan(0);
      });

      it("should draw the samples of its new window", async () => {
        const core = createCore();
        const props = { channel: core.data[0].key, time: true };
        const x = create(connect(core), props);
        await settle(x);
        x.update({ ...props, window: staticWindow(SHORT) });
        await expect
          .poll(() => x.value({ points: 100 }).data[1].bounds.upper, POLL)
          .toBeLessThanOrEqual(ns(SHORT.end));
      });

      it("should keep its samples when a live window stops", async () => {
        const core = createCore();
        const props = { channel: core.data[0].key, time: true };
        const x = create(connect(core), {
          ...props,
          window: dynamicWindow(TimeSpan.minutes(1)),
        });
        await settle(x);
        expect(x.value().edge).toBe("rolling");
        const stopped = new TimeRange(core.now().sub(TimeSpan.minutes(1)), core.now());
        expect(x.update({ ...props, window: staticWindow(stopped) })).toBe(true);
        // The window still streams until its end passes the commit point.
        const { data, edge } = x.value();
        expect(edge).toBe("growing");
        expect(data[0]).toEqual({
          lower: ns(stopped.start),
          upper: ns(newest(core, props.channel).timeRange.end),
        });
        expect(data[1].length).toBeGreaterThan(0);
      });

      it("should keep its samples while those of a new aggregation load", async () => {
        const core = createCore();
        const props = {
          channel: core.data[0].key,
          window: staticWindow(HOME),
          aggregation: "average" as const,
        };
        const y = create(connect(core), props);
        await settle(y);
        // The Core's min_max groups span each value plus and minus one.
        expect(y.value().data[0].upper).toBeCloseTo(1, 1);
        expect(y.update({ ...props, aggregation: "min_max" })).toBe(true);
        const { data, aggregation } = y.value();
        expect(aggregation).toBe("min_max");
        expect(data[1].length).toBeGreaterThan(0);
        await expect.poll(() => y.value().data[0].upper, POLL).toBeGreaterThan(1.5);
      });

      it("should not take props that draw another channel", () => {
        const core = createCore();
        const x = create(connect(core), { channel: core.data[0].key });
        expect(x.update({ channel: core.index.key, window: staticWindow(HOME) })).toBe(
          false,
        );
      });
    });

    it("should bound the time of a live window by the span before its newest sample", async () => {
      const core = createCore();
      const { key } = core.data[0];
      const span = TimeSpan.seconds(10);
      const x = create(connect(core), {
        channel: key,
        time: true,
        window: dynamicWindow(span),
      });
      await settle(x);
      const upper = ns(newest(core, key).timeRange.end);
      expect(x.value().data[0]).toEqual({
        lower: upper - ns(new TimeStamp(span)),
        upper,
      });
      core.advance(TimeSpan.seconds(1));
      const next = ns(newest(core, key).timeRange.end);
      await expect.poll(() => x.value().data[0].upper, POLL).toBe(next);
    });

    describe("live line whose samples stopped", () => {
      const END = START.add(TimeSpan.minutes(5));
      const SPAN = TimeSpan.seconds(10);

      const createLine = (
        core: SyntheticCore,
      ): [telem.ChannelData, telem.ChannelData] => {
        const client = connect(core);
        const props = { channel: core.data[0].key, window: dynamicWindow(SPAN) };
        return [create(client, { ...props, time: true }), create(client, props)];
      };

      it("should end its bounds at the newest stored sample as the clock moves", async () => {
        const core = createCore({ end: END });
        const [x] = createLine(core);
        await settle(x);
        const upper = ns(newest(core, core.data[0].key).timeRange.end);
        const expected = { lower: upper - ns(new TimeStamp(SPAN)), upper };
        expect(x.value().data[0]).toEqual(expected);
        expect(x.value().edge).toBe("rolling");
        core.advance(TimeSpan.minutes(1));
        await sleep.sleep(TimeSpan.milliseconds(50));
        expect(x.value().data[0]).toEqual(expected);
      });

      it("should have no bounds when its channel stores no samples", async () => {
        const [x] = createLine(createCore({ end: START }));
        await settle(x);
        expect(x.value().data[0]).toEqual(bounds.INVALID);
      });

      it("should read its value bounds across the view it is passed", async () => {
        const core = createCore({ end: END });
        const [x, y] = createLine(core);
        await settle(x);
        await settle(y);
        expect(y.value().edge).toBeUndefined();
        const { upper } = x.value().data[0];
        const shown: telem.ValueProps = {
          extremesKept: true,
          bounds: { lower: upper - ns(new TimeStamp(SPAN)), upper },
        };
        await expect.poll(() => y.value(shown).data[1].length, POLL).toBeGreaterThan(0);
        expect(bounds.isFinite(y.value(shown).data[0])).toBe(true);
      });
    });

    it("should release its series and stop notifying on cleanup", async () => {
      const core = createCore();
      const client = connect(core);
      const props = {
        channel: core.data[0].key,
        window: dynamicWindow(TimeSpan.minutes(1)),
      };
      const y = create(client, props);
      const witness = create(client, props);
      await settle(y);
      await settle(witness);
      // The witness draws some of the same series, so each holds a reference too.
      const drawn = y.value().data[1].series;
      const counts = drawn.map((s) => s.refCount);
      const handler = vi.fn();
      y.onChange(handler);
      y.cleanup();
      expect(drawn.map((s) => s.refCount)).toEqual(counts.map((n) => n - 1));
      core.advance(TimeSpan.seconds(1));
      // The witness shares the stream, so the samples reached every subscription.
      await expect
        .poll(() => witness.value().data[1].at(-1), POLL)
        .toBe(newest(core, props.channel).at(-1));
      expect(handler).not.toHaveBeenCalled();
    });

    // Returns the client with its channel retrievals run through retrieve.
    const withRetrieve = (
      client: telem.Client,
      retrieve: telem.Client["channels"]["retrieve"],
    ): telem.Client => ({ ...client, channels: { ...client.channels, retrieve } });

    it("should retry a channel retrieval that fails to connect", async () => {
      const core = createCore();
      const client = connect(core);
      let failures = 2;
      const flaky = withRetrieve(client, async (ch) => {
        if (failures-- > 0) throw new Error("connection refused");
        return await client.channels.retrieve(ch);
      });
      const statuses: cstatus.Crude[] = [];
      const y = create(
        flaky,
        { channel: core.data[0].key },
        { onStatusChange: (s) => statuses.push(s) },
      );
      await settle(y);
      expect(statuses).toHaveLength(1);
      expect(statuses[0]).toMatchObject({
        variant: "error",
        message: "Failed to read channel data",
        description: "Connection refused",
      });
    });

    it("should notify when a retry finds the channel deleted", async () => {
      const client = connect(createCore());
      let failures = 1;
      const flaky = withRetrieve(client, async () => {
        if (failures-- > 0) throw new Error("connection refused");
        throw new NotFoundError("channels not found matching [1]");
      });
      const y = create(flaky, { channel: 1 });
      // A line reads its status again only when the source notifies.
      let notified: cstatus.Status | undefined;
      y.onChange(() => (notified = y.value().status));
      y.value();
      await expect.poll(() => notified, POLL).toBe(telem.DELETED_STATUS);
    });

    it("should drop a channel retrieval that lands after cleanup", async () => {
      const core = createCore();
      const client = connect(core);
      const { promise: released, resolve: release } = Promise.withResolvers<void>();
      let [started, landed] = [false, false];
      const gated = withRetrieve(client, async (ch) => {
        started = true;
        await released;
        const retrieved = await client.channels.retrieve(ch);
        landed = true;
        return retrieved;
      });
      const y = create(gated, { channel: core.data[0].key });
      const handler = vi.fn();
      y.onChange(handler);
      y.value();
      await expect.poll(() => started, POLL).toBe(true);
      y.cleanup();
      release();
      await expect.poll(() => landed, POLL).toBe(true);
      expect(handler).not.toHaveBeenCalled();
    });

    it("should drop a live channel that the Core deletes between its retrieve and its watch", async () => {
      const core = createCore();
      const { key } = core.data[0];
      const statuses: cstatus.Crude[] = [];
      const client = connect(core);
      const retrieve = client.channels.retrieve.bind(client.channels);
      vi.spyOn(client.channels, "retrieve").mockImplementation(async (ch) => {
        const found = await retrieve(ch);
        // The delete lands before the source watches the channel, so no change of
        // the watch reports it.
        core.delete(key);
        return found;
      });
      const y = create(
        client,
        { channel: key, window: dynamicWindow(TimeSpan.minutes(1)) },
        { onStatusChange: (s) => statuses.push(s) },
      );
      await expect.poll(() => y.value().status, POLL).toBe(telem.DELETED_STATUS);
      core.advance(TimeSpan.seconds(1));
      expect(y.value().data[1].series).toEqual([]);
      expect(statuses).toEqual([]);
    });

    it("should drop the samples of a channel deleted while it draws, and post nothing", async () => {
      const core = createCore();
      const { key } = core.data[0];
      const statuses: cstatus.Crude[] = [];
      const client = connect(core);
      const retrieve = vi.spyOn(client.channels, "retrieve");
      const y = create(
        client,
        { channel: key, window: dynamicWindow(TimeSpan.minutes(1)) },
        { onStatusChange: (s) => statuses.push(s) },
      );
      await settle(y);
      const drawn = y.value().data[1].series;
      expect(drawn.length).toBeGreaterThan(0);
      const counts = drawn.map((s) => s.refCount);
      const notified = vi.fn();
      y.onChange(notified);
      core.delete(key);
      expect(notified).toHaveBeenCalled();
      expect(drawn.map((s) => s.refCount)).toEqual(counts.map((n) => n - 1));
      const { data, status } = y.value();
      expect(status).toBe(telem.DELETED_STATUS);
      expect(data[1].series).toEqual([]);
      core.advance(TimeSpan.seconds(1));
      expect(y.value().data[1].series).toEqual([]);
      expect(statuses).toEqual([]);
      // A deleted channel never comes back, so the source does not retrieve it again.
      expect(retrieve).toHaveBeenCalledTimes(1);
    });

    it("should report a channel as deleted when a read finds it gone, and post nothing", async () => {
      const core = createCore();
      const { key } = core.data[0];
      const statuses: cstatus.Crude[] = [];
      const client = connect(core, {
        readRemote: async () => {
          throw new NotFoundError(`channels not found matching [${key}]`);
        },
      });
      const y = create(
        client,
        { channel: key },
        { onStatusChange: (s) => statuses.push(s) },
      );
      await expect.poll(() => y.value().status, POLL).toBe(telem.DELETED_STATUS);
      expect(y.value().data[1].series).toEqual([]);
      expect(statuses).toEqual([]);
    });

    it("should report a deleted channel, post nothing, and park", async () => {
      const statuses: cstatus.Crude[] = [];
      const client = connect(createCore());
      const retrieve = vi.spyOn(client.channels, "retrieve");
      const y = create(
        client,
        { channel: 999 },
        { onStatusChange: (s) => statuses.push(s) },
      );
      await expect.poll(() => y.value().status, POLL).toBe(telem.DELETED_STATUS);
      expect(statuses).toEqual([]);
      y.value();
      expect(retrieve).toHaveBeenCalledTimes(1);
    });
  });

  // A line pairs x and y by alignment, and the Core streams a sample with an alignment
  // that never pairs with the one it reads back.
  describe("look-back with a Core", () => {
    it("should time each sample of a two-clock calculation before the draw", async () => {
      const client = createTestClient();
      const start = TimeStamp.now().sub(TimeSpan.seconds(100));
      const at = (i: number): TimeStamp => start.add(TimeSpan.milliseconds(100 * i));
      const samples = Array.from({ length: 400 }, (_, i) => i);
      const names = [uniqueName("a"), uniqueName("b")];
      for (const name of names) {
        const data = await client.channels.create({ name, dataType: DataType.FLOAT64 });
        await client.write(start, {
          time: samples.map(at),
          [data.key]: samples,
        });
      }
      const output = await newCalculatedChannel(client, `return ${names.join(" + ")}`);
      const feed = client.openFeed(OPTIONS);
      closers.push(async () => await feed.close());
      const source = new telem.RemoteFactory({
        feed,
        channels: client.channels,
        timesWithData: async (tr, key) => await client.timesWithData(tr, key),
        now: () => TimeStamp.now(),
      }).create(
        telem.channelData({
          channel: output.key,
          window: staticWindow(new TimeRange(at(200), at(300))),
          time: true,
        }),
      ) as telem.ChannelData;
      closers.push(() => source.cleanup?.());
      const draw = { points: 1000, lookBack: 50 };
      await expect
        .poll(() => source.value(draw).lookBack?.data.length, {
          timeout: 10_000,
          interval: 20,
        })
        .toBe(50);
      const { data, time, end } = source.value(draw).lookBack!;
      const first = source.value().time!.series[0].data[0] as bigint;
      expect(end.valueOf()).toBe(first);
      const from = samples.findIndex((i) => at(i).valueOf() === first) - 50;
      const before = samples.slice(from, from + 50);
      expect(Array.from(data)).toEqual(before.map((i) => 2 * i));
      expect(Array.from(time)).toEqual(before.map((i) => at(i).valueOf()));
    });
  });

  describe("live line", () => {
    const LIVE_START = TimeStamp.seconds(100);
    const PERIOD = TimeSpan.milliseconds(100);

    const createLive = (): { core: SyntheticCore; client: telem.Client } => {
      const core = new SyntheticCore({
        rate: 10,
        start: LIVE_START,
        now: LIVE_START.add(TimeSpan.seconds(1)),
      });
      return { core, client: connect(core) };
    };

    // Subscribes to the channel as another view of it would, then streams the given
    // number of its samples.
    const stream = async (
      core: SyntheticCore,
      client: telem.Client,
      key: channel.Key,
      count: number,
    ): Promise<void> => {
      const sub = client.feed.subscribe({
        keys: [key],
        limit: { variant: "latest", count: 1 },
      });
      closers.push(() => sub.close());
      // The read lands once the stream acks the channel, so later samples stream.
      await expect.poll(() => sub.value(key).status.variant, POLL).toBe("success");
      for (let i = 0; i < count; i++) {
        core.advance(PERIOD);
        await sleep.sleep(TimeSpan.ZERO);
      }
    };

    // Opens the x and y sources of a live line of the data channel as a line plot does.
    const createLine = (
      core: SyntheticCore,
      client: telem.Client,
      span: TimeSpan,
    ): [telem.ChannelData, telem.ChannelData] => {
      const yChannel = core.data[0].key;
      const create = (props: Partial<telem.ChannelDataProps>): telem.ChannelData => {
        const source = new telem.ChannelData(
          client,
          { channel: yChannel, window: dynamicWindow(span), ...props },
          undefined,
          BREAKER,
        );
        closers.push(() => source.cleanup());
        return source;
      };
      return [create({ time: true }), create({})];
    };

    const sample = (t: TimeStamp): number =>
      Math.round(t.span(LIVE_START).seconds / PERIOD.seconds);

    const samples = (from: number, to: number): number[] =>
      Array.from({ length: to - from }, (_, i) => from + i);

    // Returns the index of every sample a line of x and y draws, in order.
    const drawn = (
      x: telem.ChannelData,
      y: telem.ChannelData,
      shown?: telem.ValueProps,
    ): number[] =>
      line
        .buildDrawOperations(
          x.value(shown).data[1],
          y.value(shown).data[1],
          line.DEFAULT_OVERLAP_THRESHOLD,
        )
        .flatMap((op) =>
          Array.from({ length: op.count }, (_, i) => {
            const t = op.x.at(op.xOffset + i, true);
            assert(typeof t === "bigint");
            return sample(new TimeStamp(t));
          }),
        )
        .sort((a, b) => a - b);

    const STREAMING = [
      {
        streaming: "index",
        channels: (core: SyntheticCore) => [core.index.key],
      },
      {
        streaming: "data channel",
        channels: (core: SyntheticCore) => [core.data[0].key],
      },
      {
        streaming: "index and then its data channel",
        channels: (core: SyntheticCore) => [core.index.key, core.data[0].key],
      },
    ];

    it.each(STREAMING)(
      "should draw every sample of a line added while its $streaming streams",
      async ({ channels }) => {
        const { core, client } = createLive();
        for (const key of channels(core)) await stream(core, client, key, 20);
        const [x, y] = createLine(core, client, TimeSpan.seconds(30));
        await expect
          .poll(() => drawn(x, y), POLL)
          .toEqual(samples(0, sample(core.now())));
      },
    );

    it("should draw one line across a pause and two across a restart", async () => {
      const { core, client } = createLive();
      const key = core.data[0].key;
      await stream(core, client, key, 20);
      const [x, y] = createLine(core, client, TimeSpan.seconds(60));
      await expect.poll(() => y.value().data[1].length, POLL).toBeGreaterThan(0);
      core.pause([key], TimeSpan.seconds(2));
      core.advance(TimeSpan.seconds(1));
      await expect.poll(() => y.value().data[1].series.length, POLL).toBe(2);
      await expect.poll(() => linesOf(x, y), POLL).toBe(1);
      core.restart();
      core.advance(TimeSpan.seconds(1));
      await expect.poll(() => linesOf(x, y), POLL).toBe(2);
    });

    // A paused view stays put while the line moves on, so it soon draws from blocks
    // reduced for history.
    it.each(STREAMING)(
      "should keep every sample of a paused line added while its $streaming streams",
      async ({ channels }) => {
        const { core, client } = createLive();
        for (const key of channels(core)) await stream(core, client, key, 200);
        const span = TimeSpan.seconds(2);
        const [x, y] = createLine(core, client, span);
        const end = core.now();
        const [from, to] = [sample(end.sub(span)), sample(end)];
        await expect
          .poll(() => drawn(x, y), POLL)
          .toEqual(expect.arrayContaining(samples(from, to)));
        const paused: telem.ValueProps = {
          bounds: { lower: ns(end.sub(span)), upper: ns(end) },
          points: 2000,
        };
        for (let i = 0; i < 10; i++) {
          core.advance(TimeSpan.seconds(1));
          x.value(paused);
          y.value(paused);
          await sleep.sleep(TimeSpan.milliseconds(20));
        }
        await expect
          .poll(() => drawn(x, y, paused).filter((i) => i >= from && i < to), POLL)
          .toEqual(samples(from, to));
      },
    );
  });

  describe("channel spacing", () => {
    const createSpacing = (
      client: telem.Client | null,
      ch: channel.Key,
    ): telem.NumberSource => {
      const source = new telem.RemoteFactory(client, BREAKER).create(
        telem.channelSpacing({ channel: ch }),
      ) as telem.NumberSource;
      closers.push(() => source.cleanup?.());
      return source;
    };

    const landed = async (source: telem.NumberSource): Promise<TimeSpan> => {
      await expect.poll(() => source.value().status.variant, POLL).toBe("success");
      return new TimeSpan(source.value().data);
    };

    const PERIOD = RATE.period;

    interface Case {
      name: string;
      /** The pauses of the channel, each after a count of samples. */
      pauses: Array<{ after: number; pause: TimeSpan }>;
      /** The count of samples after the last pause. */
      tail: number;
      expected: TimeSpan;
    }

    it.each<Case>([
      { name: "even stamps", pauses: [], tail: 50, expected: PERIOD },
      {
        name: "one outage",
        pauses: [{ after: 50, pause: TimeSpan.minutes(1) }],
        tail: 10,
        expected: PERIOD,
      },
      {
        name: "two outages",
        pauses: [
          { after: 20, pause: TimeSpan.minutes(1) },
          { after: 20, pause: TimeSpan.minutes(2) },
        ],
        tail: 10,
        expected: TimeSpan.minutes(1).add(PERIOD),
      },
      {
        name: "an outage before the newest 100 samples",
        pauses: [
          { after: 20, pause: TimeSpan.minutes(1) },
          { after: 20, pause: TimeSpan.minutes(2) },
        ],
        tail: 100,
        expected: PERIOD,
      },
    ])("should read the usual gap of $name", async ({ pauses, tail, expected }) => {
      const core = createCore();
      const { key } = core.data[0];
      pauses.forEach(({ after, pause }) => {
        core.advance(PERIOD.mult(after));
        core.pause([key], pause);
      });
      core.advance(PERIOD.mult(tail));
      const spacing = await landed(createSpacing(connect(core), key));
      expect(spacing).toEqual(expected);
    });

    it.each([
      ["no sample", 0, TimeSpan.ZERO],
      ["one sample", 1, TimeSpan.ZERO],
      ["two samples", 2, TimeSpan.hours(1)],
      ["three samples", 3, TimeSpan.hours(1)],
    ])("should read a channel with %s", async (_, count, expected) => {
      const period = TimeSpan.hours(1);
      const core = createCore({
        rate: 1 / period.seconds,
        // The first sample is at the start, and the end leaves out the sample at it.
        end: START.add(period.mult(count)),
        now: START.add(period.mult(10)),
      });
      const source = createSpacing(connect(core), core.data[0].key);
      expect(await landed(source)).toEqual(expected);
      if (count === 0) expect(source.value().end).toBeUndefined();
      else expect(source.value().end).toBeDefined();
    });

    it("should load until the stamps of the samples land", async () => {
      const core = createCore();
      const source = createSpacing(connect(core), core.data[0].key);
      expect(source.value().status.variant).toBe("loading");
      expect(await landed(source)).toEqual(PERIOD);
    });

    it("should follow the newest samples as they stream", async () => {
      const core = createCore();
      const { key } = core.data[0];
      const source = createSpacing(connect(core), key);
      await landed(source);
      core.pause([key], TimeSpan.seconds(10));
      core.advance(PERIOD);
      core.pause([key], TimeSpan.seconds(10));
      core.advance(PERIOD);
      await expect
        .poll(() => new TimeSpan(source.value().data), POLL)
        .toEqual(TimeSpan.seconds(10).add(PERIOD));
      expect(source.value().end).toEqual(newest(core, key).timeRange.end);
    });

    it("should read a calculated channel by its own samples", async () => {
      const core = createCore({ derived: true });
      const key = core.calculated?.key;
      assert(key != null);
      expect(await landed(createSpacing(connect(core), key))).toEqual(PERIOD);
    });

    it("should say that a read failed, then give the gap once one works", async () => {
      const core = createCore();
      let isDown = true;
      const client = connect(core, {
        readLatest: async (keys, count, tr) => {
          if (isDown) throw new Error("history unavailable");
          return await core.readLatestTimed(keys, count, tr);
        },
      });
      const source = createSpacing(client, core.data[0].key);
      source.value();
      await expect.poll(() => source.value().status.variant, POLL).toBe("error");
      isDown = false;
      expect(await landed(source)).toEqual(PERIOD);
    });

    it("should read again after a cleanup", async () => {
      const core = createCore();
      const { key } = core.data[0];
      const source = createSpacing(connect(core), key);
      await landed(source);
      source.cleanup?.();
      expect(source.value().status.variant).toBe("loading");
      expect(await landed(source)).toEqual(PERIOD);
    });
  });

  describe("streaming", () => {
    const createLine = (
      core: SyntheticCore,
      window: telem.ChannelDataProps["window"],
    ): telem.ChannelData => {
      const source = new telem.ChannelData(connect(core), {
        channel: core.data[0].key,
        window,
      });
      closers.push(() => source.cleanup());
      return source;
    };

    const rolling = dynamicWindow(TimeSpan.seconds(30));
    const past = staticWindow(HOME);

    it.each([
      ["a rolling window", rolling, true],
      ["a range that still runs", staticWindow(new TimeRange(START, NOW.add(1))), true],
      ["a past range", past, false],
      ["a range that ends now", staticWindow(new TimeRange(START, NOW)), false],
    ])("should tell whether %s takes samples", async (_, window, expected) => {
      const source = createLine(createCore(), window);
      expect(source.value().streaming).toBe(expected);
      await expect.poll(() => source.value().status.variant, POLL).toBe("success");
      expect(source.value().streaming).toBe(expected);
    });

    it("should stop taking samples once the range ends", async () => {
      const core = createCore();
      const end = NOW.add(TimeSpan.seconds(1));
      const source = createLine(core, staticWindow(new TimeRange(START, end)));
      expect(source.value().streaming).toBe(true);
      core.advance(TimeSpan.seconds(1));
      expect(source.value().streaming).toBe(false);
    });

    it.each([
      ["a rolling window", rolling, true],
      ["a past range", past, false],
    ])("should tell it for a deleted channel in %s", async (_, window, expected) => {
      const core = createCore();
      const source = createLine(core, window);
      source.value();
      core.delete(core.data[0].key);
      await expect.poll(() => source.value().status, POLL).toBe(telem.DELETED_STATUS);
      expect(source.value().streaming).toBe(expected);
    });

    it("should give the end of the newest sample of a rolling window", async () => {
      const core = createCore({ end: NOW.sub(TimeSpan.minutes(5)) });
      const source = createLine(core, rolling);
      expect(source.value().end).toBeUndefined();
      await expect.poll(() => source.value().status.variant, POLL).toBe("success");
      const { end } = newest(core, core.data[0].key).timeRange;
      expect(source.value().end).toEqual(end);
    });
  });

  describe("disconnected", () => {
    it("should still create remote sources from a null-client factory", () => {
      const factory = telem.createFactory(null);
      expect(factory.create(telem.streamChannelValue({ channel: 1 }))).not.toBeNull();
    });

    it("should report a disconnected status once instead of throwing", () => {
      const statuses: cstatus.Crude[] = [];
      const source = telem
        .createFactory(null)
        .create(telem.streamChannelValue({ channel: 1 }), {
          onStatusChange: (s) => statuses.push(s),
        }) as telem.NumberSource;
      expect(source.value().data).toBeNaN();
      // A repeated read must not report again: the source is rebuilt on reconnect.
      expect(source.value().data).toBeNaN();
      expect(statuses).toEqual([telem.DISCONNECTED_STATUS]);
    });

    it("should return empty, loaded data from a disconnected line source", () => {
      const statuses: cstatus.Crude[] = [];
      const source = new telem.ChannelData(
        null,
        { channel: 1, window: staticWindow(HOME) },
        { onStatusChange: (s) => statuses.push(s) },
      );
      const { data, status } = source.value();
      expect(data[0]).toStrictEqual(bounds.INVALID);
      expect(data[1]).toHaveLength(0);
      expect(status.variant).not.toBe("loading");
      expect(statuses).toEqual([telem.DISCONNECTED_STATUS]);
    });
  });
});

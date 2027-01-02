// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  access,
  AccessDeniedError,
  channel,
  DataType,
  framer,
  log as clientLog,
  type status,
  type Synnax,
  UnsupportedError,
  user,
} from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
  newCalculatedChannel,
  newStoredChannel,
  SyntheticCore,
  type SyntheticCoreProps,
} from "@synnaxlabs/client/testutil";
import { Unreachable } from "@synnaxlabs/freighter";
import {
  id,
  notation,
  Rate,
  Series,
  sleep,
  TimeRange,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";
import { afterEach, assert, describe, expect, it, onTestFinished, vi } from "vitest";

import {
  type Filter,
  type LogEntry,
  StreamMultiChannelLog,
  type StreamMultiChannelLogProps,
  ZERO_FILTER,
} from "@/log/aether";
import { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";

const RATE = Rate.hz(10);
const START = TimeStamp.seconds(1_000_000);
// Every stored sample, since a log reads up to PAGE stored samples of any age.
const HISTORY = 300;
const NOW = START.add(TimeSpan.seconds(HISTORY / 10));
// The newest stored samples of each channel a log shows when it opens.
const PAGE = 10_000;
const POLL = { timeout: 5000, interval: 5 };
const RECHECK = TimeSpan.milliseconds(5);
// Past how long a log waits for the time of a sample.
const PAST_WAIT_LIMIT = TimeSpan.seconds(21);
const OPTIONS: Partial<framer.FeedProps> = {
  batchDebounce: TimeSpan.milliseconds(5),
  removalDelay: TimeSpan.ZERO,
  breaker: { baseInterval: TimeSpan.milliseconds(10) },
};
// Streamed samples sit in a leading alignment domain, apart from stored ones.
const LEADING = ((1n << 31n) + 7n) << 32n;

// Stream reopens fail while a spec holds the Core down.
const quiet = (): void => {};

const createCore = (props: Partial<SyntheticCoreProps> = {}): SyntheticCore =>
  new SyntheticCore({ rate: RATE, start: START, now: NOW, channels: 2, ...props });

const samplesOf = (core: SyntheticCore, key: channel.Key, count: number): Series[] =>
  core.readLatest([key], count).get(key).series;

// The text of the newest count samples of a channel, as the Core reads them.
const textOf = (core: SyntheticCore, key: channel.Key, count: number): string[] =>
  samplesOf(core, key, count).flatMap((s) =>
    Array.from({ length: s.length }, (_, i) => s.asString(i, true)),
  );

// The times of the newest count samples of the index.
const timesOf = (core: SyntheticCore, count: number): bigint[] =>
  samplesOf(core, core.index.key, count).flatMap((s) =>
    Array.from({ length: s.length }, (_, i) => s.at(i, true) as bigint),
  );

const valuesOf = (entries: LogEntry[], key: channel.Key): string[] =>
  entries.filter((e) => e.channelKey === key).map((e) => e.value);

const stampsOf = (entries: LogEntry[]): bigint[] =>
  entries.map((e) => e.timestamp.valueOf());

const sorted = (entries: LogEntry[]): boolean =>
  entries.every(
    (e, i) => i === 0 || entries[i - 1].timestamp.valueOf() <= e.timestamp.valueOf(),
  );

// Returns the series of the Core's index that stamps the samples from alignment at
// times.
const indexSeries = (core: SyntheticCore, alignment: bigint, times: bigint[]): Series =>
  new Series({
    data: new BigInt64Array(times),
    dataType: DataType.TIMESTAMP,
    timeRange: new TimeRange(times[0], times[times.length - 1] + 1n),
    alignment,
    clock: core.index.key,
  });

describe("StreamMultiChannelLog", () => {
  const closers: Array<() => Promise<void> | void> = [];
  afterEach(async () => {
    for (const close of closers.splice(0).reverse()) await close();
  });

  const connect = (
    core: SyntheticCore,
    props: Partial<framer.FeedProps> = {},
  ): telem.Client => {
    const client = telemTest.createClient(core, { ...OPTIONS, ...props });
    closers.push(async () => await client.feed.close());
    return client;
  };

  // Opens a log that stamps the entries of virtual channels on the Core's clock.
  const open = (
    core: SyntheticCore,
    client: telem.Client | null,
    props: Partial<StreamMultiChannelLogProps> = {},
    options?: telem.CreateOptions,
    maxEntries?: number,
  ): StreamMultiChannelLog => {
    const log = new StreamMultiChannelLog(
      client,
      { channels: [], ...props },
      options,
      core.now,
      maxEntries,
      OPTIONS.breaker,
      RECHECK,
    );
    closers.push(() => log.cleanup());
    return log;
  };

  const entriesOf = (log: StreamMultiChannelLog): LogEntry[] => log.value().data;

  // A log that still loads can pass count and go on.
  const settle = async (log: StreamMultiChannelLog, count: number): Promise<void> =>
    await expect
      .poll(() => {
        const { data, status } = log.value();
        return { count: data.length, loading: status.variant === "loading" };
      }, POLL)
      .toEqual({ count, loading: false });

  it("should show no entries when no channels are set", () => {
    const core = createCore();
    expect(entriesOf(open(core, connect(core)))).toEqual([]);
  });

  it("should show the stored samples at their sample times, then each live sample", async () => {
    const core = createCore();
    const [a] = core.data.map((c) => c.key);
    const log = open(core, connect(core), { channels: [a] });
    await settle(log, HISTORY);
    expect(valuesOf(entriesOf(log), a)).toEqual(textOf(core, a, HISTORY));
    expect(stampsOf(entriesOf(log))).toEqual(timesOf(core, HISTORY));
    core.advance(TimeSpan.seconds(1));
    await settle(log, HISTORY + 10);
    const live = entriesOf(log).slice(HISTORY);
    expect(live.map((e) => e.value)).toEqual(textOf(core, a, 10));
    expect(stampsOf(live)).toEqual(timesOf(core, 10));
  });

  it("should report lines that stream in after the first read", async () => {
    const core = createCore();
    const [a] = core.data.map((c) => c.key);
    const log = open(core, connect(core), { channels: [a] });
    await settle(log, HISTORY);
    expect(log.arrived()).toBe(false);
    core.advance(TimeSpan.seconds(1));
    await settle(log, HISTORY + 10);
    expect(log.arrived()).toBe(true);
  });

  it("should not report history that loads after a failed first read", async () => {
    const core = createCore();
    const [a] = core.data.map((c) => c.key);
    let failed = true;
    const client = connect(core, {
      readLatest: async (keys, count, tr) => {
        if (failed) {
          failed = false;
          throw new Unreachable();
        }
        return await core.readLatestTimed(keys, count, tr);
      },
    });
    const log = open(core, client, { channels: [a] });
    await settle(log, HISTORY);
    expect(log.arrived()).toBe(false);
  });

  it("should report lines that stream in after a first read that failed for good", async () => {
    const core = createCore();
    const [a] = core.data.map((c) => c.key);
    const client = connect(core, {
      readLatest: async (keys, count, tr) => {
        if (keys.includes(a)) throw new AccessDeniedError("no access");
        return await core.readLatestTimed(keys, count, tr);
      },
    });
    const log = open(core, client, { channels: [a] });
    await expect.poll(() => log.value().status.variant, POLL).toBe("error");
    await expect.poll(() => core.streams(a), POLL).toBe(true);
    core.advance(TimeSpan.seconds(1));
    await settle(log, 10);
    expect(log.arrived()).toBe(true);
  });

  it("should show stored samples of any age", async () => {
    const core = createCore({ now: START.add(TimeSpan.days(2)), rate: Rate.hz(0.01) });
    const [a] = core.data.map((c) => c.key);
    const log = open(core, connect(core), { channels: [a] });
    const count = timesOf(core, PAGE).length;
    await settle(log, count);
    expect(entriesOf(log)[0].timestamp.valueOf()).toBe(START.valueOf());
  });

  it("should sort the entries of all channels by sample time", async () => {
    const core = createCore();
    const [a, b] = core.data.map((c) => c.key);
    const log = open(core, connect(core), { channels: [a] });
    await settle(log, HISTORY);
    log.setChannels([a, b]);
    await settle(log, 2 * HISTORY);
    core.advance(TimeSpan.seconds(1));
    await settle(log, 2 * HISTORY + 20);
    const entries = entriesOf(log);
    expect(sorted(entries)).toBe(true);
    expect(entries.slice(0, 4).map((e) => e.channelKey)).toEqual([a, b, a, b]);
    expect(valuesOf(entries, b)).toEqual(textOf(core, b, HISTORY + 10));
  });

  it("should show samples streamed apart from their index samples", async () => {
    const core = createCore({ dataFramedApart: true });
    const [a] = core.data.map((c) => c.key);
    const log = open(core, connect(core), { channels: [a] });
    await settle(log, HISTORY);
    core.advance(TimeSpan.seconds(1));
    await settle(log, HISTORY + 10);
    expect(stampsOf(entriesOf(log).slice(HISTORY))).toEqual(timesOf(core, 10));
  });

  it("should stamp an index channel's entries with its own samples", async () => {
    const core = createCore();
    const log = open(core, connect(core), { channels: [core.index.key] });
    await settle(log, HISTORY);
    expect(stampsOf(entriesOf(log))).toEqual(timesOf(core, HISTORY));
  });

  it("should stamp the entries of a virtual channel with the Core's time", async () => {
    const core = createCore({ derived: true });
    const { key } = core.virtual!;
    const log = open(core, connect(core), { channels: [key] });
    log.value();
    await expect.poll(() => core.streams(key), POLL).toBe(true);
    core.advance(TimeSpan.seconds(1));
    await settle(log, 10);
    const start = core.readLatest([key], 10).get(key).timeRange.start.valueOf();
    expect(entriesOf(log)[0].timestamp.valueOf()).toBeGreaterThanOrEqual(start);
    expect(sorted(entriesOf(log))).toBe(true);
    expect(log.value().status.variant).not.toBe("error");
  });

  it("should drop stored samples that never get a time, and warn once", async () => {
    const core = createCore();
    const [a] = core.data.map((c) => c.key);
    const statuses: status.Crude[] = [];
    // The reads bring no time, and a read of the clock brings no samples.
    const client = connect(core, {
      readLatest: async (keys, count, tr) =>
        core.readLatest(
          keys.filter((key) => key !== core.index.key),
          count,
          tr,
        ),
    });
    const log = open(
      core,
      client,
      { channels: [a] },
      { onStatusChange: (s) => statuses.push(s) },
    );
    log.value();
    await expect.poll(() => core.reads, POLL).toBeGreaterThan(1);
    core.pause([a], PAST_WAIT_LIMIT);
    await expect.poll(() => statuses.length, POLL).toBe(1);
    expect(statuses[0]).toMatchObject({
      variant: "warning",
      name: core.data[0].name,
      message: "Dropped log samples with no time",
      description:
        "The times of these samples did not arrive. Check that what writes to this " +
        "channel also writes their times.",
    });
    expect(entriesOf(log)).toEqual([]);
    expect(log.value().status.variant).toBe("success");
  });

  it("should notify once per pull that adds entries", async () => {
    const core = createCore();
    const [a] = core.data.map((c) => c.key);
    const log = open(core, connect(core), { channels: [a] });
    const handler = vi.fn();
    log.onChange(handler);
    await settle(log, HISTORY);
    const loaded = handler.mock.calls.length;
    core.advance(TimeSpan.seconds(1));
    await settle(log, HISTORY + 10);
    expect(handler).toHaveBeenCalledTimes(loaded + 1);
  });

  it("should notify when a channel loads no samples", async () => {
    const core = createCore({ start: NOW });
    const [a] = core.data.map((c) => c.key);
    const log = open(core, connect(core), { channels: [a] });
    const notified: status.Variant[] = [];
    log.onChange(() => notified.push(log.value().status.variant));
    expect(log.value().status.variant).toBe("loading");
    await expect.poll(() => notified.at(-1), POLL).toBe("success");
    expect(entriesOf(log)).toEqual([]);
  });

  describe("history", () => {
    // Returns a client whose history reads wait for release, and whose first fails when
    // failed is true.
    const gate = (core: SyntheticCore, failed: boolean) => {
      const { promise: released, resolve: release } = Promise.withResolvers<void>();
      let reads = 0;
      let open = false;
      const client = connect(core, {
        readLatest: async (keys, count, tr) => {
          reads++;
          if (failed && !open) throw new Error("history unavailable");
          await released;
          return await core.readLatestTimed(keys, count, tr);
        },
      });
      const releaseAll = (): void => {
        open = true;
        release();
      };
      return { client, release: releaseAll, reads: () => reads };
    };

    it("should show history before the samples streamed while it loads", async () => {
      const core = createCore();
      const [a] = core.data.map((c) => c.key);
      const { client, release, reads } = gate(core, false);
      const log = open(core, client, { channels: [a] });
      log.value();
      await expect.poll(reads, POLL).toBe(1);
      const witness = client.feed.subscribe({
        keys: [a],
        limit: { variant: "latest", count: 10 },
      });
      closers.push(() => witness.close());
      core.advance(TimeSpan.seconds(1));
      await expect.poll(() => witness.value(a).series.length, POLL).toBe(10);
      expect(entriesOf(log)).toEqual([]);
      release();
      await settle(log, HISTORY + 10);
      expect(valuesOf(entriesOf(log), a)).toEqual(textOf(core, a, HISTORY + 10));
      expect(stampsOf(entriesOf(log))).toEqual(timesOf(core, HISTORY + 10));
    });

    it("should show live samples while its history read fails, each once", async () => {
      const core = createCore();
      const [a] = core.data.map((c) => c.key);
      const { client, release } = gate(core, true);
      const log = open(core, client, { channels: [a] });
      await expect
        .poll(() => log.value().status, POLL)
        .toMatchObject({
          variant: "error",
          message: "Failed to read channel data",
          description: "History unavailable",
        });
      await expect.poll(() => core.streams(a), POLL).toBe(true);
      core.advance(TimeSpan.seconds(1));
      await settle(log, 10);
      release();
      await expect.poll(() => log.value().status.variant, POLL).toBe("success");
      core.advance(TimeSpan.seconds(6));
      await expect.poll(() => entriesOf(log).length, POLL).toBeGreaterThan(10);
      const values = valuesOf(entriesOf(log), a);
      expect(new Set(values).size).toBe(values.length);
    });
  });

  it("should show the samples written while its stream was down", async () => {
    const core = createCore();
    const [a] = core.data.map((c) => c.key);
    const log = open(core, connect(core, { onRetry: quiet }), { channels: [a] });
    await settle(log, HISTORY);
    core.disconnect();
    await expect.poll(() => log.value().status.variant, POLL).toBe("warning");
    // The stream never delivers the samples written while it is down.
    core.advance(TimeSpan.seconds(1));
    core.reconnect();
    await settle(log, HISTORY + 10);
    expect(valuesOf(entriesOf(log), a)).toEqual(textOf(core, a, HISTORY + 10));
    expect(sorted(entriesOf(log))).toBe(true);
  });

  it("should show each sample once across a history change", async () => {
    const core = createCore();
    const [a] = core.data.map((c) => c.key);
    let reads = 0;
    const client = connect(core, {
      readLatest: async (keys, count, tr) => {
        reads++;
        return await core.readLatestTimed(keys, count, tr);
      },
    });
    const log = open(core, client, { channels: [a] });
    await settle(log, HISTORY);
    await expect.poll(() => core.streams(core.historyChange.key), POLL).toBe(true);
    const shown = textOf(core, a, HISTORY);
    core.rewrite(a, new TimeRange(START, core.now()), 10);
    await expect.poll(() => reads, POLL).toBe(2);
    await expect.poll(() => log.value().status.variant, POLL).toBe("success");
    core.advance(TimeSpan.seconds(1));
    await settle(log, HISTORY + 10);
    expect(valuesOf(entriesOf(log), a)).toEqual([...shown, ...textOf(core, a, 10)]);
  });

  it("should show every sample of a frame larger than its page", async () => {
    const core = createCore();
    const [a] = core.data.map((c) => c.key);
    const log = open(core, connect(core), { channels: [a] });
    await settle(log, HISTORY);
    await expect.poll(() => core.streams(a), POLL).toBe(true);
    const start = core.now().valueOf();
    const times = Array.from({ length: 2 * PAGE }, (_, i) => start + BigInt(i));
    const frame = new framer.Frame();
    [0, 1].forEach((i) => {
      const alignment = LEADING + BigInt(i * PAGE);
      const index = indexSeries(core, alignment, times.slice(i * PAGE, (i + 1) * PAGE));
      const { timeRange, clock } = index;
      frame.push(
        a,
        new Series({
          data: new Float32Array(PAGE).fill(i),
          alignment,
          timeRange,
          clock,
        }),
      );
      frame.push(core.index.key, index);
    });
    core.stream(frame);
    await settle(log, HISTORY + 2 * PAGE);
    const live = valuesOf(entriesOf(log), a).slice(HISTORY);
    expect(live.filter((v) => v === "0")).toHaveLength(PAGE);
    expect(live.filter((v) => v === "1")).toHaveLength(PAGE);
  });

  describe("setChannels", () => {
    it("should keep the entries and samples of kept channels", async () => {
      const core = createCore();
      const [a, b] = core.data.map((c) => c.key);
      const log = open(core, connect(core), { channels: [a] });
      await settle(log, HISTORY);
      log.setChannels([a, b]);
      await settle(log, 2 * HISTORY);
      expect(valuesOf(entriesOf(log), a)).toEqual(textOf(core, a, HISTORY));
      expect(valuesOf(entriesOf(log), b)).toEqual(textOf(core, b, HISTORY));
      core.advance(TimeSpan.seconds(1));
      await settle(log, 2 * HISTORY + 20);
      expect(valuesOf(entriesOf(log), a)).toEqual(textOf(core, a, HISTORY + 10));
    });

    it("should do nothing for equal channels", async () => {
      const core = createCore();
      const [a] = core.data.map((c) => c.key);
      const log = open(core, connect(core), { channels: [a] });
      await settle(log, HISTORY);
      const handler = vi.fn();
      log.onChange(handler);
      log.setChannels([a]);
      expect(handler).not.toHaveBeenCalled();
    });

    it("should report loading until an added channel loads", async () => {
      const core = createCore();
      const [a, b] = core.data.map((c) => c.key);
      const log = open(core, connect(core), { channels: [a] });
      await settle(log, HISTORY);
      log.setChannels([a, b]);
      expect(log.value().status.variant).toBe("loading");
      await expect.poll(() => log.value().status.variant, POLL).toBe("success");
    });

    it("should drop the entries of a removed channel", async () => {
      const core = createCore();
      const [a, b] = core.data.map((c) => c.key);
      const log = open(core, connect(core), { channels: [a, b] });
      await settle(log, 2 * HISTORY);
      log.setChannels([b]);
      expect(valuesOf(entriesOf(log), a)).toEqual([]);
      expect(valuesOf(entriesOf(log), b)).toEqual(textOf(core, b, HISTORY));
      core.advance(TimeSpan.seconds(1));
      await settle(log, HISTORY + 10);
      expect(valuesOf(entriesOf(log), a)).toEqual([]);
    });

    it("should show no entries once every channel is removed", async () => {
      const core = createCore();
      const client = connect(core);
      const [a] = core.data.map((c) => c.key);
      const log = open(core, client, { channels: [a] });
      const witness = open(core, client, { channels: [a] });
      await settle(log, HISTORY);
      await settle(witness, HISTORY);
      log.setChannels([]);
      expect(entriesOf(log)).toEqual([]);
      core.advance(TimeSpan.seconds(1));
      // The witness shares the stream, so the samples reached every subscription.
      await settle(witness, HISTORY + 10);
      expect(entriesOf(log)).toEqual([]);
    });
  });

  describe("setFilter", () => {
    const searchable = (): SyntheticCore => {
      const core = createCore({
        text: (i) => (i % 10 === 0 ? `ERROR ${i}` : `ok ${i}`),
      });
      core.retype(core.data[0].key, DataType.STRING);
      return core;
    };

    it("should hold only the lines that contain the text, in any case", async () => {
      const core = searchable();
      const [a] = core.data.map((c) => c.key);
      const log = open(core, connect(core), { channels: [a] });
      await settle(log, HISTORY);
      log.setFilter({ ...ZERO_FILTER, search: { text: "error", mode: "text" } });
      const errors = textOf(core, a, HISTORY).filter((v) => v.startsWith("ERROR"));
      await settle(log, errors.length);
      expect(valuesOf(entriesOf(log), a)).toEqual(errors);
      core.advance(TimeSpan.seconds(1));
      await settle(log, errors.length + 1);
      expect(entriesOf(log).at(-1)?.value).toMatch(/^ERROR/);
    });

    it("should report only the streamed lines that the filter keeps", async () => {
      const core = searchable();
      const [a] = core.data.map((c) => c.key);
      const log = open(core, connect(core), { channels: [a] });
      await settle(log, HISTORY);
      log.setFilter({ ...ZERO_FILTER, search: { text: "error", mode: "text" } });
      const errors = textOf(core, a, HISTORY).filter((v) => v.startsWith("ERROR"));
      await settle(log, errors.length);
      expect(log.arrived()).toBe(false);
      core.advance(TimeSpan.seconds(1));
      await settle(log, errors.length + 1);
      expect(log.arrived()).toBe(true);
      log.setFilter({ ...ZERO_FILTER, search: { text: "absent", mode: "text" } });
      await expect.poll(() => log.value().status.variant, POLL).toBe("success");
      const test = vi.spyOn(RegExp.prototype, "test");
      onTestFinished(() => test.mockRestore());
      const tests = (): number =>
        test.mock.contexts.filter((re) => (re as RegExp).source === "absent").length;
      core.advance(TimeSpan.seconds(1));
      await expect.poll(tests, POLL).toBe(10);
      expect(log.arrived()).toBe(false);
    });

    // One task turns at most this many held samples into entries.
    const FILL = 1_000;

    // Opens a log over 2,500 held samples of each of two channels, one in ten of
    // which is an error.
    const held = async () => {
      const core = createCore({
        now: START.add(TimeSpan.seconds(250)),
        text: (i) => (i % 10 === 0 ? `ERROR ${i}` : `ok ${i}`),
      });
      const [a, b] = core.data.map((c) => c.key);
      core.retype(a, DataType.STRING);
      core.retype(b, DataType.STRING);
      const log = open(core, connect(core), { channels: [a, b] });
      await settle(log, 5_000);
      return { core, a, b, log };
    };

    it("should turn the newest held samples into entries first", async () => {
      const { core, a, log } = await held();
      log.setFilter({ ...ZERO_FILTER, search: { text: "ok", mode: "text" } });
      const first = entriesOf(log);
      expect(first.length).toBeGreaterThan(0);
      expect(first.length).toBeLessThanOrEqual(FILL);
      expect(first.at(-1)?.value).toBe(textOf(core, a, 2_500).at(-1));
      expect(sorted(first)).toBe(true);
      expect(log.value().status.variant).toBe("loading");
      await settle(log, 4_500);
      expect(sorted(entriesOf(log))).toBe(true);
      await expect.poll(() => log.value().status.variant, POLL).toBe("success");
    });

    it("should not be exhausted while samples are held", async () => {
      const { log } = await held();
      log.setFilter({ ...ZERO_FILTER, search: { text: "error", mode: "text" } });
      expect(log.exhausted).toBe(false);
    });

    it("should test each streamed line against the search once", async () => {
      const core = searchable();
      const [a] = core.data.map((c) => c.key);
      const log = open(core, connect(core), { channels: [a] });
      await settle(log, HISTORY);
      log.setFilter({ ...ZERO_FILTER, search: { text: "error", mode: "text" } });
      const errors = textOf(core, a, HISTORY).filter((v) => v.startsWith("ERROR"));
      await settle(log, errors.length);
      const test = vi.spyOn(RegExp.prototype, "test");
      onTestFinished(() => test.mockRestore());
      const tests = (): number =>
        test.mock.contexts.filter((re) => (re as RegExp).source === "error").length;
      core.advance(TimeSpan.seconds(1));
      await settle(log, errors.length + 1);
      expect(tests()).toBe(10);
    });

    it("should hold only the lines that match a regex", async () => {
      const core = searchable();
      const [a] = core.data.map((c) => c.key);
      const log = open(core, connect(core), { channels: [a] });
      await settle(log, HISTORY);
      log.setFilter({ ...ZERO_FILTER, search: { text: "^ok \\d*5$", mode: "regex" } });
      const matches = textOf(core, a, HISTORY).filter((v) => /^ok \d*5$/.test(v));
      await settle(log, matches.length);
      expect(valuesOf(entriesOf(log), a)).toEqual(matches);
    });

    it("should hold the lines that a lookahead regex matches with no text", async () => {
      const core = searchable();
      const [a] = core.data.map((c) => c.key);
      const log = open(core, connect(core), { channels: [a] });
      await settle(log, HISTORY);
      log.setFilter({ ...ZERO_FILTER, search: { text: "^(?!ERROR)", mode: "regex" } });
      const kept = textOf(core, a, HISTORY).filter((v) => !v.startsWith("ERROR"));
      await settle(log, kept.length);
      expect(valuesOf(entriesOf(log), a)).toEqual(kept);
    });

    it("should match the number as the log draws it at its precision", async () => {
      const core = createCore();
      const [a] = core.data.map((c) => c.key);
      const log = open(core, connect(core), { channels: [a] });
      await settle(log, HISTORY);
      const { notation: valueNotation, timestampConfig } =
        clientLog.channelEntryZ.parse({ channel: a });
      const drawn = {
        notation: valueNotation,
        precision: 2,
        timestampConfig,
        dataType: "float32",
      };
      const draw = (v: string): string =>
        notation.stringifyNumber(Number(v), 2, "standard");
      const raw = textOf(core, a, HISTORY);
      const text = draw(raw[0]);
      const matches = raw.filter((v) => draw(v) === text);
      expect(raw).not.toContain(text);
      log.setFilter({
        ...ZERO_FILTER,
        search: { text: `${text.replace(".", "\\.")}$`, mode: "regex" },
        formats: { [a]: drawn },
      });
      await settle(log, matches.length);
      expect(valuesOf(entriesOf(log), a)).toEqual(matches);
    });

    it("should hold a matched line of a sample as its first line", async () => {
      const core = createCore({ text: (i) => `head ${i}\nmatch ${i}` });
      const [a] = core.data.map((c) => c.key);
      core.retype(a, DataType.STRING);
      const log = open(core, connect(core), { channels: [a] });
      await settle(log, 2 * HISTORY);
      log.setFilter({ ...ZERO_FILTER, search: { text: "match", mode: "text" } });
      await settle(log, HISTORY);
      expect(entriesOf(log).every((e) => e.continuation !== true)).toBe(true);
    });

    it("should hold the lines whose channel name matches", async () => {
      const core = createCore();
      const [a, b] = core.data.map((c) => c.key);
      const log = open(core, connect(core), { channels: [a, b] });
      await settle(log, 2 * HISTORY);
      log.setFilter({
        ...ZERO_FILTER,
        search: { text: "tank pressure", mode: "text" },
        names: { [a]: "Tank pressure", [b]: "Press valve  " },
      });
      await settle(log, HISTORY);
      expect(entriesOf(log).every((e) => e.channelKey === a)).toBe(true);
    });

    it("should do nothing for an equal filter", async () => {
      const core = createCore();
      const [a, b] = core.data.map((c) => c.key);
      const log = open(core, connect(core), { channels: [a, b] });
      await settle(log, 2 * HISTORY);
      const filter: Filter = { ...ZERO_FILTER, search: { text: "1", mode: "text" } };
      log.setFilter(filter);
      await sleep.sleep(TimeSpan.milliseconds(50));
      const handler = vi.fn();
      log.onChange(handler);
      log.setFilter({ ...filter });
      expect(handler).not.toHaveBeenCalled();
    });
  });

  describe("newline handling", () => {
    const cases: Array<[string, string, string[]]> = [
      ["\\n", "a\nb", ["a", "b"]],
      ["\\r\\n without a stray \\r", "a\r\nb", ["a", "b"]],
      ["consecutive newlines as blank entries", "a\n\nb", ["a", "", "b"]],
      ["no newline into one entry", "a b", ["a b"]],
      ["an empty sample into one entry", "", [""]],
    ];

    it.each(cases)("should split %s", async (_, text, lines) => {
      const core = createCore({ text: () => text });
      const [a] = core.data.map((c) => c.key);
      core.retype(a, DataType.STRING);
      const log = open(core, connect(core), { channels: [a] });
      await settle(log, HISTORY * lines.length);
      const first = entriesOf(log).slice(0, lines.length);
      expect(first.map((e) => e.value)).toEqual(lines);
      expect(first.map((e) => e.continuation ?? false)).toEqual(
        lines.map((_, i) => i > 0),
      );
    });

    it("should show a sample with more lines than the argument limit", async () => {
      const lines = 200_000;
      const core = createCore({
        text: (i) => (i === 0 ? `${"x\n".repeat(lines - 1)}x` : "y"),
      });
      const [a] = core.data.map((c) => c.key);
      core.retype(a, DataType.STRING);
      const log = open(core, connect(core), { channels: [a] }, undefined, 2 * lines);
      await settle(log, lines + HISTORY - 1);
    });

    // History reads hand the log series of any data type, stamped by the index.
    const historyOf = (core: SyntheticCore, key: channel.Key, series: Series) => {
      const index = indexSeries(
        core,
        series.alignment,
        Array.from({ length: series.length }, (_, i) => START.valueOf() + BigInt(i)),
      );
      const timed = new Series({
        data: series.data,
        dataType: series.dataType,
        timeRange: index.timeRange,
        alignment: series.alignment,
        clock: index.clock,
        ...(series.dataType.isVariable && { sampleOffset: series.sampleOffset }),
      });
      return connect(core, {
        readLatest: async () =>
          await core.adapt(
            [key],
            new framer.Frame({ [key]: timed, [core.index.key]: index }),
          ),
      });
    };

    const typed: Array<[string, Series, string[]]> = [
      ["float64 samples exactly", new Series([0.1 + 0.2]), ["0.30000000000000004"]],
      ["int64 samples", new Series(new BigInt64Array([42n, -7n])), ["42", "-7"]],
      [
        "json samples without splitting them",
        new Series({ data: [{ note: "a\nb" }], dataType: DataType.JSON }),
        ['{"note":"a\\nb"}'],
      ],
    ];

    it.each(typed)("should show %s", async (_, series, values) => {
      const core = createCore();
      const [a] = core.data.map((c) => c.key);
      const log = open(core, historyOf(core, a, series), { channels: [a] });
      await settle(log, values.length);
      expect(entriesOf(log).map((e) => e.value)).toEqual(values);
      expect(entriesOf(log).every((e) => e.continuation !== true)).toBe(true);
    });
  });

  describe("eviction", () => {
    it("should keep entries of any age", async () => {
      const core = createCore();
      const [a] = core.data.map((c) => c.key);
      const log = open(core, connect(core), { channels: [a] });
      await settle(log, HISTORY);
      // The Core writes nothing for 8 days.
      core.pause([core.index.key, ...core.data.map((c) => c.key)], TimeSpan.days(8));
      core.advance(TimeSpan.seconds(1));
      await settle(log, HISTORY + 10);
    });

    it("should evict past maxEntries, never leaving a continuation first", async () => {
      const core = createCore({ text: () => "a\nb\nc" });
      const [a] = core.data.map((c) => c.key);
      core.retype(a, DataType.STRING);
      const log = open(core, connect(core), { channels: [a] }, undefined, 5);
      await settle(log, 3);
      expect(entriesOf(log).map((e) => e.value)).toEqual(["a", "b", "c"]);
    });

    it("should keep the newest samples when more than maxEntries share a time", async () => {
      const core = createCore();
      const [a] = core.data.map((c) => c.key);
      const client = connect(core, {
        readLatest: async (keys, count, tr) => {
          const { key } = core.index;
          const out = new framer.Frame();
          core.readLatest([...keys, key], count, tr).forEach((k, s) =>
            out.push(
              k,
              k !== key
                ? s
                : indexSeries(
                    core,
                    s.alignment,
                    Array.from({ length: s.length }, () => START.valueOf()),
                  ),
            ),
          );
          return await core.adapt(keys, out);
        },
      });
      const log = open(core, client, { channels: [a] }, undefined, 100);
      await expect.poll(() => entriesOf(log).length, POLL).toBeGreaterThan(0);
      const entries = entriesOf(log);
      expect(entries.length).toBeLessThanOrEqual(100);
      expect(entries.at(-1)?.value).toBe(textOf(core, a, 1)[0]);
    });

    it("should evict a tenth of maxEntries beyond the excess", async () => {
      const core = createCore();
      const [a] = core.data.map((c) => c.key);
      const log = open(core, connect(core), { channels: [a] }, undefined, 100);
      await settle(log, 90);
      core.advance(TimeSpan.seconds(1));
      await settle(log, 100);
      core.advance(TimeSpan.seconds(1));
      await settle(log, 90);
      expect(valuesOf(entriesOf(log), a)).toEqual(textOf(core, a, 90));
    });
  });

  describe("older pages", () => {
    // More stored samples than a log reads when it opens.
    const STORED = PAGE + 2_500;
    const deep = (): SyntheticCore =>
      createCore({ now: START.add(TimeSpan.seconds(STORED / 10)) });

    // Asks for older entries until the log shows count entries.
    const page = async (log: StreamMultiChannelLog, count: number): Promise<void> =>
      await expect
        .poll(() => {
          log.loadOlder();
          return entriesOf(log).length;
        }, POLL)
        .toBe(count);

    // Calls step until done holds.
    const until = async (step: () => void, done: () => boolean): Promise<void> =>
      await expect
        .poll(() => {
          step();
          return done();
        }, POLL)
        .toBe(true);

    // Expects the entries to be an unbroken run of the channel's stored samples.
    const expectRun = (
      core: SyntheticCore,
      key: channel.Key,
      log: StreamMultiChannelLog,
    ): void => {
      const values = valuesOf(entriesOf(log), key);
      const stored = textOf(core, key, STORED * 2);
      const from = stored.indexOf(values[0]);
      expect(values).toEqual(stored.slice(from, from + values.length));
    };

    it("should read older pages until it shows every stored sample", async () => {
      const core = deep();
      const [a] = core.data.map((c) => c.key);
      const log = open(core, connect(core), { channels: [a] });
      await settle(log, PAGE);
      log.loadOlder();
      // The page reads up to and including the oldest sample held.
      await settle(log, PAGE + 999);
      await page(log, STORED);
      const { reads } = core;
      log.loadOlder();
      await sleep.sleep(TimeSpan.milliseconds(50));
      expect(core.reads).toBe(reads);
      expect(valuesOf(entriesOf(log), a)).toEqual(textOf(core, a, STORED));
      expect(stampsOf(entriesOf(log))).toEqual(timesOf(core, STORED));
    });

    it("should stall after an older page the filter keeps no lines of", async () => {
      const core = createCore({
        now: START.add(TimeSpan.seconds(STORED / 10)),
        text: (i) => (i >= STORED - 10 ? `ERROR ${i}` : `ok ${i}`),
      });
      const [a] = core.data.map((c) => c.key);
      core.retype(a, DataType.STRING);
      const log = open(core, connect(core), { channels: [a] });
      // The fill ends on a change, however long its shares take.
      const filled = new Promise<void>((resolve) =>
        closers.push(
          log.onChange(() => {
            if (log.value().status.variant === "success") resolve();
          }),
        ),
      );
      log.setFilter({ ...ZERO_FILTER, search: { text: "ERROR", mode: "text" } });
      await filled;
      expect(log.stalled).toBe(false);
      const held = entriesOf(log).length;
      expect(held).toBe(10);
      await until(
        () => log.loadOlder(),
        () => log.stalled,
      );
      expect(entriesOf(log)).toHaveLength(held);
    });

    // A log that keeps few lines, so a page reaches the cut while its reads stay small.
    const FEW = 10_000;

    // Resolves once done holds, checked at each change of the log, and runs step at
    // each change before then.
    const changed = async (
      log: StreamMultiChannelLog,
      done: () => boolean,
      step: () => void = () => {},
    ): Promise<void> =>
      await new Promise((resolve) => {
        const check = (): void => {
          if (!done()) return step();
          stop();
          resolve();
        };
        const stop = log.onChange(check);
        check();
      });

    // Opens a filtered log over channels whose samples do not match, except the first,
    // and returns how many samples the reads past the opening read.
    const readBack = async (
      stored: number,
      channels: number,
      text: string,
    ): Promise<{
      log: StreamMultiChannelLog;
      read: () => number;
      reads: () => number;
    }> => {
      const core = createCore({
        now: START.add(TimeSpan.seconds(stored / 10)),
        channels,
        text: (i) => (i === 0 ? "ERROR" : text),
      });
      const keys = core.data.map((c) => c.key);
      keys.forEach((k) => core.retype(k, DataType.STRING));
      let read = 0;
      const client = connect(core, {
        readLatest: async (k, count, tr) => {
          const frame = await core.readLatestTimed(k, count, tr);
          keys.forEach((key) =>
            frame.get(key).series.forEach((s) => (read += s.length)),
          );
          return frame;
        },
      });
      const log = open(core, client, { channels: keys }, undefined, FEW);
      log.setFilter({ ...ZERO_FILTER, search: { text: "ERROR", mode: "text" } });
      await changed(log, () => log.value().status.variant === "success");
      const opened = read;
      const { reads } = core;
      await changed(
        log,
        () => log.exhausted,
        () => log.loadOlder(),
      );
      expect(entriesOf(log)).toHaveLength(channels);
      return { log, read: () => read - opened, reads: () => core.reads - reads };
    };

    it("should read larger pages while the filter keeps no lines", async () => {
      const { reads } = await readBack(30_000, 1, "ok");
      // Pages of 1,000 samples take 42 reads.
      expect(reads()).toBeLessThan(25);
    });

    it("should share the larger pages among the channels it reads", async () => {
      const { read } = await readBack(15_000, 4, "ok");
      // Shared pages read 20,020 samples, and uncapped pages read 26,024.
      expect(read()).toBeLessThan(23_000);
    });

    it("should read no more samples than a page of many lines keeps", async () => {
      const { read } = await readBack(20_000, 1, "a\nb\nc\nd\ne");
      // About 11,000 samples are left, and pages grown past the cut read 32,000.
      expect(read()).toBeLessThan(20_000);
    });

    it("should page back past the lines that do not match", async () => {
      const core = createCore({
        now: START.add(TimeSpan.seconds(STORED / 10)),
        text: (i) => (i % 100 === 0 ? `ERROR ${i}` : `ok ${i}`),
      });
      const [a] = core.data.map((c) => c.key);
      core.retype(a, DataType.STRING);
      const log = open(core, connect(core), { channels: [a] });
      log.setFilter({ ...ZERO_FILTER, search: { text: "ERROR", mode: "text" } });
      const errors = textOf(core, a, STORED).filter((v) => v.startsWith("ERROR"));
      await expect.poll(() => entriesOf(log).length, POLL).toBeGreaterThan(0);
      const reached = log.reached?.valueOf();
      assert(reached != null);
      log.loadOlder();
      await expect.poll(() => log.reached?.valueOf() ?? 0n, POLL).toBeLessThan(reached);
      await until(
        () => log.loadOlder(),
        () => log.exhausted,
      );
      expect(valuesOf(entriesOf(log), a)).toEqual(errors);
      // A channel whose reads hold its oldest sample leaves nothing to search back to.
      expect(log.reached).toBeNull();
    });

    it("should page every channel back together", async () => {
      const core = deep();
      const [a, b] = core.data.map((c) => c.key);
      const log = open(core, connect(core), { channels: [a, b] });
      await settle(log, 2 * PAGE);
      await page(log, 2 * STORED);
      expect(sorted(entriesOf(log))).toBe(true);
      expect(valuesOf(entriesOf(log), b)).toEqual(textOf(core, b, STORED));
    });

    // Returns a client whose reads serve STORED samples of a at the times of time.
    const served = (core: SyntheticCore, time: (i: number) => bigint) => {
      const [a] = core.data.map((c) => c.key);
      return connect(core, {
        readLatest: async (_, count, tr) => {
          let hi = STORED;
          while (hi > 0 && time(hi - 1) >= tr.end.valueOf()) hi--;
          let lo = Math.max(0, hi - count);
          while (lo < hi && time(lo) < tr.start.valueOf()) lo++;
          const frame = new framer.Frame();
          if (hi <= lo) return frame;
          const alignment = (1n << 32n) + BigInt(lo);
          const indices = Array.from({ length: hi - lo }, (_, j) => lo + j);
          const index = indexSeries(core, alignment, indices.map(time));
          const { timeRange, clock } = index;
          frame.push(
            a,
            new Series({
              data: new Float32Array(indices),
              alignment,
              timeRange,
              clock,
            }),
          );
          frame.push(core.index.key, index);
          return await core.adapt([a], frame);
        },
      });
    };

    const all = Array.from({ length: STORED }, (_, i) => String(i));

    it("should keep every sample of a time that a page splits", async () => {
      const core = createCore();
      const [a] = core.data.map((c) => c.key);
      // Seven samples share each time, so pages split runs of one time.
      const time = (i: number): bigint => START.valueOf() + BigInt(Math.floor(i / 7));
      const log = open(core, served(core, time), { channels: [a] });
      await settle(log, PAGE);
      await page(log, STORED);
      expect(valuesOf(entriesOf(log), a)).toEqual(all);
    });

    it("should read past more samples at the oldest time than a page holds", async () => {
      const core = createCore();
      const [a] = core.data.map((c) => c.key);
      // Samples 1,000 to 3,999 share one time, and the open read holds 1,500 of them.
      const time = (i: number): bigint =>
        START.valueOf() + BigInt(i < 1_000 ? i : i < 4_000 ? 1_000 : i - 3_000);
      const log = open(core, served(core, time), { channels: [a] });
      await settle(log, PAGE);
      await page(log, STORED);
      expect(valuesOf(entriesOf(log), a)).toEqual(all);
    });

    it("should page stored channels beside a calculated channel with no history", async () => {
      const core = createCore({
        derived: true,
        now: START.add(TimeSpan.seconds(STORED / 10)),
      });
      const [a] = core.data.map((c) => c.key);
      const calculated = [core.calculated!.key];
      const client = connect(core, {
        readLatest: async (keys, count, tr) => {
          if (keys.some((k) => calculated.includes(k)))
            throw new UnsupportedError("cannot open iterator on virtual channel");
          return await core.readLatestTimed(keys, count, tr);
        },
      });
      const log = open(core, client, { channels: [a, calculated[0]] });
      await settle(log, PAGE);
      await expect.poll(() => core.streams(calculated[0]), POLL).toBe(true);
      core.advance(TimeSpan.seconds(1));
      await settle(log, PAGE + 20);
      await page(log, STORED + 20);
    });

    it("should read an older page again after a failed read, on its own", async () => {
      const core = deep();
      const [a] = core.data.map((c) => c.key);
      let failed = true;
      let failures = 0;
      const client = connect(core, {
        readLatest: async (keys, count, tr) => {
          if (failed && tr.end.valueOf() !== TimeStamp.MAX.valueOf()) {
            failures++;
            throw new Error("page unavailable");
          }
          return await core.readLatestTimed(keys, count, tr);
        },
      });
      const log = open(core, client, { channels: [a] });
      await settle(log, PAGE);
      // A log asks for older entries each time the telem changes.
      closers.push(log.onChange(() => log.loadOlder()));
      log.loadOlder();
      await expect.poll(() => failures, POLL).toBeGreaterThan(0);
      failed = false;
      await expect.poll(() => entriesOf(log).length, POLL).toBeGreaterThan(PAGE);
    });

    it("should drop a page that an eviction made stale", async () => {
      const core = deep();
      const [a] = core.data.map((c) => c.key);
      let held = false;
      const { promise: released, resolve: release } = Promise.withResolvers<void>();
      let waiting = false;
      const client = connect(core, {
        readLatest: async (keys, count, tr) => {
          if (
            held &&
            keys.includes(a) &&
            tr.end.valueOf() !== TimeStamp.MAX.valueOf()
          ) {
            waiting = true;
            await released;
          }
          return await core.readLatestTimed(keys, count, tr);
        },
      });
      const log = open(core, client, { channels: [a] }, undefined, PAGE + 500);
      await settle(log, PAGE);
      held = true;
      log.loadOlder();
      await expect.poll(() => waiting, POLL).toBe(true);
      core.advance(TimeSpan.seconds(60));
      await expect.poll(() => entriesOf(log).length, POLL).toBeLessThan(PAGE);
      release();
      held = false;
      await until(
        () => log.loadOlder(),
        () => !log.live,
      );
      expectRun(core, a, log);
    });

    it("should read older pages past maxEntries down to the first sample", async () => {
      const core = deep();
      const [a] = core.data.map((c) => c.key);
      const max = PAGE + 1_500;
      const log = open(core, connect(core), { channels: [a] }, undefined, max);
      await settle(log, PAGE);
      const [first] = textOf(core, a, STORED);
      await until(
        () => log.loadOlder(),
        () => valuesOf(entriesOf(log), a)[0] === first,
      );
      expect(log.live).toBe(false);
      expect(entriesOf(log).length).toBeLessThanOrEqual(max);
      expectRun(core, a, log);
    });

    it("should read the entries it evicted when it reads older ones", async () => {
      const core = deep();
      const [a] = core.data.map((c) => c.key);
      const log = open(core, connect(core), { channels: [a] }, undefined, 2_000);
      await settle(log, 1_800);
      const held = entriesOf(log).length;
      log.loadOlder();
      await expect.poll(() => log.live, POLL).toBe(false);
      // The page holds half of what the log keeps after an eviction.
      expect(valuesOf(entriesOf(log), a)[0]).toBe(textOf(core, a, held + 900)[0]);
      expectRun(core, a, log);
    });

    it("should read a held channel again after a fill evicts past it", async () => {
      const core = createCore();
      const [a, b] = core.data.map((c) => c.key);
      // Only a writes the newest 2,000 samples, so the fill evicts past the oldest of
      // them before it takes any sample of b.
      core.pause([b], TimeSpan.seconds(200));
      const log = open(core, connect(core), { channels: [a, b] }, undefined, 800);
      await expect.poll(() => entriesOf(log).length, POLL).toBeGreaterThan(0);
      const [newest] = textOf(core, b, 1);
      await until(
        () => log.loadOlder(),
        () => valuesOf(entriesOf(log), b).includes(newest),
      );
    });

    it("should read back to the newest samples, then go live", async () => {
      const core = deep();
      const [a] = core.data.map((c) => c.key);
      const log = open(core, connect(core), { channels: [a] }, undefined, 2_000);
      await settle(log, 1_800);
      await until(
        () => log.loadOlder(),
        () => !log.live,
      );
      core.advance(TimeSpan.seconds(1));
      await sleep.sleep(TimeSpan.milliseconds(20));
      await until(
        () => log.loadNewer(),
        () => log.live,
      );
      expectRun(core, a, log);
      expect(valuesOf(entriesOf(log), a).at(-1)).toBe(textOf(core, a, 1)[0]);
      core.advance(TimeSpan.seconds(1));
      await expect
        .poll(() => valuesOf(entriesOf(log), a).at(-1), POLL)
        .toBe(textOf(core, a, 1)[0]);
    });

    it("should show every line of a span too long for the log", async () => {
      const core = deep();
      const [a] = core.data.map((c) => c.key);
      const log = open(core, connect(core), { channels: [a] }, undefined, 2_000);
      await settle(log, 1_800);
      await until(
        () => log.loadOlder(),
        () => !log.live,
      );
      core.advance(TimeSpan.seconds(300));
      await sleep.sleep(TimeSpan.milliseconds(20));
      const seen = new Set<string>();
      await until(
        () => {
          valuesOf(entriesOf(log), a).forEach((value) => seen.add(value));
          log.loadNewer();
        },
        () => log.live,
      );
      valuesOf(entriesOf(log), a).forEach((value) => seen.add(value));
      expect(textOf(core, a, 3_000).filter((value) => !seen.has(value))).toEqual([]);
    });

    it("should find the samples that streamed past it while not live", async () => {
      const core = deep();
      const [a] = core.data.map((c) => c.key);
      const log = open(core, connect(core), { channels: [a] }, undefined, 2_000);
      await settle(log, 1_800);
      await until(
        () => log.loadOlder(),
        () => !log.live,
      );
      const { length } = entriesOf(log);
      core.advance(TimeSpan.seconds(300));
      await sleep.sleep(TimeSpan.milliseconds(20));
      expect(entriesOf(log)).toHaveLength(length);
      await until(
        () => log.loadNewer(),
        () => log.live,
      );
      expectRun(core, a, log);
      expect(valuesOf(entriesOf(log), a).at(-1)).toBe(textOf(core, a, 1)[0]);
    });

    it("should report lines that streamed past it while not live", async () => {
      const core = deep();
      const [a] = core.data.map((c) => c.key);
      let streaming = false;
      let streamed = 0;
      const client = connect(core, {
        readLatest: async (keys, count, tr) => {
          const frame = await core.readLatestTimed(keys, count, tr);
          if (streaming) {
            core.advance(TimeSpan.seconds(1));
            streamed += 10;
          }
          return frame;
        },
      });
      const log = open(core, client, { channels: [a] }, undefined, 2_000);
      await settle(log, 1_800);
      await until(
        () => log.loadOlder(),
        () => !log.live,
      );
      log.arrived();
      streaming = true;
      await until(
        () => log.loadNewer(),
        () => log.live,
      );
      streaming = false;
      expect(streamed).toBeGreaterThan(0);
      await expect.poll(() => log.arrived(), POLL).toBe(true);
    });

    it("should find samples that passed in one burst while not live", async () => {
      const core = deep();
      const [a] = core.data.map((c) => c.key);
      const log = open(core, connect(core), { channels: [a] }, undefined, 2_000);
      await settle(log, 1_800);
      await until(
        () => log.loadOlder(),
        () => !log.live,
      );
      core.advance(TimeSpan.seconds(1_100));
      await sleep.sleep(TimeSpan.milliseconds(20));
      await until(
        () => log.loadNewer(),
        () => log.live,
      );
      expectRun(core, a, log);
      expect(valuesOf(entriesOf(log), a).at(-1)).toBe(textOf(core, a, 1)[0]);
    });

    it("should know the oldest stored time", async () => {
      const core = deep();
      const [a] = core.data.map((c) => c.key);
      const log = open(core, connect(core), { channels: [a] });
      await settle(log, PAGE);
      await expect
        .poll(() => log.timeRange?.start.valueOf(), POLL)
        .toBe(START.valueOf());
      const newest = entriesOf(log).at(-1)!.timestamp.valueOf();
      expect(log.timeRange?.end.valueOf()).toBe(newest);
    });

    it("should retry the oldest stored time after a connectivity failure", async () => {
      const core = deep();
      const [a] = core.data.map((c) => c.key);
      let failed = true;
      const client = connect(core, {
        readEarliest: async (keys, count, tr) => {
          if (failed) {
            failed = false;
            throw new Unreachable();
          }
          return await core.readEarliestTimed(keys, count, tr);
        },
      });
      const log = open(core, client, { channels: [a] });
      await settle(log, PAGE);
      await expect
        .poll(() => log.timeRange?.start.valueOf(), POLL)
        .toBe(START.valueOf());
    });

    it("should read the oldest stored time again once samples arrive", async () => {
      const core = deep();
      const [a] = core.data.map((c) => c.key);
      let empty = true;
      const client = connect(core, {
        readEarliest: async (keys, count, tr) =>
          empty ? new framer.Frame() : await core.readEarliestTimed(keys, count, tr),
      });
      const log = open(core, client, { channels: [a] });
      await settle(log, PAGE);
      expect(log.timeRange).toBeNull();
      empty = false;
      core.advance(TimeSpan.seconds(31));
      await expect
        .poll(() => log.timeRange?.start.valueOf(), POLL)
        .toBe(START.valueOf());
    });

    it("should have no time range before a channel holds samples", async () => {
      const core = createCore({ now: START });
      const [a] = core.data.map((c) => c.key);
      const log = open(core, connect(core), { channels: [a] });
      log.value();
      await expect.poll(() => core.streams(a), POLL).toBe(true);
      expect(log.timeRange).toBeNull();
    });

    it("should extend the time range to older samples than it read", async () => {
      const core = deep();
      const [a] = core.data.map((c) => c.key);
      const client = connect(core, {
        readEarliest: async (keys) => await core.readLatestTimed(keys, 1),
      });
      const log = open(core, client, { channels: [a] });
      await settle(log, PAGE);
      await expect.poll(() => log.timeRange, POLL).not.toBeNull();
      expect(log.timeRange?.start.valueOf()).toBe(
        entriesOf(log)[0].timestamp.valueOf(),
      );
    });

    it("should notify when samples outside the entries move the time range", async () => {
      const core = deep();
      const [a] = core.data.map((c) => c.key);
      const log = open(core, connect(core), { channels: [a] }, undefined, 2_000);
      await settle(log, 1_800);
      await until(
        () => log.loadOlder(),
        () => !log.live,
      );
      await sleep.sleep(TimeSpan.milliseconds(20));
      const end = log.timeRange?.end.valueOf();
      const onChange = vi.fn();
      closers.push(log.onChange(onChange));
      core.advance(TimeSpan.seconds(1));
      await expect.poll(() => onChange.mock.calls.length, POLL).toBeGreaterThan(0);
      expect(log.timeRange?.end.valueOf()).toBeGreaterThan(end!);
    });

    it("should not read the oldest time again for samples it did not store", async () => {
      const core = deep();
      const [a] = core.data.map((c) => c.key);
      let reads = 0;
      const client = connect(core, {
        readEarliest: async () => {
          reads++;
          return new framer.Frame();
        },
      });
      const log = open(core, client, { channels: [a] });
      await settle(log, PAGE);
      await sleep.sleep(TimeSpan.milliseconds(20));
      const opened = reads;
      core.advance(TimeSpan.seconds(1));
      await expect.poll(() => entriesOf(log).length, POLL).toBeGreaterThan(PAGE);
      core.advance(TimeSpan.seconds(1));
      await expect.poll(() => entriesOf(log).length, POLL).toBeGreaterThan(PAGE + 10);
      await sleep.sleep(TimeSpan.milliseconds(20));
      expect(reads).toBe(opened);
    });

    it("should drop a read of the oldest time from before the channels changed", async () => {
      const core = deep();
      const [a, b] = core.data.map((c) => c.key);
      const { promise: released, resolve: release } = Promise.withResolvers<void>();
      let reads = 0;
      const client = connect(core, {
        readEarliest: async (keys, count, tr) => {
          if (++reads === 1) {
            await released;
            return await core.readEarliestTimed(keys, count, tr);
          }
          throw new AccessDeniedError("no access");
        },
      });
      const log = open(core, client, { channels: [a] });
      await settle(log, PAGE);
      await expect.poll(() => reads, POLL).toBe(1);
      log.setChannels([b]);
      release();
      await expect.poll(() => reads, POLL).toBe(2);
      await sleep.sleep(TimeSpan.milliseconds(20));
      expect(log.timeRange).toBeNull();
    });

    it("should forget the oldest stored time when the channels change", async () => {
      const core = deep();
      const [a, b] = core.data.map((c) => c.key);
      let denied = false;
      const client = connect(core, {
        readEarliest: async (keys, count, tr) => {
          if (denied) throw new AccessDeniedError("no access");
          return await core.readEarliestTimed(keys, count, tr);
        },
      });
      const log = open(core, client, { channels: [a] });
      await settle(log, PAGE);
      await expect.poll(() => log.timeRange, POLL).not.toBeNull();
      denied = true;
      log.setChannels([b]);
      expect(log.timeRange).toBeNull();
    });

    it("should not repeat a read of the oldest time that the Core refused", async () => {
      const core = deep();
      const [a] = core.data.map((c) => c.key);
      let reads = 0;
      const client = connect(core, {
        readEarliest: async () => {
          reads++;
          throw new AccessDeniedError("no access");
        },
      });
      const log = open(core, client, { channels: [a] });
      await settle(log, PAGE);
      await expect.poll(() => reads, POLL).toBe(1);
      core.advance(TimeSpan.seconds(1));
      await expect.poll(() => entriesOf(log).length, POLL).toBeGreaterThan(PAGE);
      expect(reads).toBe(1);
    });

    it("should be exhausted with no channels", () => {
      const core = createCore();
      const log = open(core, connect(core));
      expect(log.exhausted).toBe(true);
    });

    it("should be exhausted when a stored channel holds no samples", async () => {
      const core = createCore({ now: START });
      const [a] = core.data.map((c) => c.key);
      const log = open(core, connect(core), { channels: [a] });
      expect(log.exhausted).toBe(false);
      log.value();
      await expect.poll(() => log.exhausted, POLL).toBe(true);
    });

    it("should be exhausted with no client", () => {
      const core = createCore();
      const [a] = core.data.map((c) => c.key);
      expect(open(core, null, { channels: [a] }).exhausted).toBe(true);
    });

    it("should be exhausted when a channel fails to resolve for good", async () => {
      const core = createCore();
      const log = open(core, connect(core), { channels: [999_999] });
      expect(log.exhausted).toBe(false);
      log.value();
      await expect.poll(() => log.exhausted, POLL).toBe(true);
    });

    it("should be exhausted when no channel stores samples", async () => {
      const core = createCore({ derived: true });
      const { virtual } = core;
      assert(virtual != null);
      const log = open(core, connect(core), { channels: [virtual.key] });
      log.value();
      await expect.poll(() => core.streams(virtual.key), POLL).toBe(true);
      expect(log.exhausted).toBe(true);
    });

    it("should be exhausted only once no stored sample waits for its time", async () => {
      const core = createCore();
      const [a] = core.data.map((c) => c.key);
      const statuses: status.Crude[] = [];
      let calls = 0;
      // The reads bring no time, and a read of the clock brings no samples, so the
      // samples wait for one until the log drops them.
      const client = connect(core, {
        readLatest: async (keys, count, tr) => {
          calls++;
          return core.readLatest(
            keys.filter((key) => key !== core.index.key),
            count,
            tr,
          );
        },
      });
      const log = open(
        core,
        client,
        { channels: [a] },
        { onStatusChange: (s) => statuses.push(s) },
      );
      log.value();
      await expect.poll(() => calls, POLL).toBeGreaterThan(0);
      expect(log.exhausted).toBe(false);
      core.pause([a], PAST_WAIT_LIMIT);
      await expect.poll(() => statuses.length, POLL).toBe(1);
      // No sample has a time, so there is no time to read an older page from.
      expect(log.exhausted).toBe(true);
    });

    it("should not be exhausted while older samples are stored", async () => {
      const core = deep();
      const [a] = core.data.map((c) => c.key);
      const log = open(core, connect(core), { channels: [a] });
      await settle(log, PAGE);
      expect(log.exhausted).toBe(false);
    });

    it("should have no time range for virtual channels", async () => {
      const core = createCore({ derived: true });
      const log = open(core, connect(core), { channels: [core.virtual!.key] });
      log.value();
      await expect.poll(() => core.streams(core.virtual!.key), POLL).toBe(true);
      expect(log.timeRange).toBeNull();
    });

    it("should keep virtual lines that stream past a log that is not live", async () => {
      const core = createCore({
        derived: true,
        now: START.add(TimeSpan.seconds(STORED / 10)),
      });
      const [a] = core.data.map((c) => c.key);
      const { key } = core.virtual!;
      const log = open(core, connect(core), { channels: [a, key] }, undefined, 2_000);
      await settle(log, 1_800);
      await expect.poll(() => core.streams(key), POLL).toBe(true);
      await until(
        () => log.loadOlder(),
        () => !log.live,
      );
      core.advance(TimeSpan.seconds(5));
      await sleep.sleep(TimeSpan.milliseconds(20));
      expect(valuesOf(entriesOf(log), key)).toEqual([]);
      await until(
        () => log.loadNewer(),
        () => log.live,
      );
      expect(valuesOf(entriesOf(log), key).length).toBeGreaterThan(0);
      expect(sorted(entriesOf(log))).toBe(true);
    });

    it("should show every skipped and stored line when they outgrow the log", async () => {
      const core = createCore({
        derived: true,
        now: START.add(TimeSpan.seconds(STORED / 10)),
      });
      const [a] = core.data.map((c) => c.key);
      const { key } = core.virtual!;
      const client = connect(core);
      const log = open(core, client, { channels: [a, key] }, undefined, 2_000);
      const witness = open(core, client, { channels: [key] });
      witness.value();
      await settle(log, 1_800);
      await expect.poll(() => core.streams(key), POLL).toBe(true);
      await until(
        () => log.loadOlder(),
        () => !log.live,
      );
      core.advance(TimeSpan.seconds(150));
      await sleep.sleep(TimeSpan.milliseconds(20));
      const stored = new Set<string>();
      const virtual = new Set<string>();
      const see = (): void => {
        valuesOf(entriesOf(log), a).forEach((value) => stored.add(value));
        valuesOf(entriesOf(log), key).forEach((value) => virtual.add(value));
      };
      await until(
        () => {
          see();
          log.loadNewer();
        },
        () => log.live,
      );
      see();
      expect(textOf(core, a, 1_500).filter((value) => !stored.has(value))).toEqual([]);
      expect([...virtual]).toEqual(valuesOf(entriesOf(witness), key));
    });

    it("should cap skipped lines, not samples", async () => {
      const core = createCore({
        derived: true,
        now: START.add(TimeSpan.seconds(STORED / 10)),
        text: (i) => `${i}\n${i}`,
      });
      const [a] = core.data.map((c) => c.key);
      const { key } = core.virtual!;
      core.retype(key, DataType.STRING);
      const log = open(core, connect(core), { channels: [a, key] }, undefined, 2_000);
      await settle(log, 1_800);
      await expect.poll(() => core.streams(key), POLL).toBe(true);
      await until(
        () => log.loadOlder(),
        () => !log.live,
      );
      core.advance(TimeSpan.seconds(1_000));
      await sleep.sleep(TimeSpan.milliseconds(20));
      const samples = new Set<string>();
      await until(
        () => {
          valuesOf(entriesOf(log), key).forEach((value) => samples.add(value));
          log.loadNewer();
        },
        () => log.live,
      );
      valuesOf(entriesOf(log), key).forEach((value) => samples.add(value));
      expect(samples.size).toBeGreaterThan(0);
      expect(samples.size).toBeLessThanOrEqual(1_000);
    });

    it("should go live while samples stream during its reads", async () => {
      const core = deep();
      const [a] = core.data.map((c) => c.key);
      let streaming = false;
      const client = connect(core, {
        readLatest: async (keys, count, tr) => {
          const frame = await core.readLatestTimed(keys, count, tr);
          if (streaming) core.advance(TimeSpan.seconds(1));
          return frame;
        },
      });
      const log = open(core, client, { channels: [a] }, undefined, 2_000);
      await settle(log, 1_800);
      await until(
        () => log.loadOlder(),
        () => !log.live,
      );
      streaming = true;
      await until(
        () => log.loadNewer(),
        () => log.live,
      );
      streaming = false;
      await sleep.sleep(TimeSpan.milliseconds(20));
      expectRun(core, a, log);
      expect(valuesOf(entriesOf(log), a).at(-1)).toBe(textOf(core, a, 1)[0]);
    });

    it("should show every line of a multiline tail that outgrows the log", async () => {
      const core = createCore({
        now: START.add(TimeSpan.seconds(STORED / 10)),
        text: (i) => Array(20).fill(i).join("\n"),
      });
      const [a] = core.data.map((c) => c.key);
      core.retype(a, DataType.STRING);
      const log = open(core, connect(core), { channels: [a] }, undefined, 2_000);
      await expect.poll(() => entriesOf(log).length, POLL).toBeGreaterThan(0);
      await until(
        () => log.loadOlder(),
        () => !log.live,
      );
      core.advance(TimeSpan.seconds(30));
      await sleep.sleep(TimeSpan.milliseconds(20));
      const seen = new Set<string>();
      await until(
        () => {
          valuesOf(entriesOf(log), a).forEach((value) => seen.add(value));
          log.loadNewer();
        },
        () => log.live,
      );
      valuesOf(entriesOf(log), a).forEach((value) => seen.add(value));
      const newest = textOf(core, a, 300).map((text) => text.split("\n")[0]);
      expect(newest.filter((value) => !seen.has(value))).toEqual([]);
    });

    it("should keep the view when an older page outgrows the log", async () => {
      const core = createCore({
        now: START.add(TimeSpan.seconds(STORED / 10)),
        text: (i) => Array(5).fill(i).join("\n"),
      });
      const [a] = core.data.map((c) => c.key);
      core.retype(a, DataType.STRING);
      const log = open(core, connect(core), { channels: [a] }, undefined, 2_000);
      await expect.poll(() => entriesOf(log).length, POLL).toBeGreaterThan(0);
      await expect.poll(() => log.value().status.variant, POLL).toBe("success");
      const [oldest] = valuesOf(entriesOf(log), a);
      log.loadOlder();
      await expect.poll(() => log.live, POLL).toBe(false);
      expect(valuesOf(entriesOf(log), a)).toContain(oldest);
    });

    it("should read older samples of a channel that first arrived in a newer read", async () => {
      const core = deep();
      const [a, b] = core.data.map((c) => c.key);
      let hidden = true;
      const client = connect(core, {
        readLatest: async (keys, count, tr) =>
          await core.readLatestTimed(
            hidden ? keys.filter((key) => key !== b) : keys,
            count,
            tr,
          ),
      });
      const log = open(core, client, { channels: [a, b] }, undefined, 2_000);
      await settle(log, 1_800);
      await until(
        () => log.loadOlder(),
        () => !log.live,
      );
      hidden = false;
      await until(
        () => log.loadNewer(),
        () => log.live,
      );
      const [first] = valuesOf(entriesOf(log), b);
      expect(first).toBeDefined();
      await until(
        () => log.loadOlder(),
        () => valuesOf(entriesOf(log), b)[0] !== first,
      );
    });

    it("should stay live when it resumes during an older read", async () => {
      const core = deep();
      const [a] = core.data.map((c) => c.key);
      const { promise: released, resolve: release } = Promise.withResolvers<void>();
      let waiting = false;
      const client = connect(core, {
        readLatest: async (keys, count, tr) => {
          if (keys.includes(a) && tr.end.valueOf() !== TimeStamp.MAX.valueOf()) {
            waiting = true;
            await released;
          }
          return await core.readLatestTimed(keys, count, tr);
        },
      });
      const log = open(core, client, { channels: [a] }, undefined, 2_000);
      await settle(log, 1_800);
      log.loadOlder();
      await expect.poll(() => waiting, POLL).toBe(true);
      log.resume();
      release();
      await sleep.sleep(TimeSpan.milliseconds(20));
      expect(log.live).toBe(true);
      expect(log.value().status.variant).toBe("success");
    });

    it("should move past a span whose times never arrive", async () => {
      const core = deep();
      const [a] = core.data.map((c) => c.key);
      let stamped = true;
      const client = connect(core, {
        readLatest: async (keys, count, tr) =>
          stamped
            ? await core.readLatestTimed(keys, count, tr)
            : core.readLatest(keys, count, tr),
      });
      const log = open(core, client, { channels: [a] }, undefined, 2_000);
      await settle(log, 1_800);
      await until(
        () => log.loadOlder(),
        () => !log.live,
      );
      // The last step can start a read. A read that runs through the switch waits out
      // real timers, which blocks loadNewer.
      await expect.poll(() => log.value().status.variant, POLL).toBe("success");
      stamped = false;
      vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
      try {
        await until(
          () => {
            log.loadNewer();
            vi.advanceTimersByTime(PAST_WAIT_LIMIT.milliseconds);
          },
          () => log.live,
        );
      } finally {
        vi.useRealTimers();
      }
    });

    it("should end a read that waits for times when the feed closes", async () => {
      const core = deep();
      const [a] = core.data.map((c) => c.key);
      let stamped = true;
      const client = telemTest.createClient(core, {
        ...OPTIONS,
        readLatest: async (keys, count, tr) =>
          stamped
            ? await core.readLatestTimed(keys, count, tr)
            : core.readLatest(keys, count, tr),
      });
      const log = open(core, client, { channels: [a] });
      await settle(log, PAGE);
      stamped = false;
      const subscribe = vi.spyOn(client.feed, "subscribe");
      log.loadOlder();
      const read = subscribe.mock.results[0].value as framer.Subscription;
      await expect.poll(() => read.value(a).status.variant, POLL).toBe("success");
      const rejections: unknown[] = [];
      const onRejection = (reason: unknown): void => {
        rejections.push(reason);
      };
      process.on("unhandledRejection", onRejection);
      try {
        // The telemetry provider closes the feed, then swaps out the log.
        const closed = client.feed.close();
        log.cleanup();
        await closed;
        await sleep.sleep(TimeSpan.milliseconds(20));
      } finally {
        process.off("unhandledRejection", onRejection);
      }
      expect(rejections).toEqual([]);
    });

    it("should return to the newest samples when it resumes", async () => {
      const core = deep();
      const [a] = core.data.map((c) => c.key);
      const log = open(core, connect(core), { channels: [a] }, undefined, 2_000);
      await settle(log, 1_800);
      await until(
        () => log.loadOlder(),
        () => !log.live,
      );
      log.resume();
      expect(log.live).toBe(true);
      await expect
        .poll(() => valuesOf(entriesOf(log), a).at(-1), POLL)
        .toBe(textOf(core, a, 1)[0]);
      expectRun(core, a, log);
    });

    it("should report loading while a page reads", async () => {
      const core = deep();
      const [a] = core.data.map((c) => c.key);
      const { promise: released, resolve: release } = Promise.withResolvers<void>();
      const client = connect(core, {
        readLatest: async (keys, count, tr) => {
          if (keys.includes(a) && tr.end.valueOf() !== TimeStamp.MAX.valueOf())
            await released;
          return await core.readLatestTimed(keys, count, tr);
        },
      });
      const log = open(core, client, { channels: [a] });
      await settle(log, PAGE);
      expect(log.value().status.variant).toBe("success");
      const onChange = vi.fn();
      closers.push(log.onChange(onChange));
      log.loadOlder();
      expect(onChange).toHaveBeenCalledOnce();
      expect(log.value().status.variant).toBe("loading");
      release();
      await settle(log, PAGE + 999);
      expect(log.value().status.variant).toBe("success");
    });

    it("should stop reporting loading when a page read fails", async () => {
      const core = deep();
      const [a] = core.data.map((c) => c.key);
      const client = connect(core, {
        readLatest: async (keys, count, tr) => {
          if (keys.includes(a) && tr.end.valueOf() !== TimeStamp.MAX.valueOf())
            throw new Error("page unavailable");
          return await core.readLatestTimed(keys, count, tr);
        },
      });
      const log = open(core, client, { channels: [a] });
      await settle(log, PAGE);
      const onChange = vi.fn();
      closers.push(log.onChange(onChange));
      log.loadOlder();
      expect(log.value().status.variant).toBe("loading");
      await expect
        .poll(() => onChange.mock.calls.length, POLL)
        .toBeGreaterThanOrEqual(2);
      expect(log.value().status.variant).toBe("success");
    });

    it("should report loading while it reads a failed page again", async () => {
      const core = deep();
      const [a] = core.data.map((c) => c.key);
      const statuses: status.Crude[] = [];
      const client = connect(core, {
        readLatest: async (keys, count, tr) => {
          if (keys.includes(a) && tr.end.valueOf() !== TimeStamp.MAX.valueOf())
            throw new Error("page unavailable");
          return await core.readLatestTimed(keys, count, tr);
        },
      });
      const log = open(
        core,
        client,
        { channels: [a] },
        { onStatusChange: (s) => statuses.push(s) },
      );
      await settle(log, PAGE);
      log.loadOlder();
      await expect.poll(() => statuses.length, POLL).toBe(1);
      await expect
        .poll(() => {
          log.loadOlder();
          return log.value().status.variant;
        }, POLL)
        .toBe("loading");
    });

    it("should post a failed page read once, then read the page again", async () => {
      const core = deep();
      const [a] = core.data.map((c) => c.key);
      let failed = true;
      const client = connect(core, {
        readLatest: async (keys, count, tr) => {
          if (
            failed &&
            keys.includes(a) &&
            tr.end.valueOf() !== TimeStamp.MAX.valueOf()
          )
            throw new Error("page unavailable");
          return await core.readLatestTimed(keys, count, tr);
        },
      });
      const statuses: status.Crude[] = [];
      const log = open(
        core,
        client,
        { channels: [a] },
        {
          onStatusChange: (s) => statuses.push(s),
        },
      );
      await settle(log, PAGE);
      log.loadOlder();
      await expect.poll(() => statuses.length, POLL).toBe(1);
      expect(statuses[0]).toMatchObject({
        variant: "error",
        description: "Page unavailable",
      });
      failed = false;
      await page(log, STORED);
      expect(statuses).toHaveLength(1);
    });

    it("should notify once a failed page read can run again", async () => {
      const core = deep();
      const [a] = core.data.map((c) => c.key);
      let failed = true;
      const client = connect(core, {
        readLatest: async (keys, count, tr) => {
          if (
            failed &&
            keys.includes(a) &&
            tr.end.valueOf() !== TimeStamp.MAX.valueOf()
          )
            throw new Error("page unavailable");
          return await core.readLatestTimed(keys, count, tr);
        },
      });
      const statuses: status.Crude[] = [];
      const log = open(
        core,
        client,
        { channels: [a] },
        { onStatusChange: (s) => statuses.push(s) },
      );
      await settle(log, PAGE);
      // A consumer that reads older pages only when the log notifies.
      closers.push(log.onChange(() => log.loadOlder()));
      log.loadOlder();
      await expect.poll(() => statuses.length, POLL).toBe(1);
      failed = false;
      await settle(log, PAGE + 999);
    });

    it("should wait for a page while its stream is down", async () => {
      const core = deep();
      const [a] = core.data.map((c) => c.key);
      const retries: Error[] = [];
      const client = connect(core, { onRetry: (e) => retries.push(e) });
      const log = open(core, client, { channels: [a] });
      await settle(log, PAGE);
      core.disconnect();
      await expect.poll(() => log.value().status.variant, POLL).toBe("warning");
      log.loadOlder();
      await expect.poll(() => retries.length, POLL).toBeGreaterThan(0);
      core.reconnect();
      await page(log, STORED);
    });

    it("should read no older page of a virtual channel", async () => {
      const core = createCore({ derived: true });
      const { key } = core.virtual!;
      const log = open(core, connect(core), { channels: [key] });
      log.value();
      await expect.poll(() => core.streams(key), POLL).toBe(true);
      core.advance(TimeSpan.seconds(1));
      await settle(log, 10);
      const { reads } = core;
      log.loadOlder();
      await sleep.sleep(TimeSpan.milliseconds(50));
      expect(core.reads).toBe(reads);
    });
  });

  it("should clear its entries and stop on cleanup", async () => {
    const core = createCore();
    const client = connect(core);
    const [a] = core.data.map((c) => c.key);
    const log = open(core, client, { channels: [a] });
    const witness = open(core, client, { channels: [a] });
    await settle(log, HISTORY);
    await settle(witness, HISTORY);
    const handler = vi.fn();
    log.onChange(handler);
    log.cleanup();
    core.advance(TimeSpan.seconds(1));
    // The witness shares the stream, so the samples reached every subscription.
    await settle(witness, HISTORY + 10);
    expect(handler).not.toHaveBeenCalled();
  });

  it("should post the error of a channel it cannot retrieve", async () => {
    const core = createCore();
    const statuses: status.Crude[] = [];
    const client = connect(core);
    vi.spyOn(client.channels, "retrieve").mockRejectedValue(
      new AccessDeniedError("no access to the channel"),
    );
    const log = open(
      core,
      client,
      { channels: [core.data[0].key] },
      { onStatusChange: (s) => statuses.push(s) },
    );
    log.value();
    await expect.poll(() => statuses.length, POLL).toBe(1);
    expect(statuses[0]).toMatchObject({
      variant: "error",
      message: "Failed to read channel data",
      description: "You do not have permission to do that. No access to the channel",
    });
  });

  it("should show the channels beside a deleted one and post nothing", async () => {
    const core = createCore();
    const [a] = core.data.map((c) => c.key);
    const statuses: status.Crude[] = [];
    const client = connect(core);
    const retrieve = vi.spyOn(client.channels, "retrieve");
    const log = open(
      core,
      client,
      { channels: [999, a] },
      { onStatusChange: (s) => statuses.push(s) },
    );
    await settle(log, HISTORY);
    expect(log.value().status).toBe(telem.DELETED_STATUS);
    expect(statuses).toEqual([]);
    // A deleted channel never comes back, so the log does not retrieve it again.
    expect(retrieve).toHaveBeenCalledTimes(2);
  });

  it("should drop a channel deleted while it streams and go on with the others", async () => {
    const core = createCore();
    const [a, b] = core.data.map((c) => c.key);
    const statuses: status.Crude[] = [];
    const log = open(
      core,
      connect(core),
      { channels: [a, b] },
      { onStatusChange: (s) => statuses.push(s) },
    );
    await settle(log, 2 * HISTORY);
    core.delete(a);
    await settle(log, HISTORY);
    expect(valuesOf(entriesOf(log), a)).toEqual([]);
    expect(log.value().status).toBe(telem.DELETED_STATUS);
    core.advance(TimeSpan.seconds(1));
    await settle(log, HISTORY + 10);
    expect(valuesOf(entriesOf(log), b)).toEqual(textOf(core, b, HISTORY + 10));
    expect(statuses).toEqual([]);
  });

  it("should drop a channel deleted while another one still resolves", async () => {
    const core = createCore();
    const [a, b] = core.data.map((c) => c.key);
    const client = connect(core);
    const { promise: released, resolve: release } = Promise.withResolvers<void>();
    const { retrieve } = client.channels;
    const resolved = vi.fn();
    vi.spyOn(client.channels, "retrieve").mockImplementation(async (key) => {
      if (key === b) await released;
      const ch = await retrieve(key);
      resolved(key);
      return ch;
    });
    const log = open(core, client, { channels: [a, b] });
    log.value();
    await expect.poll(() => resolved.mock.calls, POLL).toEqual([[a]]);
    core.delete(a);
    release();
    await settle(log, HISTORY);
    expect(valuesOf(entriesOf(log), b)).toEqual(textOf(core, b, HISTORY));
    expect(log.value().status).toBe(telem.DELETED_STATUS);
  });

  it("should report the worst status of its channels", async () => {
    const core = createCore();
    const [a, b] = core.data.map((c) => c.key);
    const log = open(core, connect(core), { channels: [a, 999, b] });
    expect(log.value().status.variant).toBe("loading");
    await settle(log, 2 * HISTORY);
    expect(log.value().status).toBe(telem.DELETED_STATUS);
    log.setChannels([a, b]);
    await expect.poll(() => log.value().status.variant, POLL).toBe("success");
  });

  it("should report a disconnected status once instead of throwing", () => {
    const statuses: status.Crude[] = [];
    const log = open(
      createCore(),
      null,
      { channels: [1] },
      { onStatusChange: (s) => statuses.push(s) },
    );
    expect(entriesOf(log)).toEqual([]);
    expect(entriesOf(log)).toEqual([]);
    expect(statuses).toEqual([telem.DISCONNECTED_STATUS]);
  });
});

describe("StreamMultiChannelLog with a Core", () => {
  const admin = createTestClient();
  const closers: Array<() => Promise<void> | void> = [];
  afterEach(async () => {
    for (const close of closers.splice(0).reverse()) await close();
  });

  const open = (c: Synnax, keys: channel.Key[]): StreamMultiChannelLog => {
    const feed = c.openFeed();
    closers.push(async () => await feed.close());
    const log = new StreamMultiChannelLog(
      {
        feed,
        channels: c.channels,
        timesWithData: async (tr, key) => await c.timesWithData(tr, key),
        now: () => TimeStamp.now(),
      },
      { channels: keys },
    );
    closers.push(() => log.cleanup());
    log.value();
    return log;
  };

  it("should show the history of a stored channel", async () => {
    const data = await admin.channels.create({
      name: id.create(),
      dataType: DataType.FLOAT64,
    });
    expect(data.virtual).toBe(false);
    const start = TimeStamp.now().sub(TimeSpan.seconds(10));
    const time = [0, 1, 2].map((i) => start.add(TimeSpan.milliseconds(i)));
    await admin.write(start, { time, [data.key]: [1, 2, 3] });
    const log = open(admin, [data.key]);
    await expect
      .poll(() => valuesOf(log.value().data, data.key), {
        timeout: 10_000,
        interval: 20,
      })
      .toEqual(["1", "2", "3"]);
    expect(stampsOf(log.value().data)).toEqual(time.map((t) => t.valueOf()));
    expect(log.timeRange?.start.valueOf()).toBe(start.valueOf());
  });

  it("should show each output of a two-clock calculation once as it goes on, with its time", async () => {
    const [a, b] = await Promise.all([
      newStoredChannel(admin),
      newStoredChannel(admin),
    ]);
    const output = await newCalculatedChannel(admin, `return ${a.name} + ${b.name}`);
    const start = TimeStamp.now().sub(TimeSpan.seconds(100));
    const writer = await admin.openWriter([a.key, b.key]);
    closers.push(async () => await writer.close());
    const write = async (from: number, to: number): Promise<void> => {
      const samples = Array.from({ length: to - from }, (_, i) => from + i);
      const stamps = samples.map((i) => start.add(TimeSpan.milliseconds(100 * i)));
      await writer.write({
        time: stamps,
        [a.key]: samples,
        [b.key]: samples,
      });
    };
    await write(0, 400);
    await writer.commit();
    const log = open(admin, [output.key]);
    const expectOutputs = async (count: number): Promise<void> => {
      const samples = Array.from({ length: count }, (_, i) => i);
      await expect
        .poll(() => valuesOf(log.value().data, output.key), {
          timeout: 10_000,
          interval: 20,
        })
        .toEqual(samples.map((i) => String(2 * i)));
      expect(stampsOf(log.value().data)).toEqual(
        samples.map((i) => start.add(TimeSpan.milliseconds(100 * i)).valueOf()),
      );
    };
    await expectOutputs(400);
    // The stream numbers two for each output, and the page numbers one.
    await write(400, 410);
    await write(410, 450);
    await expectOutputs(450);
  });

  it("should show each output of a two-clock calculation once across older pages", async () => {
    const [a, b] = await Promise.all([
      newStoredChannel(admin),
      newStoredChannel(admin),
    ]);
    const output = await newCalculatedChannel(admin, `return ${a.name} + ${b.name}`);
    const samples = Array.from({ length: PAGE + 1_500 }, (_, i) => i);
    const start = TimeStamp.now().sub(TimeSpan.seconds(2 * samples.length));
    const stamps = samples.map((i) => start.add(TimeSpan.seconds(i)));
    await admin.write(start, {
      time: stamps,
      [a.key]: samples,
      [b.key]: samples,
    });
    const log = open(admin, [output.key]);
    const poll = { timeout: 15_000, interval: 20 };
    await expect.poll(() => log.value().data.length, poll).toBe(PAGE);
    await expect
      .poll(() => {
        log.loadOlder();
        return log.value().data.length;
      }, poll)
      .toBeGreaterThanOrEqual(samples.length);
    expect(valuesOf(log.value().data, output.key)).toEqual(
      samples.map((i) => String(2 * i)),
    );
    expect(stampsOf(log.value().data)).toEqual(stamps.map((t) => t.valueOf()));
  }, 40_000);

  it("should show the history of a calculated channel to a reader that cannot read its calculation", async () => {
    const data = await newStoredChannel(admin);
    const output = await newCalculatedChannel(admin, `return ${data.name} * 2`);
    const start = TimeStamp.now().sub(TimeSpan.seconds(10));
    const stamps = [0, 1, 2].map((i) => start.add(TimeSpan.milliseconds(i)));
    await admin.write(start, { time: stamps, [data.key]: [1, 2, 3] });
    const reader = await createTestClientWithPolicy(admin, {
      name: id.create(),
      objects: [
        channel.resourceID(data.key),
        channel.resourceID(output.key),
        framer.TYPE_RESOURCE_ID,
        user.TYPE_RESOURCE_ID,
        access.role.TYPE_RESOURCE_ID,
        access.policy.TYPE_RESOURCE_ID,
      ],
      actions: ["retrieve"],
    });
    const seen = await reader.channels.retrieve(output.key);
    expect(seen.calculated).toBe(true);
    expect(seen.payload.calculation).toBeUndefined();
    const log = open(reader, [output.key]);
    await expect
      .poll(() => log.timeRange?.start.valueOf(), { timeout: 10_000, interval: 20 })
      .toBe(start.valueOf());
  });
});

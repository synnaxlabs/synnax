// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Unreachable } from "@synnaxlabs/freighter";
import {
  type breaker,
  Rate,
  Series,
  Size,
  sleep,
  TimeRange,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import type { channel } from "@/channel";
import { framer } from "@/framer";
import { block } from "@/framer/cache/block";
import { grid } from "@/framer/cache/grid";
import { join as cacheJoin } from "@/framer/cache/join";
import { reader as cacheReader } from "@/framer/cache/reader";
import { store as cacheStore } from "@/framer/cache/store";
import { streamer as cacheStreamer } from "@/framer/cache/streamer";
import { createOpener } from "@/framer/cache/testutil";
import { UnsupportedError } from "@/index";
import { SyntheticCore, type SyntheticCoreProps } from "@/testutil";

const START = TimeStamp.seconds(1_000_000);
const POLL = { timeout: 5000, interval: 5 };
const BREAKER: breaker.Config = {
  baseInterval: TimeSpan.milliseconds(10),
  maxInterval: TimeSpan.milliseconds(50),
};

const createCore = (props: Partial<SyntheticCoreProps> = {}): SyntheticCore =>
  new SyntheticCore({
    rate: Rate.hz(100),
    start: START,
    now: START.add(TimeSpan.minutes(10)),
    ...props,
  });

interface JoinerOptions {
  breaker?: breaker.Config;
  readRemote?: cacheReader.Remote;
  budget?: Size;
}

// Wires a joiner to the Core as a feed does.
const createJoiner = (
  core: SyntheticCore,
  {
    breaker = BREAKER,
    readRemote = async (tr, keys, reduction) =>
      await core.readTimed(tr, keys, reduction),
    budget,
  }: JoinerOptions = {},
) => {
  const store = new cacheStore.Store({ now: core.now, budget });
  const joins = new cacheJoin.Joins(store);
  const reader = new cacheReader.Reader({
    readRemote,
    retrieveChannels: core.retrieveChannels,
    store,
    batchDebounce: TimeSpan.milliseconds(5),
    now: core.now,
  });
  const streamer = new cacheStreamer.Multiplexed({
    store,
    joins,
    onWait: (indexes) => joiner.wake(indexes),
    openStreamer: createOpener(core, breaker),
    removalDelay: TimeSpan.ZERO,
    breaker,
  });
  const joiner = new cacheJoin.Joiner({
    joins,
    reader,
    streamer,
    now: core.now,
    breaker,
  });
  // Streams the channel with its index and joins them, as a subscription does.
  const join = (
    ch: channel.Key,
    index: channel.Key,
    landed: () => void = () => {},
  ): (() => void) => {
    const demand = streamer.demand([ch, index], () => {});
    const leave = joiner.join(ch, index, landed);
    return () => {
      leave();
      demand.close();
    };
  };
  const dispose = async (): Promise<void> => {
    joiner.close();
    await streamer.close();
    await reader.close();
    joins.close();
    store.close();
  };
  return { store, joins, joiner, streamer, join, [Symbol.asyncDispose]: dispose };
};

// Advances the Core's clock by 50ms on each tick of the real clock. Returns a function
// that stops it, and dispose calls it.
const tick = (core: SyntheticCore): (() => void) & Disposable => {
  const id = setInterval(() => core.advance(TimeSpan.milliseconds(50)), 2);
  const stop = (): void => clearInterval(id);
  return Object.assign(stop, { [Symbol.dispose]: stop });
};

// Pins the channel's raw block of the Core's clock, as a subscription to it does.
const pinOpen = (store: cacheStore.Store, core: SyntheticCore, ch: channel.Key): void =>
  store.repin(new Set(), new Set([store.raw(ch, block.rawTile(core.now()))]));

// Returns the count of samples the block holds.
const countOf = (b: block.Raw | null): number =>
  b == null ? 0 : b.seriesIn(TimeRange.MAX).reduce((n, s) => n + s.length, 0);

// Returns true when the stream writes a data channel into an open block, and the
// block of its index holds the stamps of each of its series.
const paired = (
  store: cacheStore.Store,
  data: channel.Key,
  index: channel.Key,
): boolean => {
  const x = store.open(data);
  const y = x == null ? null : store.findRaw(index, x.tile);
  if (x == null || y == null) return false;
  const series = x.seriesIn(TimeRange.MAX);
  return series.length > 0 && series.every((s) => y.stampsOf(s)?.length === s.length);
};

describe("Joiner", () => {
  it("should land a member once the stream acks it and its index", async () => {
    const core = createCore();
    const [index, data] = [core.index.key, core.data[0].key];
    await using h = createJoiner(core);
    let landings = 0;
    h.join(data, index, () => landings++);
    using _ = tick(core);
    await expect.poll(() => countOf(h.store.open(data)), POLL).toBeGreaterThan(0);
    expect(h.joins.joined(data)).toBe(true);
    expect(landings).toBeGreaterThan(0);
    await expect.poll(() => paired(h.store, data, index), POLL).toBe(true);
  });

  it("should hold every sample of a channel written apart from its index after its catch-up read", async () => {
    const core = createCore({ dataFramedApart: true });
    const [index, data] = [core.index.key, core.data[0].key];
    await using h = createJoiner(core);
    h.join(data, index);
    await expect.poll(() => h.joins.joined(data), POLL).toBe(true);
    // The stream sends the data series with no stamps, since its frame holds no
    // series of the index.
    core.advance(TimeSpan.milliseconds(500));
    const b = h.store.raw(data, block.rawTile(core.now()));
    const written = core.read(b.range, [data]).get(data).length;
    await expect.poll(() => countOf(h.store.raw(data, b.tile)), POLL).toBe(written);
  });

  it("should land a channel written apart from its index in one read of its held frames", async () => {
    const core = createCore({ dataFramedApart: true });
    const [index, data] = [core.index.key, core.data[0].key];
    let reads = 0;
    let gate: Promise<void> | null = null;
    await using h = createJoiner(core, {
      readRemote: async (tr, keys, reduction) => {
        if (keys.includes(data)) {
          reads++;
          await gate;
        }
        return await core.readTimed(tr, keys, reduction);
      },
    });
    h.join(data, index);
    await expect.poll(() => h.joins.joined(data), POLL).toBe(true);
    const first = reads;
    let open = (): void => {};
    gate = new Promise((resolve) => (open = resolve));
    // A frame with no stamps sends the member back to wait, and its read waits at the
    // gate while the member holds the frames that follow.
    core.advance(TimeSpan.milliseconds(50));
    await expect.poll(() => reads, POLL).toBe(first + 1);
    for (let i = 0; i < 50; i++) core.advance(TimeSpan.milliseconds(50));
    await expect.poll(() => h.joins.held(data).length, POLL).toBeGreaterThanOrEqual(50);
    gate = null;
    open();
    // The read runs after every held frame, so it holds them all, and the member
    // lands.
    await expect.poll(() => h.joins.joined(data), POLL).toBe(true);
    expect(reads - first).toBe(1);
    const b = h.store.raw(data, block.rawTile(core.now()));
    const written = core.read(b.range, [data]).get(data).length;
    expect(countOf(h.store.raw(data, b.tile))).toBe(written);
  });

  it("should back off the reads of a channel always written apart from its index", async () => {
    const core = createCore({ dataFramedApart: true });
    const [index, data] = [core.index.key, core.data[0].key];
    let reads = 0;
    await using h = createJoiner(core, {
      readRemote: async (tr, keys, reduction) => {
        if (keys.includes(data)) reads++;
        return await core.readTimed(tr, keys, reduction);
      },
    });
    h.join(data, index);
    await expect.poll(() => h.joins.joined(data), POLL).toBe(true);
    const first = reads;
    const start = performance.now();
    for (let i = 0; i < 100; i++) {
      core.advance(TimeSpan.milliseconds(50));
      await sleep.sleep(TimeSpan.milliseconds(5));
    }
    // Each frame sends the member back to wait, and each landing bounces, so reads
    // come at most once per back-off: three steps to the 50ms cap, then one per cap.
    const elapsed = performance.now() - start;
    expect(reads - first).toBeLessThanOrEqual(Math.ceil(elapsed / 50) + 4);
    const b = h.store.raw(data, block.rawTile(core.now()));
    const written = core.read(b.range, [data]).get(data).length;
    await expect.poll(() => countOf(h.store.raw(data, b.tile)), POLL).toBe(written);
  });

  describe("a sample in an unread block that a window holds", () => {
    const EDGE = grid.tileRange({
      level: block.RAW_LEVEL,
      tile: block.rawTile(START.add(TimeSpan.minutes(10))),
    }).start;

    // Joins a channel whose writer lags behind a block edge that the commit point
    // passed, then streams samples of the block before the edge. Check gets the count
    // of reads of that block.
    const streamLate = async (
      readBefore: () => framer.Frame,
      check: (joined: () => boolean, reads: () => number) => Promise<void>,
    ): Promise<void> => {
      const core = createCore({
        now: EDGE.add(TimeSpan.milliseconds(1500)),
        lag: TimeSpan.seconds(3),
      });
      const [index, data] = [core.index.key, core.data[0].key];
      let reads = 0;
      await using h = createJoiner(core, {
        readRemote: async (tr, keys, reduction) => {
          if (!tr.start.before(EDGE)) return await core.readTimed(tr, keys, reduction);
          reads++;
          return readBefore();
        },
      });
      h.join(data, index);
      await expect.poll(() => h.joins.joined(data), POLL).toBe(true);
      const held = h.store.raw(data, block.rawTile(EDGE) - 1);
      h.store.repin(new Set(), new Set([held]));
      for (let i = 0; i < 20; i++) {
        core.advance(TimeSpan.milliseconds(50));
        await sleep.sleep(TimeSpan.milliseconds(5));
      }
      await check(
        () => h.joins.joined(data),
        () => reads,
      );
    };

    it("should read the block once when the read misses the sample", async () => {
      await streamLate(
        () => new framer.Frame(),
        async (joined, reads) => {
          await expect.poll(joined, POLL).toBe(true);
          expect(reads()).toBe(1);
        },
      );
    });

    it("should back off while the read of the block fails", async () => {
      const start = performance.now();
      await streamLate(
        () => {
          throw new Error("read failed");
        },
        async (_, reads) => {
          await expect.poll(reads, POLL).toBeGreaterThan(2);
          const elapsed = performance.now() - start;
          expect(reads()).toBeLessThanOrEqual(Math.ceil(elapsed / 50) + 4);
        },
      );
    });
  });

  it("should join a channel with no known clock at its first streamed frame", async () => {
    const core = createCore({ now: START, clockOnly: true });
    const [clock, data] = [core.index.key, core.data[0].key];
    await using h = createJoiner(core, {
      // History holds none of the streamed samples, so the frame is their only copy.
      readRemote: async (tr, keys, reduction) =>
        await core.readTimed(
          new TimeRange(tr.start, TimeStamp.min(tr.end, START)),
          keys,
          reduction,
        ),
    });
    const demand = h.streamer.demand([data], () => {});
    const leave = h.joiner.join(data, null, () => {});
    try {
      await h.streamer.waitAcked([data], new AbortController().signal);
      expect(h.joins.has(data)).toBe(false);
      core.advance(TimeSpan.seconds(1));
      await expect.poll(() => h.joins.joined(data), POLL).toBe(true);
      expect(h.joins.clockOf(data)).toBe(clock);
      expect(h.store.clock(data)).toBe(clock);
      expect(countOf(h.store.open(data))).toBe(100);
      expect(paired(h.store, data, clock)).toBe(true);
    } finally {
      leave();
      demand.close();
    }
  });

  it("should leave a join with no clock that a series named before a wake", async () => {
    const core = createCore({ clockOnly: true });
    const [clock, data] = [core.index.key, core.data[0].key];
    await using h = createJoiner(core);
    const leave = h.joiner.join(data, null, () => {});
    const series = new Series({ data: new Float32Array([1]), clock });
    h.joins.write(new Map([[data, [series]]]), () => undefined);
    expect(h.joins.clockOf(data)).toBe(clock);
    leave();
    expect(h.joins.has(data)).toBe(false);
  });

  it("should leave a channel that joined on two clocks once both joins leave", async () => {
    const core = createCore({ clockOnly: true });
    const [clock, data] = [core.index.key, core.data[0].key];
    await using h = createJoiner(core);
    const first = h.joiner.join(data, clock, () => {});
    const second = h.joiner.join(data, clock + 1000, () => {});
    expect(h.joins.clockOf(data)).toBe(clock);
    second();
    expect(h.joins.has(data)).toBe(true);
    first();
    expect(h.joins.has(data)).toBe(false);
  });

  it("should keep the caught-up index samples until the join lands", async () => {
    const core = createCore();
    const [index, data] = [core.index.key, core.data[0].key];
    const read = Promise.withResolvers<void>();
    const streamed = Promise.withResolvers<void>();
    await using h = createJoiner(core, {
      // The store keeps only pinned and open blocks.
      budget: Size.bytes(1),
      readRemote: async (tr, keys, reduction) => {
        const frame = await core.readTimed(tr, keys, reduction);
        read.resolve();
        // Samples streamed while the read is in flight wait for the join to land.
        await streamed.promise;
        return frame;
      },
    });
    pinOpen(h.store, core, data);
    h.join(data, index);
    await read.promise;
    core.advance(TimeSpan.milliseconds(500));
    await sleep.sleep(TimeSpan.milliseconds(50));
    streamed.resolve();
    await expect.poll(() => paired(h.store, data, index), POLL).toBe(true);
    expect(countOf(h.store.open(data))).toBeGreaterThan(50);
  });

  it("should keep the newest index block until the next sample", async () => {
    const core = createCore({ channels: 2 });
    const [index, data, other] = [core.index.key, ...core.data.map((c) => c.key)];
    await using h = createJoiner(core, {
      // The store keeps only pinned and open blocks.
      budget: Size.bytes(1),
    });
    pinOpen(h.store, core, data);
    h.join(data, index);
    await expect.poll(() => h.joins.joined(data), POLL).toBe(true);
    // Another channel's block enters the store before the next sample streams.
    h.store.raw(other, block.rawTile(core.now()));
    core.advance(TimeSpan.milliseconds(100));
    await expect.poll(() => paired(h.store, data, index), POLL).toBe(true);
    expect(countOf(h.store.open(data))).toBeGreaterThan(10);
  });

  it("should keep the rest of a join going when the Core rejects one member", async () => {
    const core = createCore({ channels: 2 });
    const index = core.index.key;
    const [allowed, denied] = core.data.map((c) => c.key);
    core.deny(denied);
    const read: channel.Key[] = [];
    await using h = createJoiner(core, {
      readRemote: async (tr, keys, reduction) => {
        read.push(...keys);
        return await core.readTimed(tr, keys, reduction);
      },
    });
    h.join(allowed, index);
    h.join(denied, index);
    using _ = tick(core);
    await expect
      .poll(() => h.joiner.status(denied), POLL)
      .toMatchObject({
        variant: "error",
        message: "Failed to read channel data",
        description: `You do not have permission to do that. Access to channel ${denied} denied`,
      });
    // The missed marker of a dropped span sends the whole join back to wait, and the
    // allowed member lands again.
    core.advance(TimeSpan.seconds(2), false);
    const gap = core.now();
    await expect
      .poll(() => h.store.open(allowed)?.coveredEnd.after(gap) ?? false, POLL)
      .toBe(true);
    expect(h.joiner.status(allowed)).toBeUndefined();
    expect(read).not.toContain(denied);
  });

  it("should land the rest of a join when a member leaves before its ack", async () => {
    const core = createCore({ channels: 2 });
    const index = core.index.key;
    const [left, kept] = core.data.map((c) => c.key);
    await using h = createJoiner(core);
    // The stream never acks the member that leaves, since it leaves before the stream
    // opens.
    const leave = h.join(left, index);
    h.join(kept, index);
    leave();
    await expect.poll(() => h.joins.joined(kept), POLL).toBe(true);
  });

  it("should clear the failure of a member when it leaves", async () => {
    const core = createCore();
    const [index, data] = [core.index.key, core.data[0].key];
    core.deny(data);
    await using h = createJoiner(core);
    const leave = h.join(data, index);
    await expect.poll(() => h.joiner.status(data)?.variant, POLL).toBe("error");
    leave();
    expect(h.joiner.status(data)).toBeUndefined();
  });

  it("should back off a member that each landing fails to join", async () => {
    const core = createCore();
    const [index, data] = [core.index.key, core.data[0].key];
    let reads = 0;
    await using h = createJoiner(core, {
      breaker: {
        baseInterval: TimeSpan.milliseconds(20),
        maxInterval: TimeSpan.seconds(1),
      },
      readRemote: async (tr, keys, reduction) => {
        if (keys.includes(data)) reads++;
        return await core.readTimed(tr, keys, reduction);
      },
    });
    // The stream stops delivering the member after each landing, before it places a
    // sample.
    h.join(data, index, () => h.joins.flush(data));
    using _ = tick(core);
    await expect.poll(() => reads, POLL).toBeGreaterThan(1);
    // Waits of 20, 40, 80, 160, and 320ms leave room for about six reads.
    await sleep.sleep(TimeSpan.milliseconds(600));
    expect(reads).toBeLessThanOrEqual(8);
  });

  it("should retry a failed read until it lands", async () => {
    const core = createCore();
    const [index, data] = [core.index.key, core.data[0].key];
    let failures = 3;
    await using h = createJoiner(core, {
      readRemote: async (tr, keys, reduction) => {
        if (keys.includes(data) && failures-- > 0)
          throw new Unreachable({ message: "core unreachable" });
        return await core.readTimed(tr, keys, reduction);
      },
    });
    h.join(data, index);
    using _ = tick(core);
    await expect.poll(() => h.joins.joined(data), POLL).toBe(true);
    expect(failures).toBeLessThan(0);
    expect(h.joiner.status(data)).toBeUndefined();
  });

  it("should retry a calculation's read that fails for another reason", async () => {
    const core = createCore({ derived: true });
    const { key: calculated } = core.calculated!;
    let failures = 1;
    await using h = createJoiner(core, {
      readRemote: async (tr, keys, reduction) => {
        if (keys.includes(calculated) && failures-- > 0)
          throw new Error("stream closed unexpectedly");
        return await core.readTimed(tr, keys, reduction);
      },
    });
    h.join(calculated, core.index.key);
    using _ = tick(core);
    await expect.poll(() => h.joins.joined(calculated), POLL).toBe(true);
    expect(failures).toBeLessThan(0);
    expect(h.joiner.status(calculated)).toBeUndefined();
  });

  it("should land a stored member whose read shared a calculation's failure", async () => {
    const core = createCore({ derived: true });
    const { key: calculated } = core.calculated!;
    const stored = core.data[0].key;
    await using h = createJoiner(core, {
      readRemote: async (tr, keys, reduction) => {
        if (keys.includes(calculated))
          throw new UnsupportedError("cannot open iterator on virtual channel");
        return await core.readTimed(tr, keys, reduction);
      },
    });
    h.join(stored, core.index.key);
    h.join(calculated, core.index.key);
    using _ = tick(core);
    await expect
      .poll(() => h.joiner.status(calculated), POLL)
      .toMatchObject({
        variant: "warning",
        message: "Failed to read calculated channel history",
      });
    await expect.poll(() => h.joins.joined(stored), POLL).toBe(true);
    expect(h.joiner.status(stored)).toBeUndefined();
  });

  it("should join a calculation and its index without history when reads fail", async () => {
    const core = createCore({ derived: true });
    const { key: calculated } = core.calculated!;
    await using h = createJoiner(core, {
      readRemote: async (tr, keys, reduction) => {
        if (keys.includes(calculated))
          throw new UnsupportedError("cannot open iterator on virtual channel");
        return await core.readTimed(tr, keys, reduction);
      },
    });
    h.join(calculated, core.index.key);
    using _ = tick(core);
    await expect
      .poll(() => h.joiner.status(calculated), POLL)
      .toMatchObject({
        variant: "warning",
        message: "Failed to read calculated channel history",
      });
    await expect.poll(() => countOf(h.store.open(calculated)), POLL).toBeGreaterThan(0);
    expect(h.joins.joined(calculated)).toBe(true);
  });
});

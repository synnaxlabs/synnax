// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, Rate, Series, sleep, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import type { channel } from "@/channel";
import { framer } from "@/framer";
import { join } from "@/framer/cache/join";
import { latest as cacheLatest } from "@/framer/cache/latest";
import { store as cacheStore } from "@/framer/cache/store";
import { streamer as cacheStreamer } from "@/framer/cache/streamer";
import { SyntheticCore } from "@/testutil";

const START = TimeStamp.seconds(1_000_000);

// Polls ready until it holds, and fails after a second.
const waitFor = async (ready: () => boolean): Promise<void> => {
  const deadline = TimeStamp.now().add(TimeSpan.seconds(1));
  while (!ready()) {
    if (TimeStamp.now().after(deadline)) throw new Error("timed out");
    await sleep.sleep(TimeSpan.milliseconds(1));
  }
};

// Returns a frame of one-sample writes to the key at alignments from, in a row.
const createWrites = (key: channel.Key, from: number, count: number): framer.Frame => {
  const writes = Array.from({ length: count }, (_, i) => {
    const alignment = BigInt(from + i);
    const stamp = START.add(TimeSpan.nanoseconds(alignment));
    return new Series({
      data: new Float32Array(1),
      dataType: DataType.FLOAT32,
      alignment,
      timeRange: stamp.spanRange(TimeSpan.NANOSECOND),
    });
  });
  return new framer.Frame(new Array(count).fill(key), writes);
};

describe("Check: the time of a latest snapshot whose series grow", () => {
  it("should give a held snapshot the time of each sample it holds", async () => {
    const core = new SyntheticCore({
      rate: Rate.hz(100),
      start: START,
      now: START.add(TimeSpan.minutes(10)),
      derived: true,
    });
    const store = new cacheStore.Store({ now: core.now });
    const streamer = new cacheStreamer.Multiplexed({
      store,
      joins: new join.Joins(store),
      onWait: () => {},
      openStreamer: async (config) => core.openStreamer(config),
      removalDelay: TimeSpan.ZERO,
    });
    const props: cacheLatest.Props = {
      store,
      streamer,
      retrieveChannels: async (keys) => await core.retrieveChannels(keys),
      now: core.now,
      readLatest: async (keys, count, tr) => core.readLatest(keys, count, tr),
    };
    // A channel with no index takes its time from the stamps of its writes.
    const key = core.virtual!.key;
    const latest = new cacheLatest.Latest(props, key, undefined, 10, () => {});
    try {
      await waitFor(
        () => latest.value().status.variant === "success" && core.streams(key),
      );
      core.stream(createWrites(key, 0, 2));
      await waitFor(() => latest.value().series.length === 2);
      const held = latest.value();
      await waitFor(() => held.time?.length === 2);
      core.stream(createWrites(key, 2, 3));
      await waitFor(() => latest.value().series.length === 5);
      expect(held.series.length).toBe(5);
      expect(held.time?.length).toBe(held.series.length);
    } finally {
      latest.close();
      await streamer.close();
    }
  });
});

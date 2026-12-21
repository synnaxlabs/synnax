// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, Rate, Series, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { framer } from "@/framer";
import { join } from "@/framer/cache/join";
import { latest as cacheLatest } from "@/framer/cache/latest";
import { store as cacheStore } from "@/framer/cache/store";
import { streamer as cacheStreamer } from "@/framer/cache/streamer";
import { UnsupportedError } from "@/index";
import { SyntheticCore } from "@/testutil";

const START = TimeStamp.seconds(1_000_000);
const POLL = { timeout: 5000, interval: 5 };

describe("Check: the time of a live channel with no clock", () => {
  // The Core streams such a channel with clock 0 and no time, so the stamp of each write
  // is the only time a log or a value has for it.
  it.each(["virtual", "calculated"] as const)(
    "should time a %s channel by the stamps of its writes",
    async (kind) => {
      const core = new SyntheticCore({
        rate: Rate.hz(100),
        start: START,
        now: START.add(TimeSpan.minutes(10)),
        derived: true,
      });
      const { key } = core[kind]!;
      const store = new cacheStore.Store({ now: core.now });
      const streamer = new cacheStreamer.Multiplexed({
        store,
        joins: new join.Joins(store),
        onWait: () => {},
        openStreamer: async (config) => await core.openStreamer(config),
        removalDelay: TimeSpan.ZERO,
      });
      const latest = new cacheLatest.Latest(
        {
          store,
          streamer,
          retrieveChannels: async (keys) => await core.retrieveChannels(keys),
          now: core.now,
          breaker: { baseInterval: TimeSpan.milliseconds(10) },
          // The Core refuses a read of a calculation over virtual channels.
          readLatest: async () => {
            throw new UnsupportedError("no history");
          },
        },
        key,
        undefined,
        2,
        () => {},
      );
      try {
        await expect.poll(() => core.streams(key), POLL).toBe(true);
        const stamps = [0, 1].map((i) => START.add(TimeSpan.seconds(i)));
        stamps.forEach((stamp, i) =>
          core.stream(
            new framer.Frame(
              key,
              new Series({
                data: new Float32Array([i]),
                dataType: DataType.FLOAT32,
                alignment: 10n + BigInt(i),
                timeRange: stamp.spanRange(TimeSpan.NANOSECOND),
              }),
            ),
          ),
        );
        await expect.poll(() => latest.value().series.length, POLL).toBe(2);
        expect(Array.from(latest.value().time ?? [])).toEqual(
          stamps.map((stamp) => stamp.valueOf()),
        );
        // A log drops a sample whose time never arrives.
        expect(latest.timeAt(11n)?.valueOf()).toBe(stamps[1].valueOf());
      } finally {
        latest.close();
        await streamer.close();
      }
    },
  );
});

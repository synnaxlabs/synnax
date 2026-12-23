// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { createOldChannels, createTestClient } from "@synnaxlabs/client/testutil";
import {
  DataType,
  id,
  type MultiSeries,
  staticWindow,
  TimeRange,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";
import { afterAll, describe, expect, it } from "vitest";

import { telem } from "@/telem/aether";
import { pair } from "@/vis/line/aether/pair";

// Returns the values of the held series in out, in alignment order.
const heldValues = (out: MultiSeries, clock: number): number[] =>
  out.series
    .filter((s) => s.clock === clock)
    .toSorted((a, b) => Number(a.alignment - b.alignment))
    .flatMap((s) => Array.from({ length: s.length }, (_, i) => Number(s.at(i, true))));

describe("Hold against a Core, at the start of the window", () => {
  const synnax = createTestClient();
  const feed = synnax.openFeed();
  const client: telem.Client = {
    feed,
    channels: synnax.channels,
    now: () => TimeStamp.now(),
  };
  afterAll(async () => await feed.close());

  const createChannels = async (): Promise<{
    time: channel.Key;
    data: channel.Key;
  }> => {
    const [time] = await createOldChannels(synnax, [
      {
        name: id.create(),
        dataType: DataType.TIMESTAMP,
        isIndex: true,
      },
    ]);
    const [data] = await createOldChannels(synnax, [
      {
        name: id.create(),
        dataType: DataType.FLOAT32,
        index: time.key,
      },
    ]);
    return { time: time.key, data: data.key };
  };

  const until = async (
    sources: telem.ChannelData[],
    done: () => boolean,
  ): Promise<void> => {
    const { promise, resolve } = Promise.withResolvers<void>();
    const check = () => {
      if (done()) resolve();
    };
    const stops = sources.map((s) => s.onChange(check));
    check();
    await promise;
    stops.forEach((stop) => stop());
  };

  it("should hold the last sample of a data x before the window", async () => {
    const start = TimeStamp.seconds(6_000_000);
    const xKeys = await createChannels();
    const yKeys = await createChannels();
    // x samples each second from 9.5 s before the window to 9.5 s into it, and y
    // samples each 100 ms from the start of the window for 5 s.
    const xStamps = Array.from({ length: 20 }, (_, k) =>
      start.add(TimeSpan.milliseconds(1_000 * k - 9_500)),
    );
    const yStamps = Array.from({ length: 50 }, (_, k) =>
      start.add(TimeSpan.milliseconds(100 * k)),
    );
    await synnax.write(xStamps[0], {
      [xKeys.time]: xStamps,
      [xKeys.data]: xStamps.map((_, i) => i),
    });
    await synnax.write(start, {
      [yKeys.time]: yStamps,
      [yKeys.data]: yStamps.map((_, i) => i),
    });
    const window = staticWindow(new TimeRange(start, start.add(TimeSpan.seconds(5))));
    // A line plot whose X axis is the data of x: LinePlot sets the X axis channel as
    // the channel of x and as the xChannel of both sources.
    const x = new telem.ChannelData(client, {
      channel: xKeys.data,
      xChannel: xKeys.data,
      window,
    });
    const y = new telem.ChannelData(client, {
      channel: yKeys.data,
      xChannel: xKeys.data,
      window,
    });
    const props = { points: 1_000 };
    // A line asks x for its look-back while it holds x. A draw read of x that does not
    // ask closes it, so each read of x asks.
    const xProps = { ...props, lookBack: pair.LOOK_BACK };
    const loaded = (r: telem.Result<[unknown, MultiSeries]>) =>
      r.data[1].length > 0 && r.status.variant !== "loading";
    await until([x, y], () => {
      const xr = x.value(xProps);
      return loaded(xr) && xr.lookBack != null && loaded(y.value(props));
    });
    const xr = x.value(xProps);
    const yr = y.value(props);
    expect(xr.time).toBeDefined();
    expect(yr.time).toBeDefined();
    const held = new pair.Hold().x(
      xr.data[1],
      xr.time,
      yr.data[1],
      yr.time,
      xr.lookBack,
    );
    const clock = yr.data[1].series[0].clock;
    // The y samples before 0.5 s hold x's sample at -0.5 s, whose value is 9.
    expect(heldValues(held, clock).slice(0, 5)).toEqual([9, 9, 9, 9, 9]);
    x.cleanup();
    y.cleanup();
  });
});

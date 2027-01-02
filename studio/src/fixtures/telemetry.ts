// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeStamp } from "@synnaxlabs/client";
import { sleep, TimeSpan } from "@synnaxlabs/x";

import { connect, type ConnectionOptions } from "@/fixtures/client";

/** History written before the live data, so a plot opens full. */
const HISTORY = TimeSpan.seconds(60);

export interface TelemetryOptions extends ConnectionOptions {
  /** Wall-clock milliseconds between samples. */
  periodMs?: number;
  /** Prefix for the channel names: "tank" makes tank_pressure and tank_temperature. */
  prefix?: string;
  /** Center of the pressure waveform. */
  base?: number;
  /** Amplitude of the pressure waveform's slow swing. */
  swing?: number;
}

export interface TelemetryFixture {
  /** Names of the created data channels, for selection in scripts. */
  channels: string[];
  /** Stops the stream and closes the writer and client. */
  stop: () => Promise<void>;
}

/**
 * sineTelemetry creates demo channels on the cluster, writes a minute of synthetic
 * waveforms to them, and streams more until stopped, so a plot in a shot opens full and
 * has live data to draw. Channels that already hold data from that minute get only the
 * live data. Streaming runs on wall time: the Console receives frames in real time
 * while the capture clock steps, so on-screen data progresses faster than video time.
 */
export const sineTelemetry = async ({
  periodMs = 40,
  prefix = "demo",
  base = 60,
  swing = 25,
  ...opts
}: TelemetryOptions = {}): Promise<TelemetryFixture> => {
  const client = connect(opts);
  const pressure = await client.channels.create(
    { name: `${prefix}_pressure`, dataType: "float32" },
    { retrieveIfNameExists: true },
  );
  const temperature = await client.channels.create(
    { name: `${prefix}_temperature`, dataType: "float32" },
    { retrieveIfNameExists: true },
  );

  const pressureAt = (i: number): number =>
    base + swing * Math.sin(i / 25) + 2 * Math.sin(i / 3);
  const temperatureAt = (i: number): number =>
    21 + 8 * Math.cos(i / 40) + 0.4 * Math.sin(i / 5);

  const period = TimeSpan.milliseconds(periodMs);
  const now = TimeStamp.now();
  const past = await pressure.read(now.spanRange(HISTORY.mult(-1)));
  const count = past.length > 0 ? 0 : Math.floor(HISTORY.milliseconds / periodMs);
  const start = now.sub(period.mult(count));
  const writer = await client.openWriter({
    start,
    channels: [pressure.key, temperature.key],
  });
  if (count > 0) {
    const samples = Array.from({ length: count }, (_, i) => i);
    await writer.write({
      time: samples.map((i) => start.add(period.mult(i))),
      [pressure.key]: samples.map(pressureAt),
      [temperature.key]: samples.map(temperatureAt),
    });
  }

  let running = true;
  const loop = (async () => {
    let i = count;
    while (running) {
      await sleep.sleep(period);
      i++;
      await writer.write({
        time: TimeStamp.now(),
        [pressure.key]: pressureAt(i),
        [temperature.key]: temperatureAt(i),
      });
    }
    await writer.close();
    await client.close();
  })();

  return {
    channels: [pressure.name, temperature.name],
    stop: async () => {
      running = false;
      await loop;
    },
  };
};

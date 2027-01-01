// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, errors, type MultiSeries, sleep, TimeSpan } from "@synnaxlabs/x";
import { onTestFinished } from "vitest";

import type Synnax from "@/client";
import type { framer } from "@/framer";
import { query } from "@/query";

/** Records the change stream of a client, to explain a cache poll that fails. */
export interface StreamRecorder {
  /**
   * Awaits the poll. When it fails, the error gets the report of the change stream.
   * @param poll - An assertion such as `expect.poll(...).toBe(...)`.
   */
  check: <T>(poll: Promise<T>) => Promise<T>;
  /** Describes the change stream now and each event since the record started. */
  report: () => Promise<string>;
}

// The cache is private to the client. A spec reads it only to report on it.
const cacheOf = (client: Synnax): query.Cache => {
  const { cache } = client as unknown as { cache?: unknown };
  if (!(cache instanceof query.Cache)) throw new Error("the client holds no cache");
  return cache;
};

const MAX_SAMPLES = 5;

// A JSON sample is a whole record, which can hold a secret, so only its key shows.
const describeSamples = (series: MultiSeries): string => {
  const samples: unknown[] =
    series.dataType?.equals(DataType.JSON) === true
      ? series.toStrings().map((s) => (JSON.parse(s) as { key?: unknown } | null)?.key)
      : Array.from(series);
  const shown = samples
    .slice(0, MAX_SAMPLES)
    .map((s) => (typeof s === "bigint" ? `${s}n` : JSON.stringify(s)));
  if (samples.length > MAX_SAMPLES) shown.push(`${samples.length - MAX_SAMPLES} more`);
  return `[${shown.join(", ")}]`;
};

/**
 * Starts to record the change stream of the client: its epochs, misses, and drops.
 * When channels are given, a second stream of the client records the time that each
 * frame on them arrives, so the report shows whether the Core sent a change. Call it
 * in a test before the write that the poll waits for. The record stops when the test
 * finishes.
 * @param client - The client whose cache the poll reads.
 * @param channels - The names of the change channels that the poll waits on.
 */
export const recordStream = async (
  client: Synnax,
  channels: string[] = [],
): Promise<StreamRecorder> => {
  const cache = cacheOf(client);
  const start = performance.now();
  let pollStart: number | undefined;
  const events: Array<{ at: number; event: string }> = [];
  const log = (event: string) => events.push({ at: performance.now(), event });
  const stops = [
    cache.onEpoch((epoch) => log(`epoch ${epoch}`)),
    cache.onMissed(() => log("cache stream missed changes")),
    cache.onStreamDown(() => log("cache stream down")),
  ];
  let side: framer.Streamer | undefined;
  let reading: Promise<void> = Promise.resolve();
  if (channels.length > 0) {
    const opened = await client.openStreamer({
      channels,
      onMissed: () => log("side stream missed changes"),
    });
    side = opened;
    reading = (async () => {
      try {
        for await (const frame of opened)
          for (const name of frame.uniqueNames)
            log(`frame ${name} ${describeSamples(frame.get(name))}`);
      } catch (exc) {
        log(`side stream failed: ${String(exc)}`);
      }
    })();
  }
  onTestFinished(async () => {
    for (const stop of stops) stop();
    side?.close();
    await reading;
  });
  const ms = (at: number) => {
    const from = pollStart ?? start;
    const sign = at >= from ? "+" : "-";
    return `${sign}${Math.abs(at - from).toFixed(0)} ms`;
  };
  const report = async (): Promise<string> => {
    const now = performance.now();
    const applied = await Promise.race([
      cache.applied().then(() => "yes"),
      sleep.sleep(TimeSpan.seconds(1)).then(() => "no, still running after 1 s"),
    ]);
    const { variant, details } = client.connection.status;
    const from = pollStart == null ? "record start" : "poll start";
    const lines = [
      `change stream report (times from ${from}):`,
      `  now: ${ms(now)}`,
      `  record start: ${ms(start)}`,
      `  connection: variant=${variant} streamLive=${details.streamLive} ` +
        `streamDenied=${details.streamDenied} epoch=${details.epoch}`,
      `  cache: live=${cache.live} current=${cache.current} epoch=${cache.epoch}`,
      `  cache listeners handled each received change: ${applied}`,
      `  events since record start:${events.length === 0 ? " none" : ""}`,
      ...events.map(({ at, event }) => `    ${ms(at)} ${event}`),
    ];
    if (channels.length > 0)
      lines.push(`  side stream channels: ${channels.join(", ")}`);
    return lines.join("\n");
  };
  return {
    report,
    check: async (poll) => {
      pollStart ??= performance.now();
      try {
        return await poll;
      } catch (exc) {
        const error = errors.fromUnknown(exc);
        error.message = `${error.message}\n${await report()}`;
        throw error;
      }
    },
  };
};

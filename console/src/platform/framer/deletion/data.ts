// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, framer, Synnax } from "@synnaxlabs/client";
import { Size, TimeRange, TimeSpan, type TimeStamp } from "@synnaxlabs/x";

import { SavedData } from "@/platform/saved-data";

/** The saved data of a selection. */
export interface Source {
  channels: channel.Key[];
  /** How many of the channels hold data. */
  withData: number;
  /** How many of the channels saved a sample in the last seconds. */
  live: number;
  size: Size;
  /** The part of size that is in no channel: timestamps that several channels share. */
  timestamps: Size;
  /** The time from the first sample to the last. Absent with no data. */
  stored?: TimeRange;
  /** The ranges that hold data of the selection. */
  ranges: framer.RangeLoss[];
}

const LIVE = TimeSpan.seconds(15);

const MIN_PAUSE = TimeSpan.seconds(10);
const MAX_PAUSE = TimeSpan.minutes(1);

/**
 * Keeps the reads to about 1 % of the time, because an answer for many thousands of
 * channels costs the Core much more.
 */
export const pauseAfter: SavedData.Pause = (took) => {
  const pause = took.mult(100);
  if (pause.lessThan(MIN_PAUSE)) return MIN_PAUSE;
  return pause.greaterThan(MAX_PAUSE) ? MAX_PAUSE : pause;
};

export const loadSource = async (
  client: Synnax,
  channels: channel.Key[],
  now: TimeStamp,
): Promise<Source> => {
  const [usage, all] = await Promise.all([
    client.diskUsage(channels),
    client.previewDelete(channels, TimeRange.MAX),
  ]);
  const source: Source = {
    channels,
    withData: 0,
    live: 0,
    size: all.size,
    timestamps: all.size,
    stored: SavedData.storedIn(usage),
    ranges: all.ranges,
  };
  usage.channels.forEach(({ size, stored }) => {
    source.timestamps = source.timestamps.sub(size);
    if (!size.isZero) source.withData++;
    if (stored?.end.span(now).lessThan(LIVE) === true) source.live++;
  });
  // Live data can grow between the two reads.
  if (source.timestamps.valueOf() < 0) source.timestamps = Size.ZERO;
  return source;
};

/** What a delete takes, with and without the data in ranges. */
export interface Loss {
  all: framer.DeletePreview;
  outsideRanges: framer.DeletePreview;
}

/** @returns what the delete takes of a loss. */
export const takenOf = (loss: Loss, keepRanges: boolean): framer.DeletePreview =>
  keepRanges ? loss.outsideRanges : loss.all;

/** How much a size can change before the user must see it. Live data always grows. */
const SLACK = 0.1;

/** What a delete takes now that it did not take when the user saw it. */
export type Growth = "range" | "kept" | "size";

/**
 * @returns why the user must look again before a delete that showed them shown, or
 * undefined when now takes about the same.
 */
export const growthOf = (
  shown: Loss,
  now: Loss,
  keepRanges: boolean,
): Growth | undefined => {
  const [before, after] = [shown, now].map((l) =>
    takenOf(l, keepRanges).size.valueOf(),
  );
  if (keepRanges) {
    const sizes = new Map(now.all.ranges.map(({ key, size }) => [key, size.valueOf()]));
    const shrank = shown.all.ranges.some(
      ({ key, size }) => (sizes.get(key) ?? 0) < size.valueOf() * (1 - SLACK),
    );
    const fewer = now.all.hiddenRanges < shown.all.hiddenRanges;
    // The data of a range that went can still be in another range.
    if ((shrank || fewer) && after > before) return "kept";
  } else {
    const seen = new Set(shown.all.ranges.map(({ key }) => key));
    if (
      now.all.ranges.some(({ key }) => !seen.has(key)) ||
      now.all.hiddenRanges > shown.all.hiddenRanges
    )
      return "range";
  }
  return after - before > before * SLACK ? "size" : undefined;
};

export const loadLoss = async (
  client: Synnax,
  channels: channel.Key[],
  timeRange: TimeRange,
): Promise<Loss> => {
  const [all, outsideRanges] = await Promise.all([
    client.previewDelete(channels, timeRange),
    client.previewDelete(channels, timeRange, { keepRanges: true }),
  ]);
  return { all, outsideRanges };
};

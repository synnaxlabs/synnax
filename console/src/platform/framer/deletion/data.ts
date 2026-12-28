// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, framer, Synnax as Client } from "@synnaxlabs/client";
import { useAsyncEffect } from "@synnaxlabs/lyra/hooks";
import {
  errors,
  type Size,
  sleep,
  TimeRange,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";
import { useState } from "react";

import {
  binsOf,
  type Step,
  stepOf,
  toTimeRange,
  union,
  type View,
} from "@/platform/framer/deletion/time";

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
  /** How many of the channels can have more data than size says. */
  unread: number;
}

const LIVE = TimeSpan.seconds(15);

export const loadSource = async (
  client: Client,
  channels: channel.Key[],
): Promise<Source> => {
  const [usage, all] = await Promise.all([
    client.diskUsage(channels),
    client.previewDelete(channels, TimeRange.MAX),
  ]);
  const liveSince = TimeStamp.now().sub(LIVE);
  const source: Source = {
    channels,
    withData: 0,
    live: 0,
    size: all.size,
    timestamps: all.size,
    ranges: all.ranges,
    unread: usage.unread.length,
  };
  usage.channels.forEach(({ size, stored }) => {
    source.timestamps = source.timestamps.sub(size);
    if (!size.isZero) source.withData++;
    if (stored == null) return;
    if (stored.end.after(liveSince)) source.live++;
    source.stored =
      source.stored == null
        ? stored
        : new TimeRange(
            TimeStamp.min(source.stored.start, stored.start),
            TimeStamp.max(source.stored.end, stored.end),
          );
  });
  return source;
};

/** What a delete takes, with and without the data in ranges. */
export interface Loss {
  all: framer.DeletePreview;
  outsideRanges: framer.DeletePreview;
}

export const loadLoss = async (
  client: Client,
  channels: channel.Key[],
  timeRange: TimeRange,
): Promise<Loss> => {
  const [all, outsideRanges] = await Promise.all([
    client.previewDelete(channels, timeRange),
    client.previewDelete(channels, timeRange, { keepRanges: true }),
  ]);
  return { all, outsideRanges };
};

/** The size of the data in one step of time. */
export interface Bar extends View {
  size: number;
  /** The part of size that is in ranges. */
  inRanges: number;
}

export interface Bars {
  step: Step;
  bars: Bar[];
}

// A zoom or a pan asks for bars many times a second.
const SETTLE = TimeSpan.milliseconds(60);

/** Loads the bars of a view that is width pixels wide. */
export const loadBars = async (
  client: Client,
  channels: channel.Key[],
  view: View,
  width: number,
  ranges: View[],
  signal: AbortSignal,
): Promise<Bars> => {
  await sleep.sleep(SETTLE);
  signal.throwIfAborted();
  const step = stepOf(view, width);
  const bins = binsOf(view, step);
  const bars: Bar[] = bins.map((bin) => ({ ...bin, size: 0, inRanges: 0 }));
  // A range is often shorter than a bar, so each bar also asks for its parts in ranges.
  const parts = union(ranges).flatMap(({ start, end }) =>
    bars.flatMap((bar) => {
      const part = { start: Math.max(bar.start, start), end: Math.min(bar.end, end) };
      return part.end > part.start ? [{ bar, part }] : [];
    }),
  );
  const { timeRanges } = await client.diskUsage(channels, [
    ...bins.map(toTimeRange),
    ...parts.map(({ part }) => toTimeRange(part)),
  ]);
  bars.forEach((bar, i) => (bar.size = timeRanges[i].valueOf()));
  parts.forEach(({ bar }, i) => {
    bar.inRanges += timeRanges[bins.length + i].valueOf();
  });
  return { step, bars };
};

export interface Loaded<T> {
  /** The newest answer, which can be that of an earlier key. */
  value?: T;
  /** Whether value is the answer for the key now. */
  current: boolean;
  /** Why the load for the key now failed. */
  error?: Error;
  retry: () => void;
}

interface Answer<T> {
  key: string;
  value?: T;
  error?: Error;
}

const answer = async <T>(
  key: string,
  load: () => Promise<T>,
  last?: T,
): Promise<Answer<T>> => {
  try {
    return { key, value: await load() };
  } catch (e) {
    return { key, value: last, error: errors.fromUnknown(e) };
  }
};

/**
 * Loads a value for each key, and keeps the last one while the next one loads. Nothing
 * outlives the component, because the size of saved data changes with every write. A
 * null key loads nothing.
 */
export const useLoaded = <T>(
  key: string | null,
  load: (signal: AbortSignal) => Promise<T>,
): Loaded<T> => {
  const [state, setState] = useState<Answer<T>>();
  const [attempt, setAttempt] = useState(0);
  useAsyncEffect(
    async (signal) => {
      if (key == null) return;
      const next = await answer(key, async () => await load(signal), state?.value);
      if (!signal.aborted) setState(next);
    },
    [key, attempt],
  );
  const retry = () => setAttempt((n) => n + 1);
  if (key == null || state == null) return { current: false, retry };
  const mine = state.key === key;
  return {
    value: state.value,
    current: mine && state.error == null,
    error: mine ? state.error : undefined,
    retry,
  };
};

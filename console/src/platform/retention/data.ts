// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, ranger, Synnax as Client } from "@synnaxlabs/client";
import { Synnax } from "@synnaxlabs/pluto";
import { compare, Size, type TimeRange } from "@synnaxlabs/x";

import { type Fate, inside } from "@/platform/retention/rule";
import { SavedData } from "@/platform/saved-data";

/** The saved data of the channels. */
export interface Source {
  /** The time from the first sample to the last. Absent with no data. */
  stored?: TimeRange;
  /** The ranges that hold data. */
  ranges: SavedData.LabeledRange[];
}

export interface SourceResult {
  /** Absent until it loads. */
  source?: Source;
  /** Changes when an answer that the Core works out from its ranges is old. */
  version?: string;
  error?: Error;
  /** Absent when only a reconnect reads again what failed. */
  retry?: () => void;
}

const NO_CHANNELS: Source = { ranges: [] };

/** Reads the saved data of the channels, and follows the ranges around it. */
export const useSource = (channels?: channel.Key[]): SourceResult => {
  const client = Synnax.use();
  const selection =
    client == null || channels == null || channels.length === 0
      ? null
      : channels.join();
  const usage = SavedData.useLoaded(
    selection,
    async () => await client!.diskUsage(channels),
  );
  const stored = usage.value == null ? undefined : SavedData.storedIn(usage.value);
  const { ranges: all, version, error } = SavedData.useRangesIn(stored);
  const held = SavedData.useLoaded(
    selection == null || stored == null || all == null
      ? null
      : `${selection} ${SavedData.hashRanges(all)}`,
    async () => {
      if (all!.length === 0) return new Set<ranger.Key>();
      const { timeRanges } = await client!.diskUsage(
        channels,
        all!.map(({ timeRange }) => timeRange),
      );
      return new Set(all!.flatMap(({ key }, i) => (timeRanges[i].isZero ? [] : [key])));
    },
  );
  if (channels?.length === 0) return { source: NO_CHANNELS, retry: usage.retry };
  if (usage.error != null) return { error: usage.error, retry: usage.retry };
  if (error != null) return { error };
  if (held.error != null) return { error: held.error, retry: held.retry };
  const { retry } = usage;
  if (usage.value == null) return { retry };
  if (stored == null) return { source: NO_CHANNELS, retry };
  if (all == null || held.value == null) return { retry };
  const ranges = all.filter(({ key }) => held.value!.has(key));
  return { source: { stored, ranges }, version, retry };
};

/** What a rule takes from a range. */
export interface RangeLoss {
  range: SavedData.LabeledRange;
  size: Size;
}

/** What a rule does to the saved data. */
export interface Effect {
  /** The size of the data with each fate that some of it has. */
  sizes: ReadonlyMap<Fate, Size>;
  /** The largest first. */
  losses: RangeLoss[];
}

const LARGEST_FIRST = compare.reverse(
  compare.by<RangeLoss, number>(({ size }) => size.valueOf(), compare.numbers),
);

export const loadEffect = async (
  client: Client,
  channels: channel.Key[],
  pieces: SavedData.Piece[],
  ranges: SavedData.LabeledRange[],
): Promise<Effect> => {
  const lost = ranges.flatMap((range) =>
    inside(pieces, SavedData.viewOf(range.timeRange))
      .filter(({ kind }) => kind === "goes")
      .map((part) => ({ range, part })),
  );
  const { timeRanges } = await client.diskUsage(
    channels,
    [...pieces, ...lost.map(({ part }) => part)].map(SavedData.toTimeRange),
  );
  const sizes = new Map<Fate, Size>();
  pieces.forEach(({ kind }, i) => {
    if (timeRanges[i].isZero) return;
    sizes.set(kind, (sizes.get(kind) ?? Size.ZERO).add(timeRanges[i]));
  });
  const losses = new Map<ranger.Key, RangeLoss>();
  lost.forEach(({ range }, i) => {
    const size = timeRanges[pieces.length + i];
    if (size.isZero) return;
    const { size: before } = losses.get(range.key) ?? { size: Size.ZERO };
    losses.set(range.key, { range, size: before.add(size) });
  });
  return { sizes, losses: [...losses.values()].sort(LARGEST_FIRST) };
};

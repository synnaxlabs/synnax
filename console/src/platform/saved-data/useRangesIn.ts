// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, label, ranger } from "@synnaxlabs/client";
import { Ranger, Synnax } from "@synnaxlabs/pluto";
import { destructor, type Size, TimeRange, TimeSpan } from "@synnaxlabs/x";
import { useEffect, useRef, useState } from "react";

import { type Loaded, useLoaded } from "@/platform/saved-data/data";
import type { DrawnRange } from "@/platform/saved-data/layout";
import { timeKey } from "@/platform/saved-data/time";

export interface LabeledRange extends DrawnRange {
  labels: label.Key[];
}

export interface RangesResult {
  /** Absent until they load. */
  ranges?: LabeledRange[];
  /**
   * Changes with the ranges, and again when the Core saves a change that this client
   * already shows. An answer that the Core works out from its own ranges is old after
   * each.
   */
  version: string;
  error?: Error;
}

/**
 * Counts the changes to the ranges, and each save of one by the Core. A range that left
 * still counts, because the Core can save the change that took it out later.
 */
const useChanges = (ranges?: ranger.Range[]): number => {
  const client = Synnax.use();
  const [count, setCount] = useState(0);
  const seen = useRef(new Set<ranger.Key>());
  useEffect(() => {
    for (const { key } of ranges ?? []) seen.current.add(key);
  }, [ranges]);
  useEffect(() => {
    if (client == null) return;
    const handleChange = (key: ranger.Key): void => {
      if (seen.current.has(key)) setCount((n) => n + 1);
    };
    const offSet = client.ranges.onSet(({ key }) => handleChange(key));
    const offDelete = client.ranges.onDelete(handleChange);
    return () => destructor.unwind(offSet, offDelete);
  }, [client]);
  return count;
};

/**
 * Reads the ranges from the first saved sample to the end of the hour of the last one,
 * and follows each change. No saved data reads nothing.
 */
export const useRangesIn = (stored?: TimeRange): RangesResult => {
  // The end of live data moves on, and each new end would load every range again.
  const end = stored?.end.truncate(TimeSpan.HOUR).add(TimeSpan.HOUR);
  const near = Ranger.useResultList(
    end == null ? null : { where: { overlaps: new TimeRange(stored!.start, end) } },
  );
  // Another time is another query. The last answer stays until the next one loads, so
  // that what is drawn from it does too.
  const [last, setLast] = useState(near.data);
  if (near.data != null && near.data !== last) setLast(near.data);
  const changes = useChanges(near.data);
  const ranges = (near.data ?? last)?.map(({ key, name, timeRange, labels = [] }) => ({
    key,
    name,
    timeRange,
    labels,
  }));
  const version = `${changes} ${hashRanges(ranges ?? [])}`;
  if (near.variant === "error") return { version, error: near.status.details.error };
  return { ranges, version };
};

/** @returns a text that changes when a range comes, goes, or changes. */
export const hashRanges = (ranges: LabeledRange[]): string =>
  ranges
    .map(({ key, name, timeRange, labels }) =>
      [key, name, timeKey(timeRange), ...labels].join(" "),
    )
    .join();

/**
 * Reads the size of the data that the channels have in each range. No channels, or no
 * list of ranges, reads nothing.
 */
export const useRangeSizes = (
  channels: channel.Key[] = [],
  ranges?: LabeledRange[],
): Loaded<ReadonlyMap<ranger.Key, Size>> => {
  const client = Synnax.use();
  const times = ranges?.map(({ key, timeRange }) => `${key} ${timeKey(timeRange)}`);
  return useLoaded(
    client == null || channels.length === 0 || times == null
      ? null
      : [...channels, ...times].join(),
    async () => {
      if (ranges!.length === 0) return new Map();
      const { timeRanges: sizes } = await client!.diskUsage(
        channels,
        ranges!.map(({ timeRange }) => timeRange),
      );
      return new Map(ranges!.map(({ key }, i) => [key, sizes[i]]));
    },
  );
};

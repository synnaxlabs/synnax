// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type label, query, type ranger } from "@synnaxlabs/client";
import { Ranger, Synnax } from "@synnaxlabs/pluto";
import { destructor, type TimeRange } from "@synnaxlabs/x";
import { useEffect, useState } from "react";

import type { DrawnRange } from "@/platform/saved-data/layout";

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

/** Counts the changes to the ranges in the time, and each save of one by the Core. */
const useChangesIn = (time?: TimeRange): number => {
  const client = Synnax.use();
  const [count, setCount] = useState(0);
  const timeKey = time?.toString();
  useEffect(() => {
    if (client == null || time == null) return;
    const handleChange = (range: ranger.Range): void => {
      if (range.timeRange.overlapsWith(time)) setCount((n) => n + 1);
    };
    const offSet = client.ranges.onSet(handleChange);
    const offDelete = client.ranges.onDelete((key) => {
      const last = client.ranges.watch(key).getCached();
      if (query.Deleted.matches(last)) handleChange(last.corpse);
    });
    return () => destructor.unwind(offSet, offDelete);
  }, [client, timeKey]);
  return count;
};

/** Reads the ranges in the time, and follows each change. No time reads nothing. */
export const useRangesIn = (time?: TimeRange): RangesResult => {
  const near = Ranger.useResultList(
    time == null ? null : { where: { overlaps: time } },
  );
  // Another time is another query. The last answer stays until the next one loads, so
  // that what is drawn from it does too.
  const [last, setLast] = useState(near.data);
  if (near.data != null && near.data !== last) setLast(near.data);
  const changes = useChangesIn(time);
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
      [key, name, timeRange.toString(), ...labels].join(" "),
    )
    .join();

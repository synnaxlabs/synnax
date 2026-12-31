// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { label } from "@synnaxlabs/client";
import { Ranger } from "@synnaxlabs/pluto";
import type { TimeRange } from "@synnaxlabs/x";
import { useState } from "react";

import type { DrawnRange } from "@/platform/saved-data/layout";

export interface LabeledRange extends DrawnRange {
  labels: label.Key[];
}

export interface RangesResult {
  /** Absent until they load. */
  ranges?: LabeledRange[];
  error?: Error;
}

/** Reads the ranges in the time, and follows each change. No time reads nothing. */
export const useRangesIn = (time?: TimeRange): RangesResult => {
  const near = Ranger.useResultList(
    time == null ? null : { where: { overlaps: time } },
  );
  // Another time is another query. The last answer stays until the next one loads, so
  // that what is drawn from it does too.
  const [last, setLast] = useState(near.data);
  if (near.data != null && near.data !== last) setLast(near.data);
  if (near.variant === "error") return { error: near.status.details.error };
  return {
    ranges: (near.data ?? last)?.map(({ key, name, timeRange, labels = [] }) => ({
      key,
      name,
      timeRange,
      labels,
    })),
  };
};

/** @returns a text that changes when a range comes, goes, or changes. */
export const hashRanges = (ranges: LabeledRange[]): string =>
  ranges
    .map(({ key, name, timeRange, labels }) =>
      [key, name, timeRange.toString(), ...labels].join(" "),
    )
    .join();

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Aggregation, TimeRange, TimeSpan } from "@synnaxlabs/x";

import type { channel } from "@/channel";
import {
  DEFAULT_FETCH_TIMEOUT,
  type Remote,
  withDeadline,
} from "@/framer/cache/reader/reader";
import { Shared, type SharedProps } from "@/framer/cache/reader/shared";

/** A read of channels over a time range, reduced to about pointLimit points each. */
export interface ReducedRequest {
  keys: channel.Key[];
  range: TimeRange;
  pointLimit: number;
  aggregation: Aggregation;
}

/**
 * Reads reduced ranges of channels. Each frame holds the time of the clocks that its
 * series name.
 */
export type Reduced = Shared<ReducedRequest>;

export interface ReducedProps extends Pick<
  SharedProps<ReducedRequest>,
  "batchDebounce" | "paired"
> {
  /** Reads reduced ranges from the Core. */
  readRemote: Remote;
  /**
   * Deadline for each Core read. A read that does not land within it rejects with an
   * Unreachable error.
   * @default TimeSpan.seconds(30)
   */
  fetchTimeout?: TimeSpan;
}

/** @returns a reader of reduced ranges. */
export const createReduced = ({
  readRemote,
  batchDebounce,
  paired,
  fetchTimeout = DEFAULT_FETCH_TIMEOUT,
}: ReducedProps): Reduced =>
  new Shared({
    batchDebounce,
    paired,
    id: ({ range, pointLimit, aggregation }) =>
      `${range.start.valueOf()}/${range.end.valueOf()}/${pointLimit}/${aggregation}`,
    read: async ({ range, pointLimit, aggregation }, keys) =>
      await withDeadline(
        readRemote(range, keys, { variant: "limit", aggregation, pointLimit }),
        fetchTimeout,
        `read of ${range.toString()}`,
      ),
  });

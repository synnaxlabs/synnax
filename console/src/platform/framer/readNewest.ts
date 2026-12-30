// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, type Synnax, UnsupportedError } from "@synnaxlabs/client";
import { TimeStamp } from "@synnaxlabs/x";

const readEnd = async (client: Synnax, key: channel.Key): Promise<TimeStamp | null> => {
  try {
    const { series } = await client.readLatest([key], 1);
    return series.findLast((s) => !s.timeRange.isZero)?.timeRange.end ?? null;
  } catch (e) {
    // The Core stores no samples for a calculation over virtual channels.
    if (UnsupportedError.matches(e)) return null;
    throw e as Error;
  }
};

/**
 * @returns the end of the newest stored sample of the channels, or null when they store
 * none. A calculated channel stores what its inputs do.
 */
export const readNewest = async (
  client: Synnax,
  channels: channel.Key[],
): Promise<TimeStamp | null> => {
  // Each channel reads alone, since the Core rejects a read that holds a calculation
  // over virtual channels.
  const ends = await Promise.all(channels.map((key) => readEnd(client, key)));
  const known = ends.filter((end) => end != null);
  return known.length === 0 ? null : TimeStamp.max(...known);
};

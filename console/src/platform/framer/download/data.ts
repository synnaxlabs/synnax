// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, Synnax } from "@synnaxlabs/client";
import { type TimeRange, TimeStamp } from "@synnaxlabs/x";

import { readNewest } from "@/platform/framer/readNewest";
import { SavedData } from "@/platform/saved-data";

/** What a file of the channels can hold. */
export interface Source {
  channels: channel.Key[];
  /** The time from the first saved sample to the last. Absent with none. */
  stored?: TimeRange;
  /** The end of the newest sample. Absent with none. */
  newest?: TimeStamp;
  /** Whether a channel is calculated, so that it has samples but saves none. */
  calculated: boolean;
}

// A calculated channel saves no data, so its samples say where it ends.
const loadCalculated = async (client: Synnax, keys: channel.Key[]) => {
  const channels = await client.channels.retrieve(keys);
  const calculated = channels.filter((c) => c.calculated).map(({ key }) => key);
  return { calculated, end: await readNewest(client, calculated) };
};

export const loadSource = async (
  client: Synnax,
  keys: channel.Key[],
): Promise<Source> => {
  const [usage, { calculated, end }] = await Promise.all([
    client.diskUsage(keys),
    loadCalculated(client, keys),
  ]);
  const stored = SavedData.storedIn(usage);
  const ends = [stored?.end, end].filter((time) => time != null);
  const newest = ends.length === 0 ? undefined : TimeStamp.max(...ends);
  return { channels: keys, stored, newest, calculated: calculated.length > 0 };
};

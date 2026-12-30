// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, Synnax } from "@synnaxlabs/client";
import type { TimeRange, TimeStamp } from "@synnaxlabs/x";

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

export const loadSource = async (
  client: Synnax,
  keys: channel.Key[],
): Promise<Source> => {
  const [usage, channels] = await Promise.all([
    client.diskUsage(keys),
    client.channels.retrieve(keys),
  ]);
  const stored = SavedData.storedIn(usage);
  const calculated = channels.filter((c) => c.calculated).map(({ key }) => key);
  const newest = stored?.end ?? (await readNewest(client, calculated)) ?? undefined;
  return { channels: keys, stored, newest, calculated: calculated.length > 0 };
};

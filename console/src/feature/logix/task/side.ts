// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import type { deep } from "@synnaxlabs/x";

import type { Channel, ReadChannel, WriteChannel } from "@/feature/logix/task/types";

/** How a task reads or writes tags: where an entry keeps its channel. */
export interface Side<C extends Channel> {
  /** @returns the path of the Synnax channel of an entry. */
  path: (entry: deep.Path<C>) => deep.Target<channel.Key>;
  /** @returns the Synnax channel of an entry, or 0 for none. */
  get: (entry: C) => channel.Key;
  /** Whether the channel of an entry commands its tag. */
  commands: boolean;
}

export const READS: Side<ReadChannel> = {
  path: ({ channel }) => channel,
  get: ({ channel }) => channel,
  commands: false,
};

export const WRITES: Side<WriteChannel> = {
  path: ({ cmdChannel }) => cmdChannel,
  get: ({ cmdChannel }) => cmdChannel,
  commands: true,
};

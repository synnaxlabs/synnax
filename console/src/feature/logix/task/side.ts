// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";

import type { Channel, ReadChannel, WriteChannel } from "@/feature/logix/task/types";

/** How a task reads or writes tags: where its channels and their bindings are. */
export interface Side<C extends Channel> {
  /** The list of a controller that binds the channels to their tags. */
  bindings: "reads" | "writes";
  /** Ends the name of each new channel. */
  suffix: string;
  /** @returns the Synnax channel of a task channel, or 0 for none. */
  get: (channel: C) => channel.Key;
  /** @returns the fields that give a task channel its Synnax channel. */
  set: (key: channel.Key) => Partial<C>;
}

export const READS: Side<ReadChannel> = {
  bindings: "reads",
  suffix: "",
  get: ({ channel }) => channel,
  set: (channel) => ({ channel }),
};

export const WRITES: Side<WriteChannel> = {
  bindings: "writes",
  suffix: "_cmd",
  get: ({ cmdChannel }) => cmdChannel,
  set: (cmdChannel) => ({ cmdChannel }),
};

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, query } from "@synnaxlabs/client";
import { Channel as PChannel } from "@synnaxlabs/pluto";
import { unique } from "@synnaxlabs/x";

import type { Channel } from "@/platform/icd/stored/channels";
import type { Task } from "@/platform/task";

export interface Channels {
  /**
   * Each stored channel that exists, by key. It holds index channels too, so the time
   * field's index is found; {@link bindingsOf} never binds a field to one.
   */
  channels: ReadonlyMap<channel.Key, Channel>;
  /**
   * True while the channels load. Each control that binds waits for them, as the Core
   * refuses a channel that a field does not convert to.
   */
  bindDisabled: boolean;
}

/** @returns the channels in read, the read properties of a device. */
export const useChannels = (
  read: Record<string, Pick<Task.ReadChannelProps, "channels">>,
): Channels => {
  const keys = unique
    .unique(Object.values(read).flatMap(({ channels }) => Object.values(channels)))
    .filter((key) => key !== 0);
  const { data, variant } = PChannel.useResultMultiple(
    keys.length === 0 ? null : query.keysRequest(keys),
  );
  return {
    channels: new Map(
      data?.map(({ key, dataType, isIndex, index }) => [
        key,
        { dataType: dataType.toString(), index: isIndex ? key : index },
      ]),
    ),
    bindDisabled: keys.length > 0 && variant !== "success",
  };
};

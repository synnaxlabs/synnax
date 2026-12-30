// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DisconnectedError, type group } from "@synnaxlabs/client";
import { Synnax } from "@synnaxlabs/pluto";

import type { Channel } from "@/platform/channel";
import { SavedData } from "@/platform/saved-data";

/** The channels in the folders, at any depth, or every channel. */
export type Start = group.Key[] | "all";

const NO_CHOICES: Channel.Choices = {};

export interface StartResult {
  /** The keys of the channels, by name. Absent until they load. */
  keys?: channel.Key[];
  /** What to choose from. It has no root until the keys load or fail to. */
  choices: Channel.Choices;
  error?: Error;
  retry: () => void;
}

/**
 * Reads the channels that a dialog starts with from the Core. The choices can come from
 * an old list that is still to refresh, and a dialog keeps the channels it starts with.
 * @param start - What to start with, or null when the dialog has its channels.
 */
export const useStart = (
  start: Start | null,
  where: channel.Where,
  choices: Channel.Choices,
): StartResult => {
  const client = Synnax.use();
  const key = client == null || start == null ? null : start.toString();
  const { value, error, retry } = SavedData.useLoaded(key, async () => {
    if (client == null) throw new DisconnectedError();
    const channels = await client.channels.retrieve({
      where: {
        ...where,
        builtin: { eq: false },
        ...(start != null && start !== "all" && { within: start }),
      },
      order: { field: "name", descending: false },
    });
    return channels.map((ch) => ch.key);
  });
  const loading = key != null && value == null && error == null;
  return { keys: value, choices: loading ? NO_CHOICES : choices, error, retry };
};

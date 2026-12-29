// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, group } from "@synnaxlabs/client";
import { useState } from "react";

import { type Branch, keysIn, keysOf } from "@/platform/channel/choices";

/** The channels that a dialog starts with. With none of these, it starts with none. */
export interface StartingChannels {
  channels?: channel.Key[];
  /** Every channel in the folders, at any depth. */
  folders?: group.Key[];
  /** Every channel that the dialog offers. */
  all?: boolean;
}

const NO_KEYS: channel.Key[] = [];

const startingKeys = (
  { channels, folders, all }: StartingChannels,
  root?: Branch,
): channel.Key[] => {
  if (channels != null) return channels;
  if (root == null) return NO_KEYS;
  if (folders != null) return keysIn(root, folders);
  return all ? keysOf(root) : NO_KEYS;
};

/**
 * Holds the channels that the user chooses in a dialog. They are a fixed list from when
 * the choices load, so a channel that joins a folder later stays out.
 */
export const useChosen = (
  start: StartingChannels,
  root?: Branch,
): [channel.Key[], (channels: channel.Key[]) => void] => {
  const [picked, setPicked] = useState<channel.Key[]>();
  const chosen = picked ?? startingKeys(start, root);
  if (picked == null && root != null) setPicked(chosen);
  return [chosen, setPicked];
};

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, type device, type icd, type Synnax } from "@synnaxlabs/client";

import {
  applyMessage,
  type BoundMessage,
  boundMessage,
  type MessagePlan,
  planMessages,
  writtenChannels,
} from "@/platform/icd/configure";
import { retrieveMessages } from "@/platform/icd/read";
import { key as storedKey } from "@/platform/icd/stored/channels";
import { Task } from "@/platform/task";

/** @returns the key under which a device stores the channels of a message. */
const storedKeyOf = ({ source, read }: BoundMessage<icd.ReadEntry>): string =>
  storedKey(source.key, source.messages[read].message);

/**
 * @param device - The escaped name of the device.
 * @returns the start of the channel names of the entry with key, such as `port_2`: the
 * device and the position of the entry in entries, from 1.
 */
export const entryPrefix = (
  device: string,
  entries: icd.ReadEntry[],
  key: string,
): string => `${device}_${entries.findIndex((e) => e.key === key) + 1}`;

/**
 * Plans the channels of each message that entries read, in deploy order with one
 * planner, so no two messages write one channel.
 * @param device - The escaped name of the device, which starts each channel name.
 * @param stored - The channels that the device stores for each message.
 */
export const planEntries = (
  planner: Task.Planner,
  device: string,
  entries: icd.ReadEntry[],
  bound: BoundMessage<icd.ReadEntry>[],
  stored: Task.StoredChannels["read"] = {},
): MessagePlan[] =>
  planMessages(
    planner,
    bound,
    writtenChannels(entries),
    ({ source }) => entryPrefix(device, entries, source.key),
    (b) => stored[storedKeyOf(b)],
  );

/**
 * Gives each field that an enabled entry reads a channel, named after the device and
 * the position of the entry, such as `port_2_pressure`, and binds it. Rewrites the
 * reads of entries in place. Reuses the channels in stored, and adds each channel to
 * stored as it creates it, so a deploy that fails partway keeps them for the next.
 *
 * @throws {ValidationError} if the task cannot read a message of an enabled entry.
 */
export const configureEntries = async (
  client: Synnax,
  entries: icd.ReadEntry[],
  dev: Pick<device.Device, "name">,
  stored: Task.StoredChannels["read"],
): Promise<void> => {
  const enabled = entries.filter(({ disabled }) => !disabled);
  const messages = await retrieveMessages(
    client,
    enabled.map(({ icd }) => icd),
  );
  const position = (entry: icd.ReadEntry): number => entries.indexOf(entry) + 1;
  // Every message is checked before any channel is created.
  const bound = enabled.flatMap((entry) =>
    entry.messages.map((_, read) =>
      boundMessage(messages, entry, read, `entry ${position(entry)}`),
    ),
  );
  const device = channel.escapeInvalidName(dev.name);
  const plans = await Task.planChannels(client, (planner) =>
    planEntries(planner, device, entries, bound, stored),
  );
  for (const [i, b] of bound.entries())
    await applyMessage(client, b, plans[i], { read: stored, key: storedKeyOf(b) });
};

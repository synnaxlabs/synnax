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
  keptChannels,
  type MessagePlan,
  planMessage,
} from "@/platform/icd/configure";
import { retrieveMessages } from "@/platform/icd/read";
import { Task } from "@/platform/task";

/** @returns the channels that enabled entries bind. The Core skips disabled ones. */
const writtenChannels = (entries: icd.ReadEntry[]): Set<channel.Key> => {
  const written = new Set(
    entries
      .filter(({ disabled }) => !disabled)
      .flatMap(({ messages }) =>
        messages.flatMap(({ bindings }) => bindings.map((b) => b.channel)),
      ),
  );
  written.delete(0);
  return written;
};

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
 * planner. A message plans with the channels that earlier ones keep, so no two messages
 * write one channel.
 * @param device - The escaped name of the device, which starts each channel name.
 */
export const planEntries = (
  planner: Task.Planner,
  device: string,
  entries: icd.ReadEntry[],
  bound: BoundMessage<icd.ReadEntry>[],
): MessagePlan[] => {
  const written = writtenChannels(entries);
  const plans: MessagePlan[] = [];
  for (const b of bound) {
    const prefix = entryPrefix(device, entries, b.source.key);
    const plan = planMessage(planner, b, prefix, undefined, written, bound);
    keptChannels(plan).forEach((ch) => written.add(ch));
    plans.push(plan);
  }
  return plans;
};

/**
 * Gives each field that an enabled entry reads a channel, named after the device and
 * the position of the entry, such as `port_2_pressure`, and binds it. Rewrites the
 * reads of entries in place.
 *
 * @throws {ValidationError} if the task cannot read a message of an enabled entry.
 */
export const configureEntries = async (
  client: Synnax,
  entries: icd.ReadEntry[],
  dev: Pick<device.Device, "name">,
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
    planEntries(planner, device, entries, bound),
  );
  for (const [i, b] of bound.entries()) await applyMessage(client, b, plans[i]);
};

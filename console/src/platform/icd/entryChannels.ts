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
export const writtenChannels = (entries: icd.ReadEntry[]): Set<channel.Key> => {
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
 * Plans the channels of each message, in deploy order with one planner. A message plans
 * with the channels that earlier ones keep added to written, so no two messages write
 * one channel.
 * @param prefixOf - Returns the prefix of the channel names of an entry.
 */
export const planEntries = (
  planner: Task.Planner,
  prefixOf: (entry: icd.ReadEntry) => string,
  bound: BoundMessage<icd.ReadEntry>[],
  written: Set<channel.Key>,
): MessagePlan[] => {
  const plans: MessagePlan[] = [];
  for (const b of bound) {
    const plan = planMessage(planner, b, prefixOf(b.source), undefined, written, bound);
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
    planEntries(
      planner,
      (entry) => `${device}_${position(entry)}`,
      bound,
      writtenChannels(entries),
    ),
  );
  for (const [i, b] of bound.entries()) await applyMessage(client, b, plans[i]);
};

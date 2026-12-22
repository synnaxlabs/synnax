// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, icd } from "@synnaxlabs/client";

import { converts } from "@/platform/icd/dataType";
import { type Field, storedKey } from "@/platform/icd/read";
import type { Task } from "@/platform/task";

/** The facts of a stored channel that the binding of a field checks. */
export interface Channel {
  dataType: string;
  /** The index of the channel: its own key for an index, 0 for a virtual channel. */
  index: channel.Key;
}

/**
 * @returns the index of a message: the channel of its time field when that is an index,
 * else the index of the first channel that it binds, or 0. Reads the channels in
 * channels alone.
 */
export const indexOf = (
  { time, bindings }: Pick<icd.ReadMessage, "time" | "bindings">,
  channels: ReadonlyMap<channel.Key, Channel>,
): channel.Key => {
  const own = bindings.find(({ field }) => field === time)?.channel ?? 0;
  if (own !== 0 && channels.get(own)?.index === own) return own;
  for (const b of bindings) {
    const index = channels.get(b.channel)?.index ?? 0;
    if (index !== 0) return index;
  }
  return 0;
};

/**
 * @returns the bindings of fields, each to the channel stored for it. A field gets no
 * channel when its stored channel is in written, as the Core refuses a channel that two
 * bindings write, when it is an index channel, which the plan gives the time field at
 * deploy, when it does not convert to the data type of the channel in channels, or when
 * the channel is on another index than index. The first field that binds a
 * channel on an index sets index, when it is 0. Adds the channels it binds to written.
 */
export const bindingsOf = (
  stored: Record<string, channel.Key>,
  fields: Field[],
  written: Set<channel.Key>,
  channels: ReadonlyMap<channel.Key, Channel>,
  index: channel.Key = 0,
): icd.ReadBinding[] => {
  let at = index;
  return fields.map((f) => {
    const ch = stored[storedKey(f)] ?? 0;
    const held = channels.get(ch);
    if (
      written.has(ch) ||
      held == null ||
      held.index === ch ||
      !converts(f, held.dataType) ||
      (held.index !== 0 && at !== 0 && held.index !== at)
    )
      return icd.readBindingZ.parse({ field: f.key });
    written.add(ch);
    if (at === 0) at = held.index;
    return icd.readBindingZ.parse({ field: f.key, channel: ch });
  });
};

/** Where the read properties of a device store the channels of one source. */
export interface Source {
  /** The key of the source. The key of each of its messages extends it. */
  key: string;
  /** The messages that the source reads. */
  messages: icd.ReadMessage[];
  /** Whether the source is disabled. */
  disabled?: boolean;
}

/** @returns the key of the read properties that store the channels of a message. */
export const key = (source: string, message: icd.MessageKey): string =>
  `${source}#${message}`;

/**
 * @returns whether at is the key of a message of the source with key source. A source
 * key may hold "#", and a message key never does.
 */
const inSource = (at: string, source: string): boolean => {
  const message = at.slice(source.length + 1);
  return at.startsWith(`${source}#`) && message !== "" && !message.includes("#");
};

/**
 * @returns the keys of the messages that stored holds channels for at the source with
 * key source.
 */
export const messagesAt = (
  stored: Record<string, unknown>,
  source: string,
): icd.MessageKey[] =>
  Object.keys(stored)
    .filter((at) => inSource(at, source))
    .map((at) => at.slice(source.length + 1))
    // A legacy key whose record key holds "#" can pass as one.
    .filter((message) => icd.messageKeyZ.safeParse(message).success);

/** @returns the channels that stored holds for read r of source. */
export const of = (
  stored: Record<string, Task.ReadChannelProps>,
  { key: sourceKey, messages }: Source,
  r: number,
): Task.ReadChannelProps | undefined => stored[key(sourceKey, messages[r].message)];

/**
 * @returns the channel that stored holds for each pointer of source, for a message
 * that the source reads first. The channels of the message itself come first. The
 * channels of a later read of the source stay with that read.
 */
export const channels = (
  stored: Record<string, Task.ReadChannelProps>,
  source: Source,
  message: icd.MessageKey,
): Record<string, channel.Key> => {
  const claimed = new Set(
    source.messages.slice(1).map(({ message }) => stored[key(source.key, message)]),
  );
  const merged: Record<string, channel.Key> = {};
  for (const [at, props] of Object.entries(stored))
    if (inSource(at, source.key) && !claimed.has(props))
      Object.assign(merged, props.channels);
  return { ...merged, ...stored[key(source.key, message)]?.channels };
};

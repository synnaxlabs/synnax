// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type channel,
  NotFoundError,
  type scale,
  type Synnax,
} from "@synnaxlabs/client";
import { DataType, payload, unique } from "@synnaxlabs/x";

import { firstFree, numberedNames } from "@/platform/task/numberedNames";
import type { Channel } from "@/platform/task/types";

/** The channels that an input of a read task writes. */
export interface ReadBinding {
  channel?: channel.Key;
  /** Absent on an input that does not save its raw readings, or cannot. */
  raw?: scale.RawReadings;
}

/** An input of a read task, as a deploy finds it. */
export interface ReadInput {
  /** Unique in the task, and the same after the deploy. */
  key: string;
  /** The part of the config that holds the channels of the input. */
  binding: ReadBinding;
}

/** @returns the enabled channels of a read task, each as an input. */
export const readInputs = (channels: (Channel & ReadBinding)[]): ReadInput[] =>
  channels
    .filter(({ disabled }) => !disabled)
    .map((binding) => ({ key: binding.key, binding }));

/** @returns a copy of an input that takes new channels at the next deploy. */
export const unbindRead = <B extends ReadBinding>(binding: B): B => ({
  ...binding,
  channel: 0,
  ...(binding.raw != null && { raw: { channel: 0 } }),
});

/**
 * @returns the name of the channel for the raw readings of the channel with name:
 * `tank_raw` for `tank` and for `tank_scaled`.
 */
export const rawChannelName = (name: string): string =>
  `${name.replace(/_scaled$/, "")}_raw`;

type RawChannel = Pick<
  channel.Channel,
  "name" | "dataType" | "virtual" | "group" | "project"
>;

const NUMBERS: ReadonlySet<payload.Kind | undefined> = new Set([
  "float",
  "integer",
  "unsigned",
]);

/**
 * @returns the channel that saves the raw readings of ch, beside it. Undefined when ch
 * holds no numbers, so it has none.
 */
const rawChannelOf = (ch: channel.Channel): RawChannel | undefined => {
  const { name, dataType, virtual, group, project } = ch;
  const kind = payload.kindOf(dataType);
  if (!NUMBERS.has(kind)) return undefined;
  return {
    name: rawChannelName(name),
    // Volts need the fraction that an integer drops.
    dataType: kind === "float" ? dataType : DataType.FLOAT64,
    virtual,
    group,
    project,
  };
};

/**
 * Gives each input that saves its raw readings a channel for them, beside the channel
 * of its values. An input keeps the one it has, unless the deploy gave it another
 * channel of values. A new channel whose name is taken gets a number, such as `_2`.
 *
 * @param before - The inputs as they were before the deploy gave them channels.
 * @param after - The inputs with their channels. Each binding is updated in place.
 * @throws {NotFoundError} if the channel of such an input does not exist.
 */
export const bindRawChannels = async (
  client: Synnax,
  before: ReadInput[],
  after: ReadInput[],
): Promise<void> => {
  const former = new Map(before.map(({ key, binding }) => [key, binding.channel]));
  const unbound: { binding: ReadBinding; channel: channel.Key }[] = [];
  for (const { key, binding } of after) {
    const { channel = 0, raw } = binding;
    if (channel === 0 || raw == null) continue;
    if (raw.channel === 0 || former.get(key) !== channel)
      unbound.push({ binding, channel });
  }
  if (unbound.length === 0) return;
  const channels = await client.channels.retrieve(
    unique.unique(unbound.map(({ channel }) => channel)),
  );
  const raws = new Map(channels.map((ch) => [ch.key, rawChannelOf(ch)]));
  const missing = unbound.find(({ channel }) => !raws.has(channel));
  if (missing != null)
    throw new NotFoundError(`Found no channel with key ${missing.channel}`);
  const names = [...raws.values()].flatMap((raw) => (raw == null ? [] : [raw.name]));
  if (names.length === 0) return;
  const holders = await client.channels.retrieve({
    where: { name: { regex: numberedNames(names) } },
  });
  const taken = new Set(holders.map(({ name }) => name));
  const creates: { binding: ReadBinding; raw: RawChannel }[] = [];
  for (const { binding, channel } of unbound) {
    const raw = raws.get(channel);
    if (raw == null) continue;
    const name = firstFree(raw.name, (n) => taken.has(n));
    taken.add(name);
    creates.push({ binding, raw: { ...raw, name } });
  }
  // One request, so a deploy that fails here leaves no channel behind.
  const created = await client.channels.create(creates.map(({ raw }) => raw));
  creates.forEach(({ binding }, i) => {
    binding.raw = { channel: created[i].key };
  });
};

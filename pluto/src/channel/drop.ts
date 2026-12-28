// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { DataType } from "@synnaxlabs/x";

/** What a drop reads from each channel it takes. */
export type Dropped = Pick<channel.Channel, "key" | "name" | "dataType">;

/** How a readout shows the values of a channel. */
export type ValueKind = "number" | "text";

/**
 * What a drop puts in one place: one channel, or a command and its state. A channel
 * whose name ends in _cmd is a command, and any other channel is a state.
 */
export interface DropEntry {
  /** The name of the channel, or the name that a command and its state share. */
  name: string;
  kind: ValueKind;
  state?: Dropped;
  command?: Dropped;
}

const COMMAND = "_cmd";
const STATE = "_state";

/** @returns how a readout shows the channel, or null when none can. */
export const valueKindOf = ({
  dataType,
}: Pick<Dropped, "dataType">): ValueKind | null => {
  if (dataType.matches(DataType.TIMESTAMP, DataType.VIDEO)) return null;
  if (dataType.isVariable) return "text";
  return dataType.isNumeric ? "number" : null;
};

const baseOf = (name: string, suffix: string): string | null =>
  name.length > suffix.length && name.endsWith(suffix)
    ? name.slice(0, -suffix.length)
    : null;

type Pair = Required<Pick<DropEntry, "name" | "state" | "command">>;

const pairOf = (ch: Dropped, named: Map<string, Dropped[]>): Pair | null => {
  const find = (name: string): Dropped | undefined =>
    named.get(name)?.find(({ dataType }) => dataType.equals(ch.dataType));
  for (const name of [baseOf(ch.name, COMMAND), baseOf(ch.name, STATE), ch.name]) {
    if (name == null) continue;
    const command = find(`${name}${COMMAND}`);
    const state = find(`${name}${STATE}`) ?? find(name);
    if (command == null || state == null) continue;
    if (command.key === ch.key || state.key === ch.key) return { name, state, command };
  }
  return null;
};

/**
 * @returns what a drop makes of the channels, in their order. A <base>_cmd channel and
 * the <base>_state channel of the same numeric data type make one entry, at the place
 * of the first of the two. With no such <base>_state, <base> is the state. Each channel
 * is in one entry at most. A channel that no readout shows, such as a timestamp, UUID,
 * or video channel, is in none.
 */
export const dropEntriesOf = (channels: Dropped[]): DropEntry[] => {
  const named = Map.groupBy(channels, ({ name }) => name);
  const used = new Set<channel.Key>();
  return channels.flatMap((ch): DropEntry[] => {
    const kind = valueKindOf(ch);
    if (kind == null || used.has(ch.key)) return [];
    used.add(ch.key);
    const pair = kind === "number" ? pairOf(ch, named) : null;
    const other = pair?.state.key === ch.key ? pair.command : pair?.state;
    if (pair != null && other != null && !used.has(other.key)) {
      used.add(other.key);
      return [{ ...pair, kind }];
    }
    const slot = baseOf(ch.name, COMMAND) == null ? "state" : "command";
    return [{ name: ch.name, kind, [slot]: ch }];
  });
};

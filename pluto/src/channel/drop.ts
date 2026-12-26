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

const COMMAND = "_cmd";
const STATE = "_state";

/**
 * @returns how a readout shows the values of the channel, or null when none can, as for
 * a timestamp, UUID, or video channel.
 */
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

/** @returns whether the name of the channel ends in _cmd, so it takes commands. */
export const isCommand = ({ name }: Pick<Dropped, "name">): boolean =>
  baseOf(name, COMMAND) != null;

/** The two channels of one control, and the name that they share. */
export interface Pair {
  base: string;
  state: Dropped;
  command: Dropped;
}

/**
 * @returns the pair of the channels that holds the channel, or null when none does. A
 * <base>_cmd channel pairs with the <base>_state channel of the same numeric data type,
 * or with the <base> one when there is no such <base>_state.
 */
export const pairOf = (ch: Dropped, channels: Dropped[]): Pair | null => {
  if (valueKindOf(ch) !== "number") return null;
  const find = (name: string): Dropped | undefined =>
    channels.find((c) => c.name === name && c.dataType.equals(ch.dataType));
  for (const base of [baseOf(ch.name, COMMAND), baseOf(ch.name, STATE), ch.name]) {
    if (base == null) continue;
    const command = find(`${base}${COMMAND}`);
    const state = find(`${base}${STATE}`) ?? find(base);
    if (command == null || state == null) continue;
    if (command.key === ch.key || state.key === ch.key) return { base, state, command };
  }
  return null;
};

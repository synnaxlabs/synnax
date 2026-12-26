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

import { Channel } from "@/channel";
import { Cell } from "@/table/cells";

/** What a drop puts in one cell: a channel, or a command and its state. */
export interface Entry {
  /** The name of the channel, or the name that a command and its state share. */
  name: string;
  /** The type of a cell that the entry does not fit. */
  variant: "readout" | "switch" | "setpoint";
  /** The channel to show. */
  state?: channel.Key;
  /** The channel that takes commands. */
  command?: channel.Key;
  kind: Channel.ValueKind;
}

/**
 * @returns the entries that a drop of the channels makes, in their order. A numeric,
 * string, JSON, or bytes channel makes a readout. A pair makes one control, at the
 * place of the first of the two: a switch for uint8, else a setpoint. Timestamp, UUID,
 * and video channels make none.
 */
export const entriesOf = (channels: Channel.Dropped[]): Entry[] => {
  const used = new Set<channel.Key>();
  return channels.flatMap((ch): Entry[] => {
    const kind = Channel.valueKindOf(ch);
    if (used.has(ch.key) || kind == null) return [];
    used.add(ch.key);
    const pair = Channel.pairOf(ch, channels);
    if (pair == null) {
      const slot = Channel.isCommand(ch) ? "command" : "state";
      return [{ name: ch.name, variant: "readout", [slot]: ch.key, kind }];
    }
    const { base: name, state, command } = pair;
    used.add(state.key).add(command.key);
    const variant = ch.dataType.equals(DataType.UINT8) ? "switch" : "setpoint";
    return [{ name, variant, state: state.key, command: command.key, kind }];
  });
};

// bind returns null when the entry does not fit the type of the cell.
const bind = (config: Cell.Config, entry: Entry): Cell.Config | null => {
  const { state, command, kind } = entry;
  const isPair = state != null && command != null;
  switch (config.variant) {
    case "text":
      return null;
    case "readout":
      return isPair ? null : { ...config, channel: state ?? command ?? 0 };
    case "button":
      return state != null || command == null || kind === "text"
        ? null
        : { ...config, commandChannel: command };
    default:
      return kind === "text"
        ? null
        : {
            ...config,
            stateChannel: state ?? config.stateChannel,
            commandChannel: command ?? config.commandChannel,
          };
  }
};

/**
 * @returns the cell with the entry in it, and the words for what it loses. A cell of a
 * type that the entry fits keeps its type and its look.
 */
export const fill = (
  config: Cell.Config,
  entry: Entry,
): { config: Cell.Config; lost: string[] } => {
  const bound = bind(config, entry);
  if (bound != null) return { config: bound, lost: [] };
  const { variant } = entry;
  const changed = bind(Cell.changeConfig(config, variant), entry);
  if (changed == null) throw new Error(`a ${variant} cell takes no ${entry.name}`);
  return { config: changed, lost: Cell.lossesOf(config, variant) };
};

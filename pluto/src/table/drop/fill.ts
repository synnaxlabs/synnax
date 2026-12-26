// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType } from "@synnaxlabs/x";

import type { Channel } from "@/channel";
import { Cell } from "@/table/cells";

// variantOf returns the type of a cell that the entry does not fit.
const variantOf = ({ state, command }: Channel.DropEntry): Cell.Variant => {
  if (state == null || command == null) return "readout";
  return state.dataType.equals(DataType.UINT8) ? "switch" : "setpoint";
};

// bind returns null when the entry does not fit the type of the cell.
const bind = (config: Cell.Config, entry: Channel.DropEntry): Cell.Config | null => {
  const { state, command, kind } = entry;
  switch (config.variant) {
    case "text":
      return null;
    case "readout":
      return state != null && command != null
        ? null
        : { ...config, channel: (state ?? command)?.key ?? 0 };
    case "button":
      return state != null || command == null || kind === "text"
        ? null
        : { ...config, commandChannel: command.key };
    default:
      return kind === "text"
        ? null
        : {
            ...config,
            stateChannel: state?.key ?? config.stateChannel,
            commandChannel: command?.key ?? config.commandChannel,
          };
  }
};

/**
 * @returns the cell with the entry in it, and the words for what it loses. A cell of a
 * type that the entry fits keeps its type and its look. Any other becomes a readout for
 * one channel. For a command and its state it becomes a switch when they are uint8,
 * else a setpoint.
 */
export const fill = (
  config: Cell.Config,
  entry: Channel.DropEntry,
): { config: Cell.Config; lost: string[] } => {
  const bound = bind(config, entry);
  if (bound != null) return { config: bound, lost: [] };
  const variant = variantOf(entry);
  const changed = bind(Cell.changeConfig(config, variant), entry);
  if (changed == null) throw new Error(`a ${variant} cell takes no ${entry.name}`);
  return { config: changed, lost: Cell.lossesOf(config, variant) };
};

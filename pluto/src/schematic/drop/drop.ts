// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { DataType } from "@synnaxlabs/x";

import { Channel as BaseChannel } from "@/channel";
import { Node } from "@/schematic/node";

/** What a drop reads from each channel it takes. */
export type Channel = BaseChannel.Dropped;

const VALVE = "gate_valve";

// The kinds of channel that each variant takes. A variant not here takes numbers.
const SLOT_KINDS: Partial<Record<Node.Variant, readonly BaseChannel.ValueKind[]>> = {
  input: ["text"],
  readout: ["number", "text"],
};
const NUMBERS: readonly BaseChannel.ValueKind[] = ["number"];

const valveSpec = (): schematic.symbol.Spec => {
  const spec = Node.BUILTINS.get(VALVE);
  if (spec == null) throw new Error(`no built-in ${VALVE} symbol`);
  return spec;
};

const configOf = ({ state, command }: BaseChannel.DropEntry): Node.Config => {
  if (state == null || command == null) {
    const readout = Node.createConfig({ variant: "readout" });
    return Node.bind(readout, { state: (state ?? command)?.key });
  }
  const slots = { state: state.key, command: command.key };
  if (!state.dataType.equals(DataType.UINT8))
    return Node.bind(Node.createConfig({ variant: "setpoint" }), slots);
  const valve = Node.createConfig({
    variant: "symbol",
    spec: { type: "builtin", name: VALVE },
  });
  return Node.bind(valve, slots, valveSpec());
};

/** Dropped is the name and config of a symbol that a drop makes. */
export type Dropped = Pick<schematic.Node, "name" | "config">;

/**
 * @returns the name and config of each symbol that a drop of the channels makes, in
 * their order. A numeric, string, JSON, or bytes channel makes a readout. A command and
 * its state make one symbol: a valve for uint8, else a setpoint. Timestamp, UUID, and
 * video channels make none. Each symbol takes the name of its channel, or the name that
 * a command and its state share.
 */
export const symbolsOf = (channels: Channel[]): Dropped[] =>
  BaseChannel.dropEntriesOf(channels).map((entry) => ({
    name: entry.name,
    config: configOf(entry),
  }));

/**
 * @returns the config with the channels bound to its slots, or null when they do not
 * fit it. One channel fills the command slot when its name ends in _cmd, and the state
 * slot when not. A command and its state fill both. A full slot takes the new channel.
 * @param spec - The symbol of a symbol node.
 */
export const fill = (
  config: Node.Config,
  channels: Channel[],
  spec?: Node.Bindable,
): Node.Config | null => {
  const [entry, ...rest] = BaseChannel.dropEntriesOf(channels);
  if (entry == null || rest.length > 0) return null;
  const { state, command, kind } = entry;
  // A channel that makes no entry does not fit any symbol.
  if (channels.length !== (state != null && command != null ? 2 : 1)) return null;
  if (!(SLOT_KINDS[config.variant] ?? NUMBERS).includes(kind)) return null;
  const room = new Set(Node.slotsIn(config, spec));
  if (state != null && !room.has("state")) return null;
  if (command != null && !room.has("command")) return null;
  return Node.bind(config, { state: state?.key, command: command?.key }, spec);
};

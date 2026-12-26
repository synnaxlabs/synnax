// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, schematic } from "@synnaxlabs/client";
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

const configOfPair = ({ state, command }: BaseChannel.Pair): Node.Config => {
  const slots = { state: state.key, command: command.key };
  if (!state.dataType.equals(DataType.UINT8))
    return Node.bind(Node.createConfig({ variant: "setpoint" }), slots);
  const config = Node.createConfig({
    variant: "symbol",
    spec: { type: "builtin", name: VALVE },
  });
  return Node.bind(config, slots, valveSpec());
};

/** Dropped is the name and config of a symbol that a drop makes. */
export type Dropped = Pick<schematic.Node, "name" | "config">;

/**
 * @returns the name and config of each symbol that a drop of the channels makes, in
 * their order. A numeric, string, JSON, or bytes channel makes a readout. A pair makes
 * one symbol, at the place of the first of the two: a valve for uint8, else a setpoint.
 * Timestamp, UUID, and video channels make none. Each symbol takes the name of its
 * channel, and a pair takes its base.
 */
export const symbolsOf = (channels: Channel[]): Dropped[] => {
  const used = new Set<channel.Key>();
  const symbols: Dropped[] = [];
  for (const ch of channels) {
    if (used.has(ch.key) || BaseChannel.valueKindOf(ch) == null) continue;
    const pair = BaseChannel.pairOf(ch, channels);
    if (pair != null && !used.has(pair.state.key) && !used.has(pair.command.key)) {
      used.add(pair.state.key).add(pair.command.key);
      symbols.push({ name: pair.base, config: configOfPair(pair) });
      continue;
    }
    used.add(ch.key);
    const config = Node.createConfig({ variant: "readout" });
    symbols.push({ name: ch.name, config: Node.bind(config, { state: ch.key }) });
  }
  return symbols;
};

/**
 * @returns the config with the channels bound to its slots, or null when they do not
 * fit it. One channel fills the command slot when its name ends in _cmd, and the state
 * slot when not. A pair fills both. A full slot takes the new channel.
 * @param spec - The symbol of a symbol node.
 */
export const fill = (
  config: Node.Config,
  channels: Channel[],
  spec?: Node.Bindable,
): Node.Config | null => {
  const [first] = channels;
  let slots: Node.Slots;
  if (channels.length === 1)
    slots = BaseChannel.isCommand(first)
      ? { command: first.key }
      : { state: first.key };
  else if (channels.length === 2) {
    const pair = BaseChannel.pairOf(first, channels);
    if (pair == null) return null;
    slots = { state: pair.state.key, command: pair.command.key };
  } else return null;
  const room = new Set(Node.slotsIn(config, spec));
  const kinds = SLOT_KINDS[config.variant] ?? NUMBERS;
  for (const ch of channels) {
    const kind = BaseChannel.valueKindOf(ch);
    if (kind == null || !kinds.includes(kind)) return null;
    if (!room.has(slots.state === ch.key ? "state" : "command")) return null;
  }
  return Node.bind(config, slots, spec);
};

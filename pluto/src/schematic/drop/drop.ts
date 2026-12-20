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

import { Node } from "@/schematic/node";

/** Channel is what a drop reads from each channel it takes. */
export type Channel = Pick<channel.Channel, "key" | "name" | "dataType" | "isIndex">;

const COMMAND = "_cmd";
const STATE = "_state";
const VALVE = "gate_valve";

// The slots of each variant that read or write text. Every other slot takes numbers.
const TEXT_SLOTS: Partial<Record<Node.Variant, readonly Node.Slot[]>> = {
  string_display: ["state"],
  input: ["state", "command"],
};

type Kind = "number" | "text";

// Index channels and channels of a type that no symbol shows make no symbol.
const kindOf = ({ dataType, isIndex }: Channel): Kind | null => {
  if (isIndex) return null;
  if (dataType.isVariable) return "text";
  return dataType.isNumeric ? "number" : null;
};

interface Pair {
  base: string;
  state: Channel;
  command: Channel;
}

const baseOf = (name: string, suffix: string): string | null =>
  name.length > suffix.length && name.endsWith(suffix)
    ? name.slice(0, -suffix.length)
    : null;

// A pair is a <base>_cmd and a <base>_state channel of the same numeric data type.
const pairOf = (ch: Channel, channels: Channel[]): Pair | null => {
  if (kindOf(ch) !== "number") return null;
  const asCommand = baseOf(ch.name, COMMAND);
  const base = asCommand ?? baseOf(ch.name, STATE);
  if (base == null) return null;
  const name = `${base}${asCommand == null ? COMMAND : STATE}`;
  const other = channels.find(
    (c) => c.name === name && c.dataType.equals(ch.dataType) && !c.isIndex,
  );
  if (other == null) return null;
  return asCommand == null
    ? { base, state: ch, command: other }
    : { base, state: other, command: ch };
};

const valveSpec = (): schematic.symbol.Spec => {
  const spec = Node.BUILTINS.get(VALVE);
  if (spec == null) throw new Error(`no built-in ${VALVE} symbol`);
  return spec;
};

const configOfPair = ({ state, command }: Pair): Node.Config => {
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
 * their order. A numeric channel makes a value, and a string, JSON, or bytes channel makes a
 * string display. A <base>_cmd and a <base>_state channel of one numeric data type make
 * one symbol, at the place of the first of the two: a valve for uint8, else a setpoint.
 * Index channels and UUID channels make none. Each symbol takes the name of its channel,
 * and a pair takes its base.
 */
export const symbolsOf = (channels: Channel[]): Dropped[] => {
  const used = new Set<channel.Key>();
  const symbols: Dropped[] = [];
  for (const ch of channels) {
    const kind = kindOf(ch);
    if (used.has(ch.key) || kind == null) continue;
    const pair = pairOf(ch, channels);
    if (pair != null && !used.has(pair.state.key) && !used.has(pair.command.key)) {
      used.add(pair.state.key).add(pair.command.key);
      symbols.push({ name: pair.base, config: configOfPair(pair) });
      continue;
    }
    used.add(ch.key);
    const config = Node.createConfig({
      variant: kind === "text" ? "string_display" : "value",
    });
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
    slots =
      baseOf(first.name, COMMAND) == null
        ? { state: first.key }
        : { command: first.key };
  else if (channels.length === 2) {
    const pair = pairOf(first, channels);
    if (pair == null) return null;
    slots = { state: pair.state.key, command: pair.command.key };
  } else return null;
  const room = new Set(Node.slotsIn(config, spec));
  for (const ch of channels) {
    const slot: Node.Slot = slots.state === ch.key ? "state" : "command";
    const kind: Kind =
      TEXT_SLOTS[config.variant]?.includes(slot) === true ? "text" : "number";
    if (!room.has(slot) || kindOf(ch) !== kind) return null;
  }
  return Node.bind(config, slots, spec);
};

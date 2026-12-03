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
  DisconnectedError,
  query,
  schematic,
  type Synnax as Client,
} from "@synnaxlabs/client";
import { DataType, uuid, xy } from "@synnaxlabs/x";

import { Node } from "@/schematic/node";
import { useSingleDispatch } from "@/schematic/queries";
import { Scope } from "@/schematic/scope";
import { Status } from "@synnaxlabs/lyra/status";
import { Synnax } from "@/synnax";

/** Channel is what a drop reads from each channel it takes. */
export type Channel = Pick<channel.Channel, "key" | "name" | "dataType" | "isIndex">;

// The space, in diagram pixels, between the tops of the symbols in a column.
const STEP = 90;

const COMMAND = "_cmd";
const STATE = "_state";
const VALVE = "valve";

// The variants whose state reads text. Every other slot takes numbers.
const TEXT_STATES = new Set<Node.Variant>(["string_display", "input"]);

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
  const spec = Node.BUILT_INS.get(VALVE);
  if (spec == null) throw new Error(`no built-in ${VALVE} symbol`);
  return spec;
};

const configOfPair = ({ base, state, command }: Pair): Node.Config => {
  const slots = { state: state.key, command: command.key };
  const label = { label: base };
  if (!state.dataType.equals(DataType.UINT8))
    return Node.bind(Node.createConfig({ variant: "setpoint", label }), slots);
  const config = Node.createConfig({
    variant: "symbol",
    spec: { type: "builtin", name: VALVE },
    label,
  });
  return Node.bind(config, slots, valveSpec());
};

/**
 * @returns the config of each symbol that a drop of the channels makes, in their
 * order. A numeric channel makes a value, and a string, JSON, or bytes channel makes a
 * string display. A <base>_cmd and a <base>_state channel of one numeric data type
 * make one symbol, at the place of the first of the two: a valve for uint8, else a
 * setpoint. Index channels and UUID channels make none. Each symbol takes the channel
 * name as its label, and a pair takes its base.
 */
export const configsOf = (channels: Channel[]): Node.Config[] => {
  const used = new Set<channel.Key>();
  const configs: Node.Config[] = [];
  for (const ch of channels) {
    const kind = kindOf(ch);
    if (used.has(ch.key) || kind == null) continue;
    const pair = pairOf(ch, channels);
    if (pair != null && !used.has(pair.state.key) && !used.has(pair.command.key)) {
      used.add(pair.state.key).add(pair.command.key);
      configs.push(configOfPair(pair));
      continue;
    }
    used.add(ch.key);
    const label = { label: ch.name };
    const config =
      kind === "text"
        ? Node.createConfig({ variant: "string_display", label })
        : Node.createConfig({ variant: "value", label });
    configs.push(Node.bind(config, { state: ch.key }));
  }
  return configs;
};

/**
 * @returns the config with the channels bound to its slots, or null when they do not
 * fit it. One channel fills the command slot when its name ends in _cmd, and the state
 * slot when not. A pair fills both. A full slot takes the new channel.
 * @param spec - The symbol of a symbol node.
 */
export const bind = (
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
    if (pair == null || pair.state === pair.command) return null;
    slots = { state: pair.state.key, command: pair.command.key };
  } else return null;
  const room = new Set(Node.slotsIn(config, spec));
  for (const ch of channels) {
    const slot: Node.Slot = slots.state === ch.key ? "state" : "command";
    const kind: Kind =
      slot === "state" && TEXT_STATES.has(config.variant) ? "text" : "number";
    if (!room.has(slot) || kindOf(ch) !== kind) return null;
  }
  return Node.bind(config, slots, spec);
};

const specOf = async (
  client: Client,
  config: Node.Config,
): Promise<schematic.symbol.Spec | undefined> => {
  if (config.variant !== "symbol") return undefined;
  switch (config.spec.type) {
    case "builtin":
      return Node.BUILT_INS.get(config.spec.name);
    case "custom":
      return (await client.schematics.symbols.retrieve({ key: config.spec.key })).data;
    case "missing":
      return undefined;
  }
};

export interface UseProps {
  /** Called with the keys of the symbols that a drop makes or binds. */
  onSelectionChange?: (keys: string[]) => void;
}

/**
 * Drop drops the channels with the given keys on the schematic. On a symbol that they
 * fit, they bind it. Elsewhere, they make the symbols that {@link configsOf} gives, in
 * a column whose top left corner is at position. The drop is one undo step, and it
 * selects what it made or bound.
 * @param target - The key of the node under the pointer, if any.
 */
export type Drop = (keys: channel.Key[], position: xy.XY, target?: string) => void;

/** use returns a function that drops channels on the schematic in scope. */
export const use = ({ onSelectionChange }: UseProps): Drop => {
  const key = Scope.use();
  const client = Synnax.use();
  const dispatch = useSingleDispatch();
  const handleError = Status.useErrorHandler();

  const bindTarget = async (
    c: Client,
    target: string,
    channels: Channel[],
  ): Promise<boolean> => {
    const s = c.schematics.watch({ key }).getCached();
    const base = query.isLive(s)
      ? s.nodes.find((n) => n.key === target)?.config
      : undefined;
    if (base == null || !Node.isConfig(base)) return false;
    const next = bind(base, channels, await specOf(c, base));
    if (next == null) return false;
    dispatch(schematic.setChanged({ key: target, base, next }));
    onSelectionChange?.([target]);
    return true;
  };

  return (keys, position, target) =>
    handleError(async () => {
      if (client == null)
        throw new DisconnectedError("Cannot drop channels: no Core connected.");
      const retrieved = new Map(
        (await client.channels.retrieve(keys)).map((ch) => [ch.key, ch]),
      );
      const channels = keys.flatMap((k) => retrieved.get(k) ?? []);
      if (target != null && (await bindTarget(client, target, channels))) return;
      const nodes = configsOf(channels).map((config, i) => ({
        key: uuid.create(),
        position: xy.translate(position, { x: 0, y: i * STEP }),
        config,
      }));
      if (nodes.length === 0) return;
      dispatch(nodes.map((node) => schematic.setNode({ node })));
      onSelectionChange?.(nodes.map((n) => n.key));
    }, "Failed to drop channels");
};

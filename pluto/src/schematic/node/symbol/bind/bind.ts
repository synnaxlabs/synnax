// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, schematic } from "@synnaxlabs/client";
import { unique } from "@synnaxlabs/x";

import type { Custom } from "@/schematic/node/common/custom";
import { telem } from "@/telem/aether";
import { control } from "@/telem/control/aether";
import type { symbolNode } from "@/vis/symbolNode/aether";

/**
 * @returns base with the enumeration, match, bounds, and default of each state replaced
 * by those that its binding sets.
 */
export const spec = (
  base: schematic.symbol.Spec,
  bindings: Omit<schematic.StateBinding, keyof schematic.FormatConfig | "source">[],
): schematic.symbol.Spec => {
  const byKey = new Map(bindings.map((b) => [b.key, b]));
  return {
    ...base,
    states: base.states.map((state) => {
      const b = byKey.get(state.key);
      if (b == null) return state;
      if (state.type === "number")
        return { ...state, bounds: b.bounds ?? state.bounds };
      return {
        ...state,
        enumeration: b.enumeration ?? state.enumeration,
        match: b.match ?? state.match,
        default: b.default ?? state.default,
      };
    }),
  };
};

/** @returns the key of each state whose binding sets its default. */
export const defaulted = (
  bindings: Pick<schematic.StateBinding, "key" | "default">[],
): Set<string> =>
  new Set(bindings.flatMap(({ key, default: d }) => (d == null ? [] : [key])));

/** Sourced is the source of one state of a symbol, and the unit of its numbers. */
export type Sourced = Pick<schematic.StateBinding, "key" | "source" | "units">;

// Two states can read one channel in two units, so a reading is keyed by both.
const channelKey = (channel: channel.Key, units: string = ""): string =>
  units === "" ? channel.toString() : `${channel} ${units}`;

/** @returns whether a binding gives its state a value: a local value, or a channel. */
export const sourced = ({ source }: Pick<schematic.StateBinding, "source">): boolean =>
  source?.type === "local" || (source?.type === "channel" && source.key != null);

/** @returns each channel that a bound state reads or commands, once. */
export const channels = (bindings: Sourced[]): channel.Key[] =>
  unique.unique(
    bindings.flatMap(({ source }) =>
      source?.type === "channel"
        ? [source.key, source.command].filter((key) => key != null)
        : [],
    ),
  );

/** ChannelTarget is a channel that a command writes, in the unit of its binding. */
export interface ChannelTarget {
  type: "channel";
  channel: channel.Key;
  units?: string;
}

/** Target is where a command writes: a channel, or the local value of a state. */
export type Target = ChannelTarget | { type: "local"; state: string };

/** @returns the key of the sink and of the newest command of a target. */
export const targetKey = ({ channel, units }: ChannelTarget): string =>
  channelKey(channel, units);

/**
 * @returns where command writes: the command channel of its state, the local value of
 * its state, or the channel that commands binds it to. Undefined when it has none.
 */
export const target = (
  command: Pick<schematic.symbol.Command, "key" | "state">,
  states: Sourced[],
  commands: schematic.CommandBinding[],
): Target | undefined => {
  if (command.state == null) {
    const binding = commands.find(({ key }) => key === command.key);
    if (binding == null) return undefined;
    return { type: "channel", channel: binding.channel, units: binding.units };
  }
  const { source, units } = states.find(({ key }) => key === command.state) ?? {};
  if (source?.type === "local") return { type: "local", state: command.state };
  if (source?.type === "channel" && source.command != null)
    return { type: "channel", channel: source.command, units };
  return undefined;
};

/** @returns each channel and unit that a command of spec writes, once. */
export const commandTargets = (
  spec: Pick<schematic.symbol.Spec, "commands">,
  states: Sourced[],
  commands: schematic.CommandBinding[],
): ChannelTarget[] => {
  const targets = new Map<string, ChannelTarget>();
  for (const command of spec.commands) {
    const t = target(command, states, commands);
    if (t?.type === "channel") targets.set(targetKey(t), t);
  }
  return Array.from(targets.values());
};

/** @returns each channel that a command of spec writes, once. */
export const commandChannels = (
  ...args: Parameters<typeof commandTargets>
): channel.Key[] =>
  unique.unique(commandTargets(...args).map(({ channel }) => channel));

/** @returns a number sink for each target, by its key. */
export const sinks = (targets: ChannelTarget[]): Record<string, telem.NumberSinkSpec> =>
  Object.fromEntries(
    targets.map((t) => [
      targetKey(t),
      control.setChannelValue({ channel: t.channel, units: t.units }),
    ]),
  );

/** @returns a number source for each channel that a bound state reads or commands. */
export const sources = (bindings: Sourced[]): Record<string, telem.NumberSourceSpec> =>
  Object.fromEntries(
    bindings.flatMap(({ source, units }) =>
      source?.type === "channel"
        ? [source.key, source.command]
            .filter((channel) => channel != null)
            .map((channel) => [
              channelKey(channel, units),
              telem.streamChannelValue({ channel, units, shortest: true }),
            ])
        : [],
    ),
  );

const reading = (
  readings: Record<string, symbolNode.Reading>,
  key: string,
): symbolNode.Reading | undefined =>
  Object.hasOwn(readings, key) ? readings[key] : undefined;

/**
 * @returns the reading of each bound state that has a source, by its key: that of its
 * channel, or its local value. A state whose channel has no data reads NaN.
 */
export const read = (
  bindings: Sourced[],
  readings: Record<string, symbolNode.Reading>,
): Custom.Readings => {
  const out = new Map<string, Custom.Reading>();
  for (const { key, source, units } of bindings)
    if (source?.type === "local") out.set(key, { value: source.value });
    else if (source?.type === "channel" && source.key != null) {
      const r = reading(readings, channelKey(source.key, units));
      out.set(key, { value: r?.value ?? NaN, stale: r?.stale });
    }
  return out;
};

/** @returns whether a state reads a stale channel. */
export const stale = (readings: Custom.Readings): boolean =>
  Array.from(readings.values()).some((r) => r.stale === true);

/**
 * @returns the channel of each bound state whose key passes the test, once. A local
 * value has the channel 0.
 */
export const channelsWhere = (
  bindings: Sourced[],
  test: (state: string) => boolean,
): channel.Key[] =>
  unique.unique(
    bindings.flatMap(({ key, source }) => {
      if (source == null || !test(key)) return [];
      return [source.type === "channel" ? (source.key ?? 0) : 0];
    }),
  );

/**
 * @returns the newest value on the command channel of each state, by the key of that
 * target. A channel with no value is not in it.
 */
export const commanded = (
  bindings: Sourced[],
  readings: Record<string, symbolNode.Reading>,
): Record<string, number> => {
  const out: Record<string, number> = {};
  for (const { source, units } of bindings) {
    if (source?.type !== "channel" || source.command == null) continue;
    const key = channelKey(source.command, units);
    const v = reading(readings, key)?.value;
    if (v != null) out[key] = v;
  }
  return out;
};

// Copyright 2026 Synnax Labs, Inc.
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

/** Sourced is the source of one state of a symbol. */
export type Sourced = Pick<schematic.StateBinding, "key" | "source">;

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

/** Target is where a command writes: a channel, or the local value of a state. */
export type Target =
  { type: "channel"; channel: channel.Key } | { type: "local"; state: string };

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
    return binding == null ? undefined : { type: "channel", channel: binding.channel };
  }
  const source = states.find(({ key }) => key === command.state)?.source;
  if (source?.type === "local") return { type: "local", state: command.state };
  if (source?.type === "channel" && source.command != null)
    return { type: "channel", channel: source.command };
  return undefined;
};

/** @returns each channel that a command of spec writes, once. */
export const commandChannels = (
  spec: Pick<schematic.symbol.Spec, "commands">,
  states: Sourced[],
  commands: schematic.CommandBinding[],
): channel.Key[] =>
  unique.unique(
    spec.commands.flatMap((command) => {
      const t = target(command, states, commands);
      return t?.type === "channel" ? [t.channel] : [];
    }),
  );

/** @returns a number sink for each channel in channels, by its key. */
export const sinks = (channels: channel.Key[]): Record<string, telem.NumberSinkSpec> =>
  Object.fromEntries(
    channels.map((key) => [key, control.setChannelValue({ channel: key })]),
  );

/** @returns a number source for each channel in channels, by its key. */
export const sources = (
  channels: channel.Key[],
): Record<string, telem.NumberSourceSpec> =>
  Object.fromEntries(
    channels.map((ch) => [ch, telem.streamChannelValue({ channel: ch })]),
  );

// Readings are keyed by channel.
const reading = (
  readings: Record<string, symbolNode.Reading>,
  key: channel.Key | undefined,
): symbolNode.Reading | undefined =>
  key != null && Object.hasOwn(readings, key) ? readings[key] : undefined;

/**
 * @returns the reading of each bound state that has a source, by its key: that of its
 * channel, or its local value. A state whose channel has no data reads NaN.
 */
export const read = (
  bindings: Sourced[],
  readings: Record<string, symbolNode.Reading>,
): Custom.Readings => {
  const out = new Map<string, Custom.Reading>();
  for (const { key, source } of bindings)
    if (source?.type === "local") out.set(key, { value: source.value });
    else if (source?.type === "channel" && source.key != null) {
      const r = reading(readings, source.key);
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
 * channel. A channel with no value is not in it.
 */
export const commanded = (
  bindings: Sourced[],
  readings: Record<string, symbolNode.Reading>,
): Record<string, number> => {
  const out: Record<string, number> = {};
  for (const { source } of bindings) {
    if (source?.type !== "channel" || source.command == null) continue;
    const { command } = source;
    const v = reading(readings, command)?.value;
    if (v != null) out[command] = v;
  }
  return out;
};

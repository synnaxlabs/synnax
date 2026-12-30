// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, lineplot, query } from "@synnaxlabs/client";
import { array, primitive, record, unique, unit } from "@synnaxlabs/x";

import { Channel } from "@/channel";
import {
  type AxisParams,
  createSelector,
  type KeyParams,
  useAxes,
  useAxis,
  useAxisRuleKeys,
  useDispatch,
} from "@/lineplot/queries";
import { Scope } from "@/lineplot/scope";
import { Synnax } from "@/synnax";
import type { Unit } from "@/unit";

/** The units that an axis and its lines draw in. */
export interface AxisUnits {
  /** The unit of the axis, its limits, and its rules. Empty when nobody knows it. */
  units: string;
  /** The units of the lines that cannot draw in it. One is empty for no unit. */
  others: string[];
}

/** @returns the text that an axis shows after its unit, for the units of its lines. */
export const otherUnitsText = ({ others }: Pick<AxisUnits, "others">): string =>
  others.map((u) => `, ${u === "" ? "no unit" : u}`).join("");

/**
 * @param recorded - the unit of the channel of a line.
 * @param units - the unit of the axis.
 * @returns the unit that the line draws in: that of the axis when its channel converts
 * to it, else that of its channel.
 */
export const lineUnits = (recorded: string, units: string): string =>
  recorded === "" ? "" : unit.show(recorded, units).unit;

/** @returns the unit that the line of a channel draws in, on an axis in units. */
export const useLineUnits = (
  channel: channel.Key | undefined,
  units: string,
): string => {
  const { data: recorded = "" } = Channel.useResultUnit(
    channel == null || primitive.isZero(channel) ? null : { key: channel },
  );
  return lineUnits(recorded, units);
};

// channelsOf returns the channels that draw on an axis, in order. A time axis has none.
const channelsOf = (
  { axes, channels }: lineplot.LinePlot,
  axisKey: lineplot.AxisKey,
): channel.Key[] => {
  if (axisKey !== "x1") return channels[axisKey];
  if (axes.x1.kind.type === "time" || channels.x1 == null) return [];
  return [channels.x1];
};

const useAxisChannels = createSelector<channel.Key[], AxisParams>(
  (plot, { axisKey }) => channelsOf(plot, axisKey),
  array.equal,
);

const useUnitOf = (channels: channel.Key[]): ((key: channel.Key) => string[]) => {
  const { data = [] } = Channel.useResultMultiple(
    channels.length === 0 ? null : { where: { key: { in: channels } } },
  );
  return (key) => {
    const ch = data.find((c) => c.key === key);
    if (ch == null) return [];
    return [unit.measures(ch.dataType) ? ch.unit : ""];
  };
};

// useRecordedUnits returns the unit of each channel of an axis, in order. It leaves out
// a channel that has not loaded.
const useRecordedUnits = (params: AxisParams): string[] => {
  const channels = useAxisChannels(params);
  return channels.flatMap(useUnitOf(channels));
};

// firstOf returns the unit that an axis takes when nobody picked one: that of its first
// channel that has one.
const firstOf = (recorded: string[]): string => recorded.find((u) => u !== "") ?? "";

const useChannelsByAxis = createSelector<
  [lineplot.AxisKey, channel.Key[]][],
  KeyParams
>(
  (plot) => lineplot.AXIS_KEYS.map((key) => [key, channelsOf(plot, key)]),
  (a, b) => a.every(([, channels], i) => array.equal(channels, b[i][1])),
);

const useAxesUnitsBase = (params: KeyParams): Record<lineplot.AxisKey, string> => {
  const axes = useAxes(params);
  const channels = useChannelsByAxis(params);
  const unitOf = useUnitOf(unique.unique(channels.flatMap(([, keys]) => keys)));
  return record.map(axes, ({ units }, key) => {
    if (units !== "") return units;
    const keys = channels.find(([axis]) => axis === key)?.[1] ?? [];
    return firstOf(keys.flatMap(unitOf));
  });
};

/** @returns the unit that each axis of the plot draws in. Empty for no unit. */
export const useAxesUnits = Scope.bindHook(useAxesUnitsBase);

// axisUnitsOf returns the units of an axis from the one that a person picked and those
// of its channels.
const axisUnitsOf = (picked: string, recorded: string[]): AxisUnits => {
  const units = picked === "" ? firstOf(recorded) : picked;
  if (units === "") return { units, others: [] };
  const drawn = new Set(recorded.map((u) => lineUnits(u, units)));
  drawn.delete(units);
  return { units, others: Array.from(drawn) };
};

const useAxisUnitsBase = (params: AxisParams): AxisUnits => {
  const { units } = useAxis(params);
  return axisUnitsOf(units, useRecordedUnits(params));
};

/** @returns the units that an axis and its lines draw in. */
export const useAxisUnits = Scope.bindHook(useAxisUnitsBase);

/**
 * @returns the edits that give the axis the unit that it draws in, for an edit that
 * writes a number in it. The number then means the same after the first channel of the
 * axis goes away.
 */
export const pinAxisUnits = (
  key: lineplot.AxisKey,
  units: string,
): lineplot.Action[] => (units === "" ? [] : [lineplot.setAxisUnits({ key, units })]);

/**
 * @param from - the unit that the axis draws in.
 * @param to - the unit that it draws in after the edit.
 * @param picked - the unit to store. Empty stores Auto.
 * @returns the edits that change the unit of an axis, with its limits and its rules at
 * the same place on the plot.
 */
export const changeAxisUnits = (
  { axes, rules }: Pick<lineplot.LinePlot, "axes" | "rules">,
  key: lineplot.AxisKey,
  { from, to, picked }: { from: string; to: string; picked: string },
): lineplot.Action[] => {
  const actions: lineplot.Action[] = [lineplot.setAxisUnits({ key, units: picked })];
  const conversion = unit.Conversion.between(from, to);
  if (conversion == null) return actions;
  const { bounds, manualBounds } = axes[key];
  if (bounds != null)
    actions.push(
      lineplot.setAxisBounds({
        key,
        bounds: {
          lower: conversion.setting(bounds.lower),
          upper: conversion.setting(bounds.upper),
        },
        manualBounds,
      }),
    );
  rules.forEach(({ key: rule, axis, position }) => {
    if (axis !== key) return;
    const next = conversion.setting(position);
    actions.push(lineplot.setRulePosition({ key: rule, position: next }));
  });
  return actions;
};

/** The props of a `Unit.Select` that sets the unit of an axis. */
export type AxisUnitsSelectProps = Pick<
  Unit.SelectProps,
  "value" | "auto" | "sources" | "onChange"
>;

const useAxisUnitsSelectBase = (params: AxisParams): AxisUnitsSelectProps => {
  const { key, axisKey } = params;
  const client = Synnax.use();
  const { dispatch } = useDispatch();
  const { units: picked, manualBounds } = useAxis(params);
  const recorded = useRecordedUnits(params);
  const { units, others } = axisUnitsOf(picked, recorded);
  const auto = firstOf(recorded);
  const ruleKeys = useAxisRuleKeys(params);
  // An axis with a limit or a rule keeps its unit, so its numbers mean the same after
  // its first channel goes away.
  const fixed = manualBounds.lower || manualBounds.upper || ruleKeys.length > 0;
  return {
    value: fixed ? units : picked,
    auto: fixed ? undefined : auto,
    sources: [units, ...others],
    onChange: (next) => {
      const plot = client?.linePlots.watch(key).getCached();
      if (!query.isLive(plot)) return;
      const to = next === "" ? auto : next;
      const actions = changeAxisUnits(plot, axisKey, { from: units, to, picked: next });
      dispatch({ key, actions });
    },
  };
};

/** @returns the props of a `Unit.Select` that sets the unit of an axis. */
export const useAxisUnitsSelect = Scope.bindHook(useAxisUnitsSelectBase);

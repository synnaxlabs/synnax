// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, lineplot } from "@synnaxlabs/client";
import { primitive, unit } from "@synnaxlabs/x";

import { Channel } from "@/channel";

const NO_UNIT = "no unit";

/** The units that an axis and its lines draw in. */
export interface AxisUnits {
  /** The unit of the axis, its limits, and its rules. Empty when nobody knows it. */
  units: string;
  /** What the axis shows for the lines that cannot draw in its unit. */
  others: string[];
}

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

/**
 * @param channels - the channels of the axis, in order.
 * @param picked - the unit that a person picked for the axis. Empty takes that of the
 * first channel that has one.
 */
export const useAxisUnits = (channels: channel.Key[], picked: string): AxisUnits => {
  const { data = [] } = Channel.useResultMultiple(
    channels.length === 0 ? null : { where: { key: { in: channels } } },
  );
  const recorded = channels.flatMap((key) => {
    const ch = data.find((c) => c.key === key);
    if (ch == null) return [];
    return unit.measures(ch.dataType) ? ch.unit : "";
  });
  const units = picked === "" ? (recorded.find((u) => u !== "") ?? "") : picked;
  if (units === "") return { units, others: [] };
  const drawn = new Set(recorded.map((u) => lineUnits(u, units)));
  drawn.delete(units);
  return { units, others: Array.from(drawn, (u) => (u === "" ? NO_UNIT : u)) };
};

/**
 * @returns the edits that give the axis the unit that it draws in, for an edit that
 * writes a number in it. The number then means the same after the first channel of the
 * axis goes away.
 */
export const pinAxisUnits = (
  key: lineplot.AxisKey,
  units: string,
): lineplot.Action[] => (units === "" ? [] : [lineplot.setAxisUnits({ key, units })]);

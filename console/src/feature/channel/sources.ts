// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, group, type resource } from "@synnaxlabs/client";
import { record } from "@synnaxlabs/x";

import type { UsedBy } from "@/platform/used-by";

/** A record that feeds a channel, or that a channel drives, with its places. */
export interface Source {
  id: resource.ID;
  points: channel.Point[];
}

export interface Split {
  /** The records that write the channel, such as a task that reads a sensor. */
  sources: Source[];
  /** The tasks that write the values of the channel to a device. */
  outputs: Source[];
  /** Every other use. */
  rest: UsedBy.Use[];
}

const toSource = ({ id, points }: channel.Use): Source => ({ id, points });

const WRITERS: ReadonlySet<resource.Type> = new Set(["task", "calculation"]);

/** The records of devices, which keep the channel of each port. */
const DEVICES: ReadonlySet<resource.Type> = new Set([
  // No group holds these two, so they have no member rule.
  "can_bus",
  "ethercat_slave",
  ...record
    .keys(group.MEMBER_RULES)
    .filter((type) => group.MEMBER_RULES[type].scope === "device"),
]);

/**
 * Splits the uses of a channel into what feeds it, what it drives, and the rest. The
 * record of a device keeps the channel of each port after its task moves or is gone.
 * Such a device is a source only while no task names a place of the channel, and else a
 * use with no direction, since it writes nothing. An automation is the source of a
 * channel that nothing else writes and that drives no output.
 */
export const split = (uses: readonly channel.Use[]): Split => {
  const tasks = uses.filter(({ id }) => id.type === "task");
  const points = tasks.flatMap(({ points }) => points);
  const named = new Set(points.map(({ device }) => device?.key));
  const devices = uses.filter(({ id }) => DEVICES.has(id.type));
  const kept = devices.filter(({ id }) => !named.has(id.key));
  const outputs = tasks.filter(
    ({ direction, points }) => direction === "read" && points.length > 0,
  );
  const sources = uses.filter(
    ({ id, direction }) => direction === "write" && WRITERS.has(id.type),
  );
  const written = points.length === 0 ? [...sources, ...kept] : sources;
  const automations =
    written.length === 0 && outputs.length === 0
      ? uses.filter(({ id, direction }) => direction === "write" && id.type === "arc")
      : [];
  const shown = new Set([...written, ...outputs, ...automations, ...devices]);
  return {
    sources: [...written, ...automations].map(toSource),
    outputs: outputs.map(toSource),
    rest: [
      ...uses.filter((use) => !shown.has(use)),
      ...(points.length === 0 ? [] : kept.map(({ id }) => ({ id }))),
    ],
  };
};

/** Where a channel sits: the record that feeds or takes it, and its place on a device. */
export interface Place extends Omit<channel.Point, "device"> {
  /** The record that writes the channel, or else the task that sends it to a device. */
  source?: resource.ID;
  device?: resource.ID;
}

/**
 * @returns the first place of a channel in the order of {@link split}, or undefined when
 * no known record feeds it or takes it.
 */
export const placeOf = (uses: readonly channel.Use[]): Place | undefined => {
  const { sources, outputs } = split(uses);
  const [first] = [...sources, ...outputs];
  if (first == null) return undefined;
  const { id, points } = first;
  const point = points.find(({ device }) => device != null) ?? points.at(0);
  const { address = "", disabled = false } = point ?? {};
  if (DEVICES.has(id.type)) return { device: id, address, disabled };
  return { source: id, device: point?.device, address, disabled };
};

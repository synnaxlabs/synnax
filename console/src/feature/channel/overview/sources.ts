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
  rest: channel.Use[];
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
 * record of a device keeps the channel of each port after its task is gone, so a device
 * counts as a source only while no task names it. An automation is the source of a
 * channel that nothing else writes and that drives no output.
 */
export const split = (uses: readonly channel.Use[]): Split => {
  const tasks = uses.filter(({ id }) => id.type === "task");
  const devices = uses.filter(({ id }) => DEVICES.has(id.type));
  const outputs = tasks.filter(
    ({ direction, points }) => direction === "read" && points.length > 0,
  );
  const sources = uses.filter(
    ({ id, direction }) => direction === "write" && WRITERS.has(id.type),
  );
  const stored = tasks.some(({ points }) => points.length > 0) ? [] : devices;
  const written = [...sources, ...stored];
  const automations =
    written.length === 0 && outputs.length === 0
      ? uses.filter(({ id, direction }) => direction === "write" && id.type === "arc")
      : [];
  const shown = new Set([...written, ...outputs, ...automations, ...devices]);
  return {
    sources: [...written, ...automations].map(toSource),
    outputs: outputs.map(toSource),
    rest: uses.filter((use) => !shown.has(use)),
  };
};

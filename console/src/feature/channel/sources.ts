// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, resource } from "@synnaxlabs/client";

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

/**
 * Splits the uses of a channel into what feeds it, what it drives, and the rest. An
 * automation is the source of a channel that nothing else writes and that drives no
 * output.
 */
export const split = (uses: readonly channel.Use[]): Split => {
  const outputs = uses.filter(
    ({ id, direction, points }) =>
      id.type === "task" && direction === "read" && points.length > 0,
  );
  const written = uses.filter(
    ({ id, direction }) => direction === "write" && WRITERS.has(id.type),
  );
  const automations =
    written.length === 0 && outputs.length === 0
      ? uses.filter(({ id, direction }) => direction === "write" && id.type === "arc")
      : [];
  const shown = new Set([...written, ...outputs, ...automations]);
  return {
    sources: [...written, ...automations].map(toSource),
    outputs: outputs.map(toSource),
    rest: uses.filter((use) => !shown.has(use)),
  };
};

/** The record that feeds or takes a channel, and the place of it on a device. */
export interface Place extends Omit<channel.Point, "device"> {
  /** What writes the channel, or else the task that sends it to a device. */
  source?: resource.ID;
  device?: resource.ID;
}

/**
 * @returns the place that each known record gives a channel, in the order of
 * {@link split}. Empty when no known record feeds it or takes it.
 */
export const placesOf = (uses: readonly channel.Use[]): Place[] => {
  const { sources, outputs } = split(uses);
  return [...sources, ...outputs].map(({ id, points }) => {
    const point = points.find(({ device }) => device != null) ?? points.at(0);
    const { address = "", disabled = false } = point ?? {};
    return { source: id, device: point?.device, address, disabled };
  });
};

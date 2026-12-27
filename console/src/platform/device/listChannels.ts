// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, resource } from "@synnaxlabs/client";
import { compare, unique } from "@synnaxlabs/x";

import { Tree } from "@/platform/tree";

/** Selects the channels that tasks use on the device, each with its uses. */
export const channelsOn = (device: resource.ID) => ({
  where: { devices: [device] },
  includeUses: true,
});

// Every task counts, since several can use one channel. What the device remembers does
// not: a port keeps its channel there after the task moves.
/** Returns the points on the device where tasks use a channel. */
export const pointsOn = (
  device: resource.ID,
  uses: readonly channel.Use[],
): channel.Point[] =>
  uses
    .filter(({ id }) => id.type === "task")
    .flatMap(({ points }) => points)
    .filter((p) => p.device != null && resource.idsEqual(p.device, device));

const placeOn = (device: resource.ID, uses: readonly channel.Use[]): Tree.Place => {
  const points = pointsOn(device, uses);
  const addresses = points.map(({ address }) => address).filter((a) => a !== "");
  return {
    addresses: unique.unique(addresses).toSorted(compare.natural),
    disabled: points.length > 0 && points.every(({ disabled }) => disabled),
  };
};

/** Lists the channels that tasks use on a device, each at its place there. */
export const listChannels: Tree.Children = ({ client, id }) => [
  Tree.createSource(
    client.channels,
    channelsOn(id),
    (ch) =>
      Tree.placeIn(
        id,
        Tree.toResource("channel")(ch.payload),
        placeOn(id, ch.uses ?? []),
      ),
    { paged: false },
  ),
];

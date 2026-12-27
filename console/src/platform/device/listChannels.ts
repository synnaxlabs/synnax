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

import { Channel } from "@/platform/channel";
import { Tree } from "@/platform/tree";

// Every task counts, since several can use one channel. What the device remembers does
// not: a port keeps its channel there after the task moves.
const placeOn = (device: resource.ID, uses: readonly channel.Use[]): Tree.Place => {
  const points = uses
    .filter(({ id }) => id.type === "task")
    .flatMap(({ points }) => points)
    .filter((p) => p.device != null && resource.idsEqual(p.device, device));
  const addresses = points.map(({ address }) => address).filter((a) => a !== "");
  return {
    addresses: unique.unique(addresses).toSorted(compare.natural),
    disabled: points.length > 0 && points.every(({ disabled }) => disabled),
    wide: false,
  };
};

const LONGEST_ANALOG_PORT = "AIN127".length;

// The count that stands for several ports fits the narrow column.
const isWide = ({ place }: Tree.Resource): boolean =>
  place?.addresses.length === 1 &&
  place.addresses[0].length > LONGEST_ANALOG_PORT &&
  !Channel.isLongAddress(place.addresses[0]);

// One wide port widens the column of the whole device, so that the names line up.
const lineUp = (resources: Tree.Resource[]): Tree.Resource[] => {
  if (!resources.some(isWide)) return resources;
  return resources.map((res) =>
    res.place == null ? res : { ...res, place: { ...res.place, wide: true } },
  );
};

/** Lists the channels that tasks use on a device, each at its place there. */
export const listChannels: Tree.Children = ({ client, id }) => [
  Tree.createSource(
    client.channels,
    { where: { devices: [id] }, includeUses: true },
    (ch) =>
      Tree.placeIn(
        id,
        Tree.toResource("channel")(ch.payload),
        placeOn(id, ch.uses ?? []),
      ),
    { paged: false, arrange: lineUp },
  ),
];

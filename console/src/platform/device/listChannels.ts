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

// Every task counts, since several can use one channel.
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

/**
 * Returns a function that lines up the names on a device: one wide port widens the
 * column of them all. A resource keeps its wide copy, so only a changed line renders.
 */
const createLineUp = (): ((resources: Tree.Resource[]) => Tree.Resource[]) => {
  const copies = new WeakMap<Tree.Resource, Tree.Resource>();
  const widen = (res: Tree.Resource): Tree.Resource => {
    if (res.place == null) return res;
    const copy = copies.get(res) ?? { ...res, place: { ...res.place, wide: true } };
    copies.set(res, copy);
    return copy;
  };
  return (resources) => (resources.some(isWide) ? resources.map(widen) : resources);
};

/** Returns the channel as it shows under a device, at its place there. */
export const placeChannel = (
  device: resource.ID,
  { payload, uses = [] }: channel.Channel,
): Tree.Resource =>
  Tree.placeIn(device, Tree.toResource("channel")(payload), placeOn(device, uses));

/** Lists the channels that tasks use on a device, each at its place there. */
export const listChannels: Tree.Children = ({ client, id }) => [
  Tree.createSource(
    client.channels,
    { where: { devices: [id] }, includeUses: true },
    (ch) => placeChannel(id, ch),
    { paged: false, arrange: createLineUp() },
  ),
];

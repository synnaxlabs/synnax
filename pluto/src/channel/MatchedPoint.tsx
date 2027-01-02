// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, resource } from "@synnaxlabs/client";
import { Text } from "@synnaxlabs/lyra/text";
import { search } from "@synnaxlabs/x";
import type { PropsWithChildren, ReactNode } from "react";

import { Aside, type AsideProps } from "@/channel/Aside";
import { useResult } from "@/channel/queries";
import { Resource } from "@/resource";

interface Point {
  device: string;
  address: string;
}

const countMatched = ({ device, address }: Point, term: string): number =>
  search
    .words(`${device} ${address}`, term, { typos: false })
    .filter(({ matched }) => matched > 0).length;

// The Core also takes the other names of a port, so a point can match in part.
const findClosest = (points: Point[], term: string): Point | undefined => {
  let closest: Point | undefined;
  let most = 0;
  for (const point of points) {
    const count = countMatched(point, term);
    if (count <= most) continue;
    closest = point;
    most = count;
  }
  return closest;
};

const ReadPoint = ({
  channel: ch,
  term,
  children,
  ...rest
}: MatchedPointProps & { term: string }): ReactNode => {
  const { data } = useResult({ key: ch.key, includeUses: true });
  const points = (data?.uses ?? []).flatMap((use) => use.points);
  const ids = points.flatMap(({ device }) => device ?? []);
  const { data: devices } = Resource.useResultMultiple(
    ids.length === 0 ? null : { ids },
  );
  const named = points.flatMap(({ device: id, address }) => {
    const device =
      id == null ? undefined : devices?.find((d) => resource.idsEqual(d.id, id));
    return device == null ? [] : [{ device: device.name, address }];
  });
  const closest = findClosest(named, term);
  if (closest == null) return children;
  // The device gives up its room first, so a cut label still names the port.
  return (
    <Aside gap="tiny" {...rest}>
      <Text.Text el="span" color="inherit" overflow="fade" highlight={term}>
        {closest.device}
      </Text.Text>{" "}
      <Text.Text
        el="span"
        color="inherit"
        overflow="nowrap"
        shrink={0}
        highlight={term}
      >
        {closest.address}
      </Text.Text>
    </Aside>
  );
};

export interface MatchedPointProps
  extends PropsWithChildren, Pick<AsideProps, "className" | "color"> {
  channel: channel.Channel;
  /** The search term that found the channel. */
  term?: string;
}

/**
 * Shows the device and the address that a search by point found a channel by, such as
 * "DAQ left AIN2", to follow its name. Shows its children, such as the folder of the
 * channel, when the term is empty or matches the name and the description.
 */
export const MatchedPoint = ({ term = "", ...rest }: MatchedPointProps): ReactNode => {
  const { name, description } = rest.channel;
  if (search.matches(`${name} ${description}`, term)) return rest.children;
  return <ReadPoint term={term} {...rest} />;
};

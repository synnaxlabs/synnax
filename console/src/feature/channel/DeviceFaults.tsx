// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, type group, resource, type status } from "@synnaxlabs/client";
import { context } from "@synnaxlabs/lyra/context";
import { Channel, Group, Status, Synnax } from "@synnaxlabs/pluto";
import { unique } from "@synnaxlabs/x";
import { type PropsWithChildren, type ReactElement, useState } from "react";

import { placesOf } from "@/feature/channel/sources";

const PROBLEMS: status.RetrieveMultipleParams = {
  where: { variant: { in: ["warning", "error"] } },
};

interface Faults {
  /** The problem of each device that has one, by resource ID. */
  devices: ReadonlyMap<string, status.Status>;
  /** The problems of the devices that feed the channels in each folder. */
  folders: ReadonlyMap<group.Key, status.Status[]>;
}

const NO_FAULTS: Faults = { devices: new Map(), folders: new Map() };

const [Context, useFaults] = context.create<Faults>({
  defaultValue: NO_FAULTS,
  displayName: "Channel.DeviceFaults",
});

/** Returns the keys of a folder and of every folder above it, nearest first. */
const pathTo = (
  key: group.Key,
  folders: ReadonlyMap<group.Key, group.Group>,
): group.Key[] => {
  const path: group.Key[] = [];
  let next = folders.get(key);
  while (next != null && !path.includes(next.key)) {
    path.push(next.key);
    next = next.parent?.type === "group" ? folders.get(next.parent.key) : undefined;
  }
  return path;
};

const findFaults = (
  problems: status.Status[],
  channels: channel.Channel[],
  groups: group.Group[],
): Faults => {
  const devices = new Map(
    problems.flatMap((s) =>
      s.owner == null ? [] : [[resource.idToString(s.owner), s] as const],
    ),
  );
  const byKey = new Map(groups.map((g) => [g.key, g]));
  const folders = new Map<group.Key, status.Status[]>();
  channels.forEach(({ group, uses = [] }) => {
    if (group == null) return;
    const faults = placesOf(uses).flatMap(({ device }) =>
      device == null ? [] : (devices.get(resource.idToString(device)) ?? []),
    );
    pathTo(group, byKey).forEach((key) =>
      folders.set(key, unique.unique([...(folders.get(key) ?? []), ...faults])),
    );
  });
  return { devices, folders };
};

/**
 * @returns the last answer to a query that changes, until the next one comes, so a
 * second problem does not clear the first for a moment.
 */
const useLastAnswer = <T,>(data: T[] | undefined): T[] => {
  const [last, setLast] = useState<T[]>([]);
  if (data == null || data === last) return last;
  setLast(data);
  return data;
};

/**
 * Finds the devices with a problem, and the folders that hold a channel of one, for
 * the lines of a channel tree. With no problem it asks for no channel and no folder.
 */
export const DeviceFaults = ({ children }: PropsWithChildren): ReactElement => {
  const unreachable = Synnax.useUnreachable();
  const { data: problems = [] } = Status.useResultList(PROBLEMS);
  // Any resource can own a status. One that is no device matches no channel.
  const owners = problems
    .flatMap(({ owner }) => owner ?? [])
    .sort((a, b) => resource.idToString(a).localeCompare(resource.idToString(b)));
  const { data: fed } = Channel.useResultList(
    owners.length === 0 ? null : { where: { devices: owners }, includeUses: true },
  );
  const channels = useLastAnswer(fed);
  const keys = unique.unique(channels.flatMap(({ group }) => group ?? [])).sort();
  const { data: above } = Group.useResultAncestors(keys.length === 0 ? null : { keys });
  const groups = useLastAnswer(above);
  // The last status of a device says nothing while the Core is out of reach.
  const faults = unreachable ? NO_FAULTS : findFaults(problems, channels, groups);
  return <Context value={faults}>{children}</Context>;
};

/** @returns the problem of a device, if it has one. */
export const useDeviceFault = (id?: resource.ID): status.Status | undefined => {
  const { devices } = useFaults();
  return id == null ? undefined : devices.get(resource.idToString(id));
};

const NO_STATUSES: status.Status[] = [];

/** @returns the problems of the devices that feed the channels in a folder. */
export const useFolderFaults = (key: group.Key): status.Status[] =>
  useFaults().folders.get(key) ?? NO_STATUSES;

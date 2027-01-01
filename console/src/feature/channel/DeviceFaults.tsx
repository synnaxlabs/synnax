// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, type group, resource, type status } from "@synnaxlabs/client";
import { Store } from "@synnaxlabs/lyra/store";
import { Channel, Group, Status, Synnax } from "@synnaxlabs/pluto";
import { map, unique } from "@synnaxlabs/x";
import type { PropsWithChildren, ReactElement } from "react";

import { placesOf } from "@/feature/channel/sources";
import { useHeld } from "@/feature/channel/useHeld";

const PROBLEMS: status.RetrieveMultipleParams = {
  where: { variant: { in: ["warning", "error"] } },
};

const isSame = (a: status.Status, b: status.Status): boolean =>
  a.variant === b.variant && a.name === b.name && a.message === b.message;

// By key, so a change to one problem renders only the lines and the folders it is on.
const { Context: DevicesContext, useEntry: useDeviceEntry } =
  Store.createEntries<status.Status>("Channel.DeviceFaults", isSame);

const { Context: FoldersContext, useEntry: useFolderEntry } = Store.createEntries<
  status.Status[],
  group.Key
>(
  "Channel.FolderFaults",
  (a, b) => a.length === b.length && a.every((s, i) => isSame(s, b[i])),
);

interface Faults {
  /** The problem of each device that has one, by resource ID. */
  devices: ReadonlyMap<string, status.Status>;
  /** The problems of the devices that feed the channels in each folder. */
  folders: ReadonlyMap<group.Key, status.Status[]>;
}

const NO_FAULTS: Faults = { devices: new Map(), folders: new Map() };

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
  const folders = new Map<group.Key, Set<status.Status>>();
  channels.forEach(({ group, uses = [] }) => {
    if (group == null) return;
    const faults = placesOf(uses).flatMap(({ device }) =>
      device == null ? [] : (devices.get(resource.idToString(device)) ?? []),
    );
    if (faults.length === 0) return;
    pathTo(group, byKey).forEach((key) => {
      const held = map.getOrInsert(folders, key, () => new Set());
      faults.forEach((fault) => held.add(fault));
    });
  });
  return {
    devices,
    folders: new Map([...folders].map(([key, faults]) => [key, [...faults]])),
  };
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
  const channels = useHeld(fed) ?? [];
  const keys = unique.unique(channels.flatMap(({ group }) => group ?? [])).sort();
  const { data: above } = Group.useResultAncestors(keys.length === 0 ? null : { keys });
  const groups = useHeld(above) ?? [];
  // The last status of a device says nothing while the Core is out of reach.
  const { devices, folders } = unreachable
    ? NO_FAULTS
    : findFaults(problems, channels, groups);
  return (
    <DevicesContext value={devices}>
      <FoldersContext value={folders}>{children}</FoldersContext>
    </DevicesContext>
  );
};

/** @returns the problem of a device, if it has one. */
export const useDeviceFault = (id?: resource.ID): status.Status | undefined =>
  useDeviceEntry(id == null ? "" : resource.idToString(id));

const NO_STATUSES: status.Status[] = [];

/** @returns the problems of the devices that feed the channels in a folder. */
export const useFolderFaults = (key: group.Key): status.Status[] =>
  useFolderEntry(key) ?? NO_STATUSES;

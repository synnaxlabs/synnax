// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, group, project, resource, type view } from "@synnaxlabs/client";
import { compare, search } from "@synnaxlabs/x";

import { placeOf } from "@/feature/channel/sources";

/** A channel in the list, with the records that its group and its chips name. */
export interface Line {
  key: channel.Key;
  channel: channel.Channel;
  /** The names of the folders that hold the channel, joined by dots. */
  folder?: string;
  /** The name of the project that holds the channel. Absent when global. */
  project?: string;
  /** The record that feeds the channel, or that takes its values. */
  source?: resource.Resource;
  device?: resource.Resource;
  /** The place on the device, such as a port. Empty when no task names one. */
  address: string;
  /** Whether the task skips the place. */
  disabled: boolean;
}

/** The heading of a group of channels. Its key is text, and the key of a line is not. */
export interface Heading {
  key: string;
  name: string;
  /** The project of the folder, when a folder of another project has the same name. */
  project?: string;
  /** The folder, device, or task of the group. A group of the rest has none. */
  id?: resource.ID;
  count: number;
  open: boolean;
}

export type Entry = Line | Heading;

export type EntryKey = Entry["key"];

export const isHeadingKey = (key: EntryKey): key is string => typeof key === "string";

/** The records that lines name, by the text of their ID. */
export type Records = ReadonlyMap<string, resource.Resource>;

/** @returns the IDs of the records that the groups and chips of the channels name. */
export const recordIDs = (channels: readonly channel.Channel[]): resource.ID[] => {
  const ids = new Map<string, resource.ID>();
  channels.forEach(({ uses = [], project: key }) => {
    const place = placeOf(uses);
    const holder = key == null ? undefined : project.resourceID(key);
    [place?.source, place?.device, holder].forEach((id) => {
      if (id != null) ids.set(resource.idToString(id), id);
    });
  });
  return [...ids.values()];
};

const folderOf = ({ group, path, name }: channel.Channel): string | undefined =>
  // A path ends with the name of the channel, which can hold dots.
  group == null || path == null ? undefined : path.slice(0, -name.length - 1);

export const toLines = (
  channels: readonly channel.Channel[],
  records: Records,
): Line[] => {
  const find = (id?: resource.ID) =>
    id == null ? undefined : records.get(resource.idToString(id));
  return channels.map((ch) => {
    const { source, device, address, disabled } = placeOf(ch.uses ?? []) ?? {
      address: "",
      disabled: false,
    };
    return {
      key: ch.key,
      channel: ch,
      folder: folderOf(ch),
      project:
        ch.project == null ? undefined : find(project.resourceID(ch.project))?.name,
      source: find(source),
      device: find(device),
      address,
      disabled,
    };
  });
};

const textOf = ({ channel: { name }, folder, source, device, address }: Line): string =>
  [folder, name, device?.name, address, source?.name].filter(Boolean).join(" ");

// Ports differ by one character, so a line with a typo shows only when no line matches
// the term as typed.
const filter = (lines: readonly Line[], term: string): readonly Line[] => {
  if (term === "") return lines;
  const typed = lines.filter((line) =>
    search.matches(textOf(line), term, { typos: false }),
  );
  if (typed.length > 0) return typed;
  return lines.filter((line) => search.matches(textOf(line), term));
};

interface Group extends Pick<Heading, "key" | "name" | "id" | "project"> {
  /** A lower rank shows first. The groups of one rank show in order of name. */
  rank: number;
}

const ofRecord = ({ id, name }: Pick<resource.Resource, "id" | "name">): Group => ({
  key: resource.idToString(id),
  id,
  name,
  rank: 0,
});

const CALCULATED: Group = { key: "calculated", name: "Calculated", rank: 1 };

const ofRest = (key: string, name: string, rank: number = 2): Group => ({
  key,
  name,
  rank,
});

const UNKNOWN_FOLDER = ofRest("unknown-folder", "Unknown folder", 1);
const NO_FOLDER = ofRest("no-folder", "No folder");
const NO_DEVICE = ofRest("no-device", "No known device");
const NO_TASK = ofRest("no-task", "No known task");

const GROUPS: Record<Exclude<view.ChannelGrouping, "none">, (line: Line) => Group> = {
  folder: ({ channel: { group: key }, folder, project: holder }) => {
    if (key == null) return NO_FOLDER;
    if (folder == null) return UNKNOWN_FOLDER;
    return {
      ...ofRecord({ id: group.resourceID(key), name: folder }),
      project: holder,
    };
  },
  device: ({ device, channel: { calculated } }) => {
    if (device != null) return ofRecord(device);
    return calculated ? CALCULATED : NO_DEVICE;
  },
  task: ({ source, channel: { calculated } }) => {
    if (source?.id.type === "task") return ofRecord(source);
    return calculated ? CALCULATED : NO_TASK;
  },
};

const GROUP_ORDER = compare.chain<Group>(
  compare.by(({ rank }) => rank, compare.numbers),
  compare.by(({ name }) => name, compare.natural),
  compare.by(({ project: holder = "" }) => holder, compare.natural),
  compare.by(({ key }) => key),
);

const ADDRESS_ORDER = compare.by<Line, string>(
  ({ address }) => address,
  compare.natural,
);

export interface ArrangeParams {
  grouping: view.ChannelGrouping;
  /** Every word must match the path of a channel, its device, its place, or its task. */
  term: string;
  /** The keys of the groups that the user closed. A search shows them open. */
  closed: ReadonlySet<string>;
}

/**
 * Puts the lines that match the term under the headings of their groups. The lines of a
 * group keep their order, except that the lines of a device are in order of their
 * places.
 */
export const arrange = (
  lines: readonly Line[],
  { grouping, term, closed }: ArrangeParams,
): Entry[] => {
  const shown = filter(lines, term);
  if (grouping === "none") return [...shown];
  const groupOf = GROUPS[grouping];
  const groups = new Map<string, { group: Group; lines: Line[] }>();
  shown.forEach((line) => {
    const group = groupOf(line);
    const held = groups.get(group.key);
    if (held == null) groups.set(group.key, { group, lines: [line] });
    else held.lines.push(line);
  });
  const named = new Map<string, number>();
  groups.forEach(({ group: { name } }) => named.set(name, (named.get(name) ?? 0) + 1));
  return [...groups.values()]
    .sort((a, b) => GROUP_ORDER(a.group, b.group))
    .flatMap(({ group: { key, name, id, project: holder }, lines }) => {
      const open = term !== "" || !closed.has(key);
      const heading: Heading = { key, name, id, count: lines.length, open };
      if ((named.get(name) ?? 0) > 1) heading.project = holder;
      if (!open) return [heading];
      if (grouping === "device" && id != null) lines.sort(ADDRESS_ORDER);
      return [heading, ...lines];
    });
};

// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, group, project, resource, type view } from "@synnaxlabs/client";
import { compare, map, math, search, unique } from "@synnaxlabs/x";

import { placesOf } from "@/feature/channel/sources";
import type { Channel } from "@/platform/channel";
import { SavedData } from "@/platform/saved-data";

/** What a record does with a channel: the names that the chips of a line show. */
export interface Place {
  /** The record that feeds the channel, or that takes its values. */
  source?: resource.Resource;
  device?: resource.Resource;
  /** The place on the device, such as a port. Empty when no task names one. */
  address: string;
  /** Whether the task skips the place. */
  disabled: boolean;
}

/**
 * A channel in the list. A channel that several tasks or devices use has a line in the
 * group of each, so its lines differ in key.
 */
export interface Line {
  key: channel.Key | string;
  channel: channel.Channel;
  /** The handles of the folders that hold the channel, joined by dots. */
  folder?: string;
  /** The name of the project that holds the channel. Absent when global. */
  project?: string;
  /** The places of the channel that belong to the group of the line. */
  places: Place[];
  /**
   * The size of its saved data, in bytes. Absent until the line is measured, and for a
   * channel that is virtual or whose data the user cannot read.
   */
  size?: number;
}

/** The heading of a group of channels. */
export interface Heading {
  key: string;
  name: string;
  /** The project of the folder, when a folder of another project has the same name. */
  project?: string;
  /** The folder, device, or task of the group. A group of the rest has none. */
  id?: resource.ID;
  /** The lines of the group, those of a closed group included. */
  lines: Line[];
  /** The size of the saved data of its lines. Absent when no line has one. */
  size?: number;
  open: boolean;
}

export type Entry = Line | Heading;

export type EntryKey = Entry["key"];

const createCopyKey = (key: channel.Key, group: string): string => `${key}/${group}`;

/** @returns the key of the channel of a line, or null for the key of a heading. */
const channelKeyOf = (key: EntryKey): channel.Key | null => {
  // The key of a line starts with the key of its channel, and that of a heading with a
  // letter.
  const parsed = Number.parseInt(String(key), 10);
  return Number.isNaN(parsed) ? null : parsed;
};

export const isHeadingKey = (key: EntryKey): key is string => channelKeyOf(key) == null;

/** @returns the key of each channel that the entries hold, once. */
export const channelKeysOf = (keys: readonly EntryKey[]): channel.Key[] =>
  unique.unique(keys.flatMap((key) => channelKeyOf(key) ?? []));

/** The records that lines name, by the text of their ID. */
export type Records = ReadonlyMap<string, resource.Resource>;

/** @returns the IDs of the records that the groups and chips of the channels name. */
export const recordIDs = (channels: readonly channel.Channel[]): resource.ID[] => {
  const ids = new Map<string, resource.ID>();
  for (const { uses = [], project: key } of channels) {
    const holder = key == null ? undefined : project.resourceID(key);
    const named = placesOf(uses).flatMap(({ source, device }) => [source, device]);
    for (const id of [...named, holder])
      if (id != null) ids.set(resource.idToString(id), id);
  }
  return [...ids.values()];
};

const folderOf = ({ group, path, handle }: channel.Channel): string | undefined =>
  // A path ends with the handle of the channel.
  group == null || path == null ? undefined : path.slice(0, -handle.length - 1);

export const toLines = (
  channels: readonly channel.Channel[],
  records: Records,
): Line[] => {
  const find = (id?: resource.ID) =>
    id == null ? undefined : records.get(resource.idToString(id));
  return channels.map((ch) => ({
    key: ch.key,
    channel: ch,
    folder: folderOf(ch),
    project:
      ch.project == null ? undefined : find(project.resourceID(ch.project))?.name,
    places: placesOf(ch.uses ?? []).map(({ source, device, ...rest }) => ({
      ...rest,
      source: find(source),
      device: find(device),
    })),
  }));
};

const textOf = ({ channel: { name, handle }, folder, places }: Line): string =>
  [
    folder,
    name,
    handle,
    ...places.flatMap(({ device, address, source }) => [
      device?.name,
      address,
      source?.name,
    ]),
  ]
    .filter(Boolean)
    .join(" ");

// Ports differ by one character, so a line with a typo shows only when no line matches
// the term as typed.
const filter = (lines: readonly Line[], term: string): readonly Line[] => {
  if (search.isBlank(term)) return lines;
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
const NO_DEVICE = ofRest("no-device", "No known device");
const NO_TASK = ofRest("no-task", "No known task");

interface Member {
  group: Group;
  line: Line;
}

const toFolder = ({ channel: ch, folder, project: holder }: Line): Group => {
  if (ch.group == null)
    return {
      ...ofRest(`no-folder/${ch.project ?? "global"}`, "No folder"),
      project: holder,
    };
  if (folder == null) return UNKNOWN_FOLDER;
  return {
    ...ofRecord({ id: group.resourceID(ch.group), name: folder }),
    project: holder,
  };
};

/**
 * Puts a line in the group of each record that its places name, with only the places of
 * that record. A line whose places name none goes in a group of the rest.
 */
const byRecord = (
  line: Line,
  recordOf: (place: Place) => resource.Resource | undefined,
  rest: Group,
): Member[] => {
  const members = new Map<string, Member>();
  for (const place of line.places) {
    const record = recordOf(place);
    if (record == null) continue;
    const group = ofRecord(record);
    const held = members.get(group.key);
    if (held != null) {
      held.line.places.push(place);
      continue;
    }
    const key =
      members.size === 0 ? line.key : createCopyKey(line.channel.key, group.key);
    members.set(group.key, { group, line: { ...line, key, places: [place] } });
  }
  if (members.size > 0) return [...members.values()];
  return [{ group: line.channel.calculated ? CALCULATED : rest, line }];
};

const MEMBERS: Record<
  Exclude<view.ChannelGrouping, "none">,
  (line: Line) => Member[]
> = {
  folder: (line) => [{ group: toFolder(line), line }],
  device: (line) => byRecord(line, ({ device }) => device, NO_DEVICE),
  task: (line) =>
    byRecord(
      line,
      ({ source }) => (source?.id.type === "task" ? source : undefined),
      NO_TASK,
    ),
};

const GROUP_ORDER = compare.chain<Group>(
  compare.by(({ rank }) => rank, compare.numbers),
  compare.by(({ name }) => name, compare.natural),
  compare.by(({ project: holder = "" }) => holder, compare.natural),
  compare.by(({ key }) => key),
);

const ADDRESS_ORDER = compare.by<Line, string>(
  ({ places }) => places.at(0)?.address ?? "",
  compare.natural,
);

const LARGEST_FIRST = compare.by<Pick<Line, "size">, number>(
  ({ size = -1 }) => size,
  SavedData.compareSizes,
);

/** Gives each line the size of its channel, and puts the largest first. */
export const measure = (lines: readonly Line[], sizes: Channel.Sizes): Line[] =>
  lines
    .map((line) => {
      const { key, virtual } = line.channel;
      return { ...line, size: virtual ? undefined : sizes.get(key)?.valueOf() };
    })
    .sort(LARGEST_FIRST);

/** @returns the size of the lines together, or undefined when none has one. */
export const totalOf = (lines: readonly Line[]): number | undefined => {
  const sizes = lines.flatMap(({ size }) => size ?? []);
  return sizes.length === 0 ? undefined : math.sum(sizes);
};

export interface ArrangeParams {
  grouping: view.ChannelGrouping;
  /** The order of the groups. The lines are in this order already. */
  sort: view.ChannelSort;
  /** Every word must match the path, the device, the port, or the task of a channel. */
  term: string;
  /** The keys of the groups that the user closed. A search shows them open. */
  closed: ReadonlySet<string>;
}

/**
 * Puts the lines that match the term under the headings of their groups. The lines of a
 * group keep their order, except that the lines of a device in order of name are in
 * order of their places.
 */
export const arrange = (
  lines: readonly Line[],
  { grouping, sort, term, closed }: ArrangeParams,
): Entry[] => {
  const shown = filter(lines, term);
  const searching = !search.isBlank(term);
  if (grouping === "none") return [...shown];
  const membersOf = MEMBERS[grouping];
  const groups = new Map<string, { group: Group; lines: Line[] }>();
  for (const { group, line } of shown.flatMap(membersOf))
    map.getOrInsert(groups, group.key, () => ({ group, lines: [] })).lines.push(line);
  const named = new Map<string, number>();
  for (const {
    group: { name },
  } of groups.values())
    map.increment(named, name);
  const sorted = [...groups.values()]
    .sort((a, b) => GROUP_ORDER(a.group, b.group))
    .map((group) => ({ ...group, size: totalOf(group.lines) }));
  if (sort === "largest") sorted.sort(LARGEST_FIRST);
  return sorted.flatMap(({ group, lines, size }) => {
    const { key, name, id, project: holder } = group;
    const open = searching || !closed.has(key);
    if (grouping === "device" && id != null && sort === "name")
      lines.sort(ADDRESS_ORDER);
    const heading: Heading = { key, name, id, lines, size, open };
    if ((named.get(name) ?? 0) > 1) heading.project = holder;
    if (!open) return [heading];
    return [heading, ...lines];
  });
};

const NONE_CLOSED: ReadonlySet<string> = new Set();

/**
 * @returns the selected keys that lines still hold in the grouping. The key of a line
 * that left its group becomes that of the first line of its channel, which has the same
 * key in every grouping. The keys of a channel that left the lines go.
 */
export const settle = (
  selected: readonly EntryKey[],
  lines: readonly Line[],
  grouping: view.ChannelGrouping,
): EntryKey[] => {
  const entries = arrange(lines, {
    grouping,
    sort: "name",
    term: "",
    closed: NONE_CLOSED,
  });
  const held = new Set(entries.map(({ key }) => key));
  return unique.unique(
    selected.flatMap((key) => {
      if (held.has(key)) return key;
      const first = channelKeyOf(key);
      return first != null && held.has(first) ? first : [];
    }),
  );
};

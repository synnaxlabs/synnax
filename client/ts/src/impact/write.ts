// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { deep, destructor, type record, type state } from "@synnaxlabs/x";

import type { channel } from "@/channel";
import { group } from "@/group";
import type { Change, Entry } from "@/impact/types.gen";
import type { query } from "@/query";
import type { resource } from "@/resource";
import type { task } from "@/task";

/** The clients whose cached records an apply writes. */
export interface Cached {
  channels: channel.Client;
  groups: group.Client;
  tasks: task.Client;
}

/** Writes an apply to the cache and returns the rollbacks. */
export type Write = () => destructor.Destructor[];

/** Sets each cached record of keys to the result of next, or keeps it without one. */
const edit = <K extends record.Key, V extends state.State>(
  table: query.Table<K, V>,
  keys: K[],
  next: (value: V) => V | undefined,
): destructor.Destructor => {
  const rollbacks = table.batch(() =>
    keys.map((key) => table.set(key, (v) => (v == null ? undefined : next(v)))),
  );
  return () => table.batch(() => destructor.unwind(...rollbacks));
};

/**
 * Returns the write that sets each cached record of keys to the result of next. A
 * repeat writes only a record whose field, which fieldOf reads, holds its old value.
 */
const createFieldWrite = <K extends record.Key, V extends state.State>(
  table: query.Table<K, query.Keyed<K, V>>,
  keys: K[],
  fieldOf: (value: query.Keyed<K, V>) => unknown,
  next: (value: query.Keyed<K, V>) => query.Keyed<K, V>,
): Write => {
  const before = new Map(table.get(keys).map((v) => [v.key, fieldOf(v)]));
  return () => [
    edit(table, [...before.keys()], (v) =>
      deep.equal(fieldOf(v), before.get(v.key)) ? next(v) : undefined,
    ),
  ];
};

const groupKeyOf = (id?: resource.ID): group.Key | undefined =>
  id?.type === "group" ? id.key : undefined;

const keysOf = <K extends record.Key>(records: Array<record.Keyed<K>>): K[] =>
  records.map(({ key }) => key);

/**
 * Returns the parent that takes the members of folder, as the Core picks it: the parent
 * of the outermost folder in the chain of ungrouped ones above it. A chain that comes
 * back to a folder that it passed has no parent.
 */
const outerParent = (
  folder: group.Group,
  ungrouped: Map<group.Key, group.Group>,
): resource.ID | undefined => {
  const passed = new Set([folder.key]);
  let { parent } = folder;
  while (parent?.type === "group") {
    const outer = ungrouped.get(parent.key);
    if (outer == null) return parent;
    if (passed.has(outer.key)) return undefined;
    passed.add(outer.key);
    ({ parent } = outer);
  }
  return parent;
};

const drop = (
  { channels, tasks }: Cached,
  records: resource.ID[],
): destructor.Destructor[] => {
  const ofType = (type: resource.Type): string[] =>
    keysOf(records.filter((id) => id.type === type));
  return [
    channels.store.delete(ofType("channel").map(Number)),
    tasks.dropCached(ofType("task")),
  ];
};

const createChangeWrite = (cached: Cached, change: Change): Write => {
  const { channels, groups } = cached;
  const patchChannel = (ch: channel.Channel, fields: Partial<channel.Payload>) =>
    channels.sugar({ ...ch.payload, ...fields });
  switch (change.type) {
    case "delete":
      return () => drop(cached, change.records);
    case "delete_groups":
      return () => [groups.store.delete(change.groups)];
    case "ungroup_groups": {
      const folders = new Map(groups.store.get(change.groups).map((g) => [g.key, g]));
      const parents = new Map<group.Key | undefined, resource.ID | undefined>(
        [...folders.values()].map((g) => [g.key, outerParent(g, folders)]),
      );
      const moveChannel = (ch: channel.Channel) =>
        parents.has(ch.group)
          ? patchChannel(ch, { group: groupKeyOf(parents.get(ch.group)) })
          : undefined;
      const moveGroup = (g: group.Group) => {
        const folder = groupKeyOf(g.parent);
        return parents.has(folder) ? { ...g, parent: parents.get(folder) } : undefined;
      };
      return () => {
        const members = channels.store.get((ch) => parents.has(ch.group));
        const children = groups.store.get((g) => parents.has(groupKeyOf(g.parent)));
        return [
          edit(channels.store, keysOf(members), moveChannel),
          edit(groups.store, keysOf(children), moveGroup),
          groups.store.delete(change.groups),
        ];
      };
    }
    case "move_channels":
      return createFieldWrite(
        channels.store,
        change.channels,
        (ch) => ch.group,
        (ch) => patchChannel(ch, { group: change.group }),
      );
    case "rename_channel":
      return createFieldWrite(
        channels.store,
        [change.channel],
        (ch) => ch.name,
        (ch) => patchChannel(ch, { name: change.name }),
      );
    case "rename_group":
      return createFieldWrite(
        groups.store,
        [change.group],
        (g) => g.name,
        (g) => ({ ...g, name: change.name }),
      );
    case "move_groups": {
      const parent =
        change.parent == null ? undefined : group.resourceID(change.parent);
      return createFieldWrite(
        groups.store,
        change.groups,
        (g) => g.parent,
        (g) => ({ ...g, parent }),
      );
    }
  }
};

/**
 * Returns the write of change, and of each delete that picks ask for, to the cached
 * records. Call it before the Core gets the change, and again after the Core commits
 * it, since a read that the Core answers in between can put an old value back. The
 * second call edits only the records that hold their old value, so it keeps a later
 * change of another client. An ungroup moves only the members of cached folders, since
 * the parent of another is not known.
 */
export const createWrite = (
  cached: Cached,
  change: Change,
  picks: Array<Pick<Entry, "record" | "effect">>,
): Write => {
  const write = createChangeWrite(cached, change);
  const picked = picks
    .filter(({ effect }) => effect === "delete")
    .map(({ record }) => record);
  return () => [...write(), ...drop(cached, picked)];
};

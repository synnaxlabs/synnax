// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { deep, type record } from "@synnaxlabs/x";

import type { channel } from "@/channel";
import { group } from "@/group";
import type { Change, Entry, Plan } from "@/impact/types.gen";
import type { query } from "@/query";
import { resource } from "@/resource";
import type { task } from "@/task";

/** The clients whose cached records an apply writes. */
export interface Cached {
  channels: channel.Client;
  groups: group.Client;
  tasks: task.Client;
}

/**
 * Sets each record of before to the result of next, unless the table no longer holds
 * it or holds another value of field.
 */
const writeField = <K extends record.Key, V extends object>(
  table: query.Table<K, query.Keyed<K, V>>,
  before: Array<query.Keyed<K, V>>,
  field: keyof V,
  next: (value: query.Keyed<K, V>) => query.Keyed<K, V>,
): void =>
  table.batch(() =>
    before.forEach((old) =>
      table.set(old.key, (v) =>
        v != null && deep.equal(v[field], old[field]) ? next(v) : undefined,
      ),
    ),
  );

const groupKeyOf = (id?: resource.ID): group.Key | undefined =>
  id?.type === "group" ? id.key : undefined;

/**
 * Maps each cached folder of keys to the parent that takes its members: the first
 * group above it that the ungroup keeps, or undefined at the top. The Core makes the
 * same choice, and the change stream corrects one that an old cache gets wrong.
 */
const parentsOf = (
  groups: group.Client,
  keys: group.Key[],
): Map<group.Key | undefined, resource.ID | undefined> => {
  const folders = groups.store.get(keys).map(({ key }) => key);
  const ungrouped = new Set<group.Key | undefined>(folders);
  return new Map(
    folders.map((key) => {
      const { groups: chain } = groups.getCachedChain(key);
      const outermost = chain.find(({ parent }) => !ungrouped.has(groupKeyOf(parent)));
      return [key, outermost?.parent];
    }),
  );
};

const drop = ({ channels, tasks }: Cached, records: resource.ID[]): void => {
  const keysOf = (type: resource.Type): string[] =>
    records.filter((id) => id.type === type).map(({ key }) => key);
  channels.store.delete(keysOf("channel").map(Number));
  tasks.dropCached(keysOf("task"));
};

const createChangeWrite = (cached: Cached, change: Change): (() => void) => {
  const { channels, groups } = cached;
  const patchChannel = (ch: channel.Channel, fields: Partial<channel.Payload>) =>
    channels.sugar({ ...ch.payload, ...fields });
  switch (change.type) {
    case "delete":
      return () => drop(cached, change.records);
    case "delete_groups":
      return () => groups.store.delete(change.groups);
    case "ungroup_groups": {
      const parents = parentsOf(groups, change.groups);
      return () => {
        const members = channels.store.get((ch) => parents.has(ch.group));
        const children = groups.store.get((g) => parents.has(groupKeyOf(g.parent)));
        writeField(channels.store, members, "group", (ch) =>
          patchChannel(ch, { group: groupKeyOf(parents.get(ch.group)) }),
        );
        writeField(groups.store, children, "parent", (g) => ({
          ...g,
          parent: parents.get(groupKeyOf(g.parent)),
        }));
        groups.store.delete(change.groups);
      };
    }
    case "move_channels": {
      const before = channels.store.get(change.channels);
      return () =>
        writeField(channels.store, before, "group", (ch) =>
          patchChannel(ch, { group: change.group }),
        );
    }
    case "rename_channel": {
      const before = channels.store.get([change.channel]);
      return () =>
        writeField(channels.store, before, "name", (ch) =>
          patchChannel(ch, { name: change.name }),
        );
    }
    case "rename_group": {
      const before = groups.store.get([change.group]);
      return () =>
        writeField(groups.store, before, "name", (g) => ({ ...g, name: change.name }));
    }
    case "move_groups": {
      const before = groups.store.get(change.groups);
      const parent =
        change.parent == null ? undefined : group.resourceID(change.parent);
      return () =>
        writeField(groups.store, before, "parent", (g) => ({ ...g, parent }));
    }
    case "import":
      // The record that an import makes is in no cache yet.
      return () => {};
  }
};

/**
 * Returns the write of change, and of each delete that picks ask for, to the cached
 * records. Call createWrite before the Core gets the change, and the write once the
 * Core commits it, with the plan that the Core applied. The write edits only a record
 * whose field still holds the value from before the change, so it keeps a later change
 * of another client. It keeps a picked record that the plan does not hold, as the Core
 * does. An ungroup moves only the members of cached folders, since the parent of
 * another is not known.
 */
export const createWrite = (
  cached: Cached,
  change: Change,
  picks: Array<Pick<Entry, "record" | "effect">>,
): ((applied: Plan) => void) => {
  const write = createChangeWrite(cached, change);
  const picked = picks
    .filter(({ effect }) => effect === "delete")
    .map(({ record }) => record);
  return ({ entries }) => {
    write();
    // The entry of a deleted record keeps the effect that it had before the pick.
    const held = new Set(entries.map(({ record }) => resource.idToString(record)));
    drop(
      cached,
      picked.filter((id) => held.has(resource.idToString(id))),
    );
  };
};

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { record } from "@synnaxlabs/x";

import type { channel } from "@/channel";
import { group } from "@/group";
import type {
  Change,
  EditChannelChange,
  EditGroupChange,
  Entry,
  Plan,
} from "@/impact/types.gen";
import { project } from "@/project";
import type { query } from "@/query";
import { resource } from "@/resource";
import type { task } from "@/task";

/** The clients whose cached records an apply writes. */
export interface Cached {
  channels: channel.Client;
  groups: group.Client;
  tasks: task.Client;
}

/** The write stamps of the cached channels and groups when an apply started. */
interface Since {
  channels: query.Stamp;
  groups: query.Stamp;
}

/**
 * Writes next of each of records to table, unless the change stream or this client
 * wrote the record after since. That write wins, as it can be later than the change.
 */
const writeEach = <K extends record.Key, V extends object>(
  table: query.Table<K, query.Keyed<K, V>>,
  since: query.Stamp,
  records: Array<query.Keyed<K, V>>,
  next: (value: query.Keyed<K, V>) => query.Keyed<K, V>,
): void => {
  table.set(records.map(next), { since });
};

const groupKeyOf = (id?: resource.ID): group.Key | undefined =>
  id?.type === "group" ? id.key : undefined;

/** The parent that takes the members of a folder that an ungroup deletes. */
interface Target {
  /** The nearest group above the folder that the ungroup keeps, if any. */
  parent?: resource.ID;
}

/**
 * Maps each cached folder of keys to its target, as the Core does. A folder whose chain
 * up to its target passes a folder that the cache does not hold has no entry, and the
 * change stream moves its members.
 */
const targetsOf = (groups: group.Client, keys: group.Key[]): Map<group.Key, Target> => {
  const ungrouped = new Set(keys);
  const targets = new Map<group.Key, Target>();
  for (const { key } of groups.store.get(keys)) {
    const kept = groups.getCachedChain(key).groups.find(({ parent }) => {
      const parentKey = groupKeyOf(parent);
      return parentKey == null || !ungrouped.has(parentKey);
    });
    if (kept != null) targets.set(key, { parent: kept.parent });
  }
  return targets;
};

const drop = ({ channels, tasks }: Cached, records: resource.ID[]): void => {
  const keysOf = (type: resource.Type): string[] =>
    records.filter((id) => id.type === type).map(({ key }) => key);
  channels.store.delete(keysOf("channel").map(Number));
  tasks.dropCached(keysOf("task"));
};

/** The new handle of an edited record, or undefined when the record keeps its own. */
const handleAfter = (
  { handle }: EditChannelChange | EditGroupChange,
  { follow }: Plan,
): string | undefined => {
  if (handle != null) return handle;
  return follow?.stays === false ? follow.handle : undefined;
};

const createChangeWrite = async (
  cached: Cached,
  change: Change,
): Promise<(since: Since, plan: Plan) => void> => {
  const { channels, groups } = cached;
  const patchChannel = (ch: channel.Channel, fields: Partial<channel.Payload>) =>
    channels.sugar({ ...ch.payload, ...fields });
  switch (change.type) {
    case "delete":
      return () => drop(cached, change.records);
    case "delete_groups":
      return () => groups.store.delete(change.groups);
    case "ungroup_groups": {
      // A chain up to a target passes only folders that the ungroup names, so it is
      // cached once they are.
      await groups.store.retrieve(change.groups);
      const targets = targetsOf(groups, change.groups);
      const targetOf = (key?: group.Key): Target | undefined =>
        key == null ? undefined : targets.get(key);
      return (since) => {
        const members = channels.store.get((ch) => targetOf(ch.group) != null);
        const children = groups.store.get(
          (g) => targetOf(groupKeyOf(g.parent)) != null,
        );
        writeEach(channels.store, since.channels, members, (ch) =>
          patchChannel(ch, { group: groupKeyOf(targetOf(ch.group)?.parent) }),
        );
        writeEach(groups.store, since.groups, children, (g) => ({
          ...g,
          parent: targetOf(groupKeyOf(g.parent))?.parent,
        }));
        groups.store.delete(change.groups);
      };
    }
    case "move_channels":
      return (since) =>
        writeEach(
          channels.store,
          since.channels,
          channels.store.get(change.channels),
          (ch) => patchChannel(ch, { group: change.group }),
        );
    case "edit_channel":
      return (since, plan) =>
        writeEach(
          channels.store,
          since.channels,
          channels.store.get([change.channel]),
          (ch) =>
            patchChannel(ch, {
              handle: handleAfter(change, plan) ?? ch.handle,
              name: change.name ?? ch.name,
              description: change.description ?? ch.description,
              dataType: change.dataType ?? ch.dataType,
            }),
        );
    case "edit_group":
      return (since, plan) =>
        writeEach(
          groups.store,
          since.groups,
          groups.store.get([change.group]),
          (g) => ({
            ...g,
            handle: handleAfter(change, plan) ?? g.handle,
            name: change.name ?? g.name,
          }),
        );
    case "move_groups": {
      const parent =
        change.parent == null ? undefined : group.resourceID(change.parent);
      return (since) =>
        writeEach(groups.store, since.groups, groups.store.get(change.groups), (g) => ({
          ...g,
          parent,
        }));
    }
    case "move_to_tier": {
      const parent =
        change.project == null ? undefined : project.resourceID(change.project);
      return (since) => {
        writeEach(
          channels.store,
          since.channels,
          channels.store.get(change.channels),
          (ch) => patchChannel(ch, { group: undefined, project: change.project }),
        );
        writeEach(groups.store, since.groups, groups.store.get(change.groups), (g) => ({
          ...g,
          parent,
        }));
      };
    }
  }
};

/**
 * Sends change with send, and writes it, with each delete that picks ask for, to the
 * cached records once the Core commits it, by the plan that the Core applied. The write
 * skips a record that the change stream or this client wrote while send was in flight,
 * since that write can be later than the change: when it is not, the change stream
 * brings the change. It keeps a picked record that the plan does not hold, as the Core
 * does. An ungroup first fetches the folders that it names and the cache does not hold.
 */
export const sendAndWrite = async (
  cached: Cached,
  change: Change,
  picks: Array<Pick<Entry, "record" | "effect">>,
  send: () => Promise<Plan>,
): Promise<Plan> => {
  const write = await createChangeWrite(cached, change);
  const picked = picks
    .filter(({ effect }) => effect === "delete")
    .map(({ record }) => record);
  const { channels, groups } = cached;
  return await channels.store.track(
    async (channelsSince) =>
      await groups.store.track(async (groupsSince) => {
        const plan = await send();
        write({ channels: channelsSince, groups: groupsSince }, plan);
        // The entry of a deleted record keeps the effect that it had before the pick.
        const held = new Set(
          plan.entries.map(({ record }) => resource.idToString(record)),
        );
        drop(
          cached,
          picked.filter((id) => held.has(resource.idToString(id))),
        );
        return plan;
      }),
  );
};

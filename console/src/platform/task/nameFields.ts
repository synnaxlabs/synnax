// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type channel,
  type project,
  query,
  type Synnax as Client,
} from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Group, Synnax } from "@synnaxlabs/pluto";

import { Channel } from "@/platform/channel";
import { formPath } from "@/platform/task/types";

/**
 * An entry of a task, with the fields that can hold its channels. A read entry carries
 * a name. A write entry carries two names.
 */
export interface NamedEntry {
  key?: string;
  channel?: channel.Key;
  name?: string;
  cmdChannel?: channel.Key;
  cmdChannelName?: string;
  stateChannel?: channel.Key;
  stateChannelName?: string;
}

/** A field of an entry that holds a channel, with the one that names a new channel. */
export interface NameField {
  channel: "channel" | "cmdChannel" | "stateChannel";
  name: "name" | "cmdChannelName" | "stateChannelName";
}

const INPUT: NameField[] = [{ channel: "channel", name: "name" }];
// An output with no state has one name, such as the one of an OPC UA node.
const COMMAND: NameField[] = [{ channel: "cmdChannel", name: "name" }];
const COMMAND_AND_STATE: NameField[] = [
  { channel: "cmdChannel", name: "cmdChannelName" },
  { channel: "stateChannel", name: "stateChannelName" },
];

/** @returns the fields of an entry that hold a channel, with those of their names. */
export const nameFieldsOf = (entry: NamedEntry): NameField[] => {
  if ("cmdChannelName" in entry) return COMMAND_AND_STATE;
  if (!("name" in entry)) return [];
  if ("channel" in entry) return INPUT;
  return "cmdChannel" in entry ? COMMAND : [];
};

/** @returns the channel in the field of the entry, or 0 for a new one. */
export const channelIn = (entry: NamedEntry, { channel }: NameField): channel.Key =>
  entry[channel] ?? 0;

/** @returns the name that the entry gives a new channel, or "" for the default one. */
const nameIn = (entry: NamedEntry, { name }: NameField): string => entry[name] ?? "";

/**
 * @returns the folder that holds the first channel of the entry, as splitPath does. It
 * is "" for a folder of a project other than that of the task.
 */
const folderOf = (
  client: Client | null,
  entry: NamedEntry,
  projectKey?: project.Key,
): string => {
  const [field] = nameFieldsOf(entry);
  if (field == null) return "";
  const key = channelIn(entry, field);
  if (key === 0) return Channel.splitPath(nameIn(entry, field)).folder;
  if (client == null) return "";
  const ch = client.channels.watch(key).getCached();
  if (!query.isLive(ch) || ch.group == null) return "";
  const path = Channel.folderPath(client, ch.group, projectKey);
  return path == null ? "" : `${path}${Channel.SEPARATOR}`;
};

type InheritFolder = <E extends NamedEntry>(added: E, copied?: E) => E;

/**
 * @returns a function that puts the new channels of an added entry in the folder of the
 * entry that it copies.
 */
export const useInheritFolder = (): InheritFolder => {
  const client = Synnax.use();
  const home = Form.useFieldValue(formPath.project, { optional: true }) ?? undefined;
  // Holds the folders in the cache, where folderOf looks up that of a channel.
  Group.useResultListLoaded({ where: Channel.FOLDERS });
  return (added, copied) => {
    const folder = copied == null ? "" : folderOf(client, copied, home);
    if (folder === "") return added;
    return {
      ...added,
      ...Object.fromEntries(nameFieldsOf(added).map(({ name }) => [name, folder])),
    };
  };
};

// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  channel,
  type group,
  type project,
  type Synnax as Client,
} from "@synnaxlabs/client";
import { Group, Synnax } from "@synnaxlabs/pluto";

/** Selects the folders of channels. */
export const FOLDERS = { scope: { eq: "channel" } } as const;

/** Lists folders by name. */
export const BY_NAME: group.Order = { field: "name", descending: false };

/** Joins the handles on a path. Matches the separator of the Core. */
export const SEPARATOR = ".";

export interface PathParts {
  /** The folders, with the separator after the last one, or "" at the top. */
  folder: string;
  name: string;
}

/** Splits the path of a channel into its folders and its name. */
export const splitPath = (path: string): PathParts => {
  const at = path.lastIndexOf(SEPARATOR) + 1;
  return { folder: path.slice(0, at), name: path.slice(at) };
};

/**
 * @returns the path of a folder in the cache, as the name of a channel of the project
 * holds it. Undefined for a folder of another project, which no such name can reach.
 */
export const folderPath = (
  client: Client,
  key: group.Key,
  projectKey?: project.Key,
): string | undefined => {
  const { parent } = client.groups.getCachedChain(key).groups.at(-1) ?? {};
  if (parent?.type === "project" && parent.key !== projectKey) return undefined;
  return client.groups.getCachedPath(key)?.join(SEPARATOR);
};

/**
 * @param isShown - Whether the caller shows the folders now. When false, they load for
 * later, and a change to one does not render the caller.
 * @returns the paths of the folders that a channel of the project can go in, in order:
 * those of the project and the global ones. Undefined when not shown, and until they
 * load.
 */
export const useFolders = (
  isShown: boolean,
  projectKey?: project.Key,
): string[] | undefined => {
  const client = Synnax.use();
  Group.useResultListLoaded({ where: FOLDERS });
  const { data } = Group.useResultList(isShown ? { where: FOLDERS } : null);
  if (client == null || data == null) return undefined;
  const paths = new Set(
    data
      .map(({ key }) => folderPath(client, key, projectKey))
      .filter((path) => path != null),
  );
  return [...paths].sort((a, b) => a.localeCompare(b));
};

/**
 * @returns whether each name on a path can be a handle as it stands. The Core makes a
 * handle of other text, such as fuel_tank of "Fuel tank".
 */
export const isHandlePath = (path: string): boolean =>
  path.split(SEPARATOR).every((name) => channel.handleZ.safeParse(name).success);

/**
 * @returns the folder of the path of a new channel that does not exist yet, if any.
 * planned is the path that the Core gives the channel, or "" until it answers for this
 * path. The Core finds a folder by its handle, in any case. Undefined too while only
 * the Core can tell and has not answered.
 */
export const newFolder = (
  folders: string[] | undefined,
  path: string,
  planned = "",
): string | undefined => {
  const { folder } = splitPath(path);
  if (folder === "" || folders == null) return undefined;
  const typed = folder.slice(0, -1);
  if (planned === "" && !isHandlePath(typed)) return undefined;
  const made = planned === "" ? typed : splitPath(planned).folder.slice(0, -1);
  const sought = made.toLowerCase();
  return folders.some((f) => f.toLowerCase() === sought) ? undefined : made;
};

/** @returns the folder, then each folder above it, nearest first. */
export const retrieveChain = async (
  client: Client,
  key: group.Key,
): Promise<group.Group[]> => {
  await Promise.all([
    client.groups.retrieve(key),
    client.groups.retrieve({ ancestorsOf: [key] }),
  ]);
  return client.groups.getCachedChain(key).groups;
};

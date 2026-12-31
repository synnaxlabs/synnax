// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { group, project, Synnax } from "@synnaxlabs/client";
import { Group } from "@synnaxlabs/pluto";

/** Selects the folders of channels. */
export const FOLDERS = { scope: { eq: "channel" } } as const;

/** Lists folders by name. */
export const BY_NAME: group.Order = { field: "name", descending: false };

/** Joins the names on a path. Matches the separator of the Core. */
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
 * @returns the paths of the folders that a channel of the project can go in, in order:
 * those of the project and the global ones. Undefined until they load.
 */
export const useFolders = (projectKey?: project.Key): string[] | undefined => {
  const { data } = Group.useResultList({ where: FOLDERS });
  if (data == null) return undefined;
  const byKey = new Map(data.map((g) => [g.key, g]));
  const pathOf = (folder: group.Group): string | undefined => {
    const names = [folder.name];
    let { parent } = folder;
    while (parent?.type === "group") {
      const above = byKey.get(parent.key);
      if (above == null) return undefined;
      names.unshift(above.name);
      ({ parent } = above);
    }
    if (parent != null && parent.key !== projectKey) return undefined;
    return names.join(SEPARATOR);
  };
  const paths = new Set(data.map(pathOf).filter((path) => path != null));
  return [...paths].sort((a, b) => a.localeCompare(b));
};

/** @returns the path of the folder of a new channel that does not exist yet, if any. */
export const newFolder = (
  folders: string[] | undefined,
  path: string,
): string | undefined => {
  const folder = splitPath(path).folder.slice(0, -1);
  return folder === "" || folders == null || folders.includes(folder)
    ? undefined
    : folder;
};

/** @returns the folder, then each folder above it, nearest first. */
export const retrieveChain = async (
  client: Synnax,
  key: group.Key,
): Promise<group.Group[]> => {
  await Promise.all([
    client.groups.retrieve(key),
    client.groups.retrieve({ ancestorsOf: [key] }),
  ]);
  return client.groups.getCachedChain(key).groups;
};

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { resource } from "@synnaxlabs/client";
import { unique } from "@synnaxlabs/x";

const MORE_PREFIX = "more/";

const PLACED_PREFIX = "placed/";

const CORE_PREFIX = "core/";

/** Returns the key of the node that shows a record of a linked Core. */
export const createCoreKey = (core: string, key: string): string =>
  `${CORE_PREFIX}${core}/${key}`;

/** Returns the cluster key of the linked Core that has the record of a node, or null. */
export const coreOf = (key: string): string | null =>
  key.startsWith(CORE_PREFIX)
    ? key.slice(CORE_PREFIX.length, key.indexOf("/", CORE_PREFIX.length))
    : null;

/** Returns the key that the node has on the Core of its record. */
export const stripCore = (key: string): string =>
  key.startsWith(CORE_PREFIX)
    ? key.slice(key.indexOf("/", CORE_PREFIX.length) + 1)
    : key;

/** Returns the key of the node that loads the next page of the folder. */
export const createMoreKey = (folder: string): string => `${MORE_PREFIX}${folder}`;

/** Returns whether the key names the node that loads the next page of a folder. */
export const isMoreKey = (key: string): boolean => key.startsWith(MORE_PREFIX);

/** Returns the key of the folder whose next page the node of the key loads. */
export const folderOf = (key: string): string => key.slice(MORE_PREFIX.length);

/**
 * Returns the key of a node that shows a record under one of several parents. The key
 * names the parent too, so the record can show under each of them.
 */
export const createPlacedKey = (parent: resource.ID, id: resource.ID): string => {
  const above = encodeURIComponent(resource.idToString(parent));
  return `${PLACED_PREFIX}${above}/${resource.idToString(id)}`;
};

/** Returns the key of the node, given its key or the ID of its record. */
export const toKey = (node: resource.ID | string): string =>
  typeof node === "string" ? node : resource.idToString(node);

/** Returns the ID of the record that the node of the key shows. */
export const parseKey = (node: string): resource.ID => {
  const key = stripCore(node);
  return resource.parseID(
    key.startsWith(PLACED_PREFIX)
      ? key.slice(key.indexOf("/", PLACED_PREFIX.length) + 1)
      : key,
  );
};

/**
 * Returns the IDs of the records that the nodes of the keys show, each one once. A node
 * that loads more shows no record.
 */
export const parseKeys = (keys: string[]): resource.ID[] =>
  unique.by(keys.filter((key) => !isMoreKey(key)).map(parseKey), (id) =>
    resource.idToString(id),
  );

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { arc } from "@synnaxlabs/client";
import { Arc } from "@synnaxlabs/pluto";

/**
 * @returns the folders above an Arc in the folder with the key, from below the root
 * down, or undefined until they are read.
 */
export const useFolders = (key?: arc.folder.Key): arc.folder.Folder[] | undefined => {
  const { data } = Arc.Folder.useResultAncestors(key == null ? null : { keys: [key] });
  if (key == null) return [];
  if (data == null) return undefined;
  const byKey = new Map(data.map((f) => [f.key, f]));
  const folders: arc.folder.Folder[] = [];
  let folder = byKey.get(key);
  while (folder?.parent != null) {
    folders.unshift(folder);
    folder = byKey.get(folder.parent);
  }
  return folders;
};

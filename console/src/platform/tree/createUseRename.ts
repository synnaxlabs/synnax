// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { List } from "@synnaxlabs/lyra/list";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import type { record } from "@synnaxlabs/x";

import type { Resource } from "@/platform/tree/types";

export interface CreateUseRenameParams<K extends record.Key> {
  /** useUpdate returns the write of the name, which resolves false when it fails. */
  useUpdate: () => {
    updateAsync: (data: record.KeyedNamed<K>) => Promise<boolean>;
  };
  convertKey: (key: string) => K;
}

/**
 * Returns a hook that renames a resource in place: the name of its tree item turns
 * editable, and the committed name goes to the Core. A name that the Core refuses shows
 * the old one again.
 */
export const createUseRename = <K extends record.Key>({
  useUpdate,
  convertKey,
}: CreateUseRenameParams<K>): (() => (resource: Resource) => void) => {
  const useRename = () => {
    const { updateAsync } = useUpdate();
    const handleError = Status.useErrorHandler();
    // The key of the item names it, not the ID of its record, because a record can show
    // under several parents.
    return ({ key, id, name }: Resource) =>
      handleError(async () => {
        const nameID = List.itemNameID(key);
        const [next, renamed] = await Text.asyncEdit(nameID);
        if (!renamed) return;
        const saved = await updateAsync({ key: convertKey(id.key), name: next });
        if (!saved) Text.revert(nameID, next);
      }, `Failed to rename ${name}`);
  };
  return useRename;
};

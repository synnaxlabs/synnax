// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { List } from "@synnaxlabs/lyra/list";
import type { Menu } from "@synnaxlabs/lyra/menu";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import type { record } from "@synnaxlabs/x";

import type { EditName, Resource } from "@/platform/tree/types";

export interface CreateUseRenameParams<K extends record.Key> {
  /** useUpdate returns the write of the name, which resolves false when it fails. */
  useUpdate: () => {
    updateAsync: (data: record.KeyedNamed<K>) => Promise<boolean>;
  };
  convertKey: (key: string) => K;
}

// The key of the item names it, not the ID of its record, because a record can show
// under several parents.
const editInPlace = async (itemKey: string, save: Menu.SaveName): Promise<void> => {
  const nameID = List.itemNameID(itemKey);
  const [name, renamed] = await Text.asyncEdit(nameID);
  if (renamed && !(await save(name))) Text.revert(nameID, name);
};

/**
 * Returns a hook that renames a resource. By default, the name of its tree item turns
 * editable, and the committed name goes to the Core. A name that the Core refuses shows
 * the old one again. A surface outside a tree passes the hook its own edit.
 */
export const createUseRename = <K extends record.Key>({
  useUpdate,
  convertKey,
}: CreateUseRenameParams<K>): ((
  editName?: EditName,
) => (resource: Resource) => void) => {
  const useRename = (editName?: EditName) => {
    const { updateAsync } = useUpdate();
    const handleError = Status.useErrorHandler();
    return ({ key: itemKey, id, name }: Resource) => {
      const key = convertKey(id.key);
      const save = (next: string): Promise<boolean> => updateAsync({ key, name: next });
      handleError(
        () => editName?.(name, save) ?? editInPlace(itemKey, save),
        `Failed to rename ${name}`,
      );
    };
  };
  return useRename;
};

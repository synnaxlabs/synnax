// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { resource } from "@synnaxlabs/client";
import { List } from "@synnaxlabs/lyra/list";
import type { Menu } from "@synnaxlabs/lyra/menu";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import type { Flux } from "@synnaxlabs/pluto";
import type { record } from "@synnaxlabs/x";

import type { Modals } from "@/platform/modals";
import type { EditName, Resource } from "@/platform/tree/types";

export interface CreateUseRenameParams<K extends record.Key> {
  useUpdate: Flux.UseUpdate<record.KeyedNamed<K>>;
  resourceID: (key: K) => resource.ID;
  convertKey: (key: string) => K;
}

const editInPlace = async (id: resource.ID, save: Menu.SaveName): Promise<void> => {
  const nameID = List.itemNameID(resource.idToString(id));
  const [name, renamed] = await Text.asyncEdit(nameID);
  if (renamed) await save(name);
};

/**
 * Returns a hook that renames a resource. By default, the name of the tree item turns
 * editable, and the committed name goes to the Core. A surface outside a tree passes
 * the hook its own edit.
 */
export const createUseRename = <K extends record.Key>({
  useUpdate,
  resourceID,
  convertKey,
}: CreateUseRenameParams<K>): ((
  editName?: EditName,
) => (resource: Resource) => void) => {
  const useRename = (editName?: EditName) => {
    const { updateAsync } = useUpdate();
    const handleError = Status.useErrorHandler();
    return ({ id, name }: Resource) => {
      const key = convertKey(id.key);
      const save: Modals.SaveName = (next, opts) =>
        updateAsync({ key, name: next }, opts);
      handleError(
        () => editName?.(name, save) ?? editInPlace(resourceID(key), save),
        `Failed to rename ${name}`,
      );
    };
  };
  return useRename;
};

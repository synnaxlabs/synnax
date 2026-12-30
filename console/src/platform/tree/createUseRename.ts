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
import { Text } from "@synnaxlabs/lyra/text";
import type { Flux } from "@synnaxlabs/pluto";
import type { record } from "@synnaxlabs/x";

import type { Resource } from "@/platform/tree/types";

export interface CreateUseRenameParams<K extends record.Key> {
  useUpdate: Flux.UseUpdate<record.KeyedNamed<K>>;
  resourceID: (key: K) => resource.ID;
  convertKey: (key: string) => K;
  /** Returns a function that runs with the new name before the rename goes out. */
  useBefore?: () => (id: resource.ID, name: string) => Promise<void>;
}

const useNothing = () => async () => {};

/**
 * Returns a hook that renames a resource in place: the tree item's name turns editable,
 * and the committed name goes to the Core.
 */
export const createUseRename = <K extends record.Key>({
  useUpdate,
  resourceID,
  convertKey,
  useBefore = useNothing,
}: CreateUseRenameParams<K>): (() => (resource: Resource) => void) => {
  const useRename = () => {
    const before = useBefore();
    const { update } = useUpdate({
      beforeUpdate: async ({ data }: Flux.BeforeUpdateParams<record.KeyedNamed<K>>) => {
        const [name, renamed] = await Text.asyncEdit(
          List.itemNameID(resource.idToString(resourceID(data.key))),
        );
        if (!renamed) return false;
        await before(resourceID(data.key), name);
        return { ...data, name };
      },
    });
    return ({ id, name }: Resource) => update({ key: convertKey(id.key), name });
  };
  return useRename;
};

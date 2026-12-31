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

import type { AskName, Resource } from "@/platform/tree/types";

export interface CreateUseRenameParams<K extends record.Key> {
  useUpdate: Flux.UseUpdate<record.KeyedNamed<K>>;
  resourceID: (key: K) => resource.ID;
  convertKey: (key: string) => K;
}

const editInPlace: AskName = async (id) => {
  const [name, renamed] = await Text.asyncEdit(
    List.itemNameID(resource.idToString(id)),
  );
  return renamed ? name : null;
};

/**
 * Returns a hook that renames a resource. By default, the name of the tree item turns
 * editable, and the committed name goes to the Core. A surface with no name to edit in
 * place passes the hook another way to ask.
 */
export const createUseRename = <K extends record.Key>({
  useUpdate,
  resourceID,
  convertKey,
}: CreateUseRenameParams<K>): ((askName?: AskName) => (resource: Resource) => void) => {
  const useRename = (askName: AskName = editInPlace) => {
    const { update } = useUpdate({
      beforeUpdate: async ({ data }: Flux.BeforeUpdateParams<record.KeyedNamed<K>>) => {
        const name = await askName(resourceID(data.key), data.name);
        return name == null ? false : { ...data, name };
      },
    });
    return ({ id, name }: Resource) => update({ key: convertKey(id.key), name });
  };
  return useRename;
};

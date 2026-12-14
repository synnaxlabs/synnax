// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Icon } from "@synnaxlabs/lyra/icon";
import type { Flux } from "@synnaxlabs/pluto";
import type { record } from "@synnaxlabs/x";

import { Modals } from "@/platform/modals";
import type { ContextMenuProps } from "@/platform/tree/types";

export interface CreateUseDeleteParams<K extends record.Key> {
  type: string;
  plural?: string;
  /** The icon of the prompt, or its registry name, such as "Logo.NI". */
  icon: Icon.ReactElement | string;
  description?: string;
  useUpdate: Flux.UseUpdate<K | K[]>;
  convertKey: (key: string) => K;
  beforeUpdate?: (
    query: Flux.BeforeUpdateParams<K | K[]> & ContextMenuProps,
  ) => Promise<K | K[] | boolean>;
  afterSuccess?: (query: Flux.AfterSuccessParams<K | K[]> & ContextMenuProps) => void;
}

export const createUseDelete = <K extends record.Key>({
  type,
  plural,
  icon,
  description,
  useUpdate,
  convertKey,
  beforeUpdate,
  afterSuccess,
}: CreateUseDeleteParams<K>): ((props: ContextMenuProps) => () => void) => {
  const useDelete = (props: ContextMenuProps) => {
    const {
      selection: { ids },
      state: { getResource },
    } = props;
    const confirm = Modals.useConfirmDelete({ type, plural, description, icon });
    const { update } = useUpdate({
      beforeUpdate: async (query: Flux.BeforeUpdateParams<K | K[]>) => {
        const res = await confirm(getResource(ids));
        if (!res) return false;
        if (beforeUpdate != null) return await beforeUpdate({ ...query, ...props });
        return true;
      },
      afterSuccess: (query: Flux.AfterSuccessParams<K | K[]>) => {
        afterSuccess?.({ ...query, ...props });
      },
    });
    return () => update(ids.map((id) => convertKey(id.key)));
  };
  return useDelete;
};

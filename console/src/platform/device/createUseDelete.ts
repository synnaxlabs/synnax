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

import { Modals } from "@/platform/modals";
import type { Tree } from "@/platform/tree";

export interface CreateUseDeleteParams {
  /** What the prompt calls a device, such as "NI device". */
  type: string;
  /** The icon of the prompt, or its registry name, such as "Logo.NI". */
  icon: Icon.ReactElement | string;
  useUpdate: Flux.UseUpdate<string | string[]>;
}

/** Returns a hook whose function deletes the devices after the user confirms. */
export const createUseDelete = ({ type, icon, useUpdate }: CreateUseDeleteParams) => {
  const useDelete = (devices: Tree.Resource[]): (() => void) => {
    const confirm = Modals.useConfirmDelete({ type, icon });
    const { update } = useUpdate({ beforeUpdate: async () => await confirm(devices) });
    return () => update(devices.map(({ id }) => id.key));
  };
  return useDelete;
};

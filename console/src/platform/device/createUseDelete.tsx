// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { task } from "@synnaxlabs/client";
import type { Icon } from "@synnaxlabs/lyra/icon";
import { type Flux, Task } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Modals } from "@/platform/modals";
import type { Tree } from "@/platform/tree";
import { UsedBy } from "@/platform/used-by";

export interface CreateUseDeleteParams {
  /** What the header of the dialog calls a device, such as "NI device". */
  type: string;
  icon: Icon.ReactElement;
  useUpdate: Flux.UseUpdate<string | string[]>;
}

interface DeleteParams {
  devices: Tree.Resource[];
}

/**
 * Returns a hook whose function opens a dialog that deletes devices. While a task uses
 * one of them, the dialog names the tasks and disables Delete.
 */
export const createUseDelete = ({ type, icon, useUpdate }: CreateUseDeleteParams) => {
  const Delete = ({
    devices,
    close,
  }: Modals.ContentProps<DeleteParams, void>): ReactElement => {
    const tasks = Task.useResultMultiple({
      where: { devices: devices.map(({ id }) => id) },
    });
    const { update: remove, variant } = useUpdate({ afterSuccess: () => close() });
    return (
      <UsedBy.DeleteLayout
        title={`${type}.Delete`}
        icon={icon}
        kind="device"
        items={devices}
        users={(tasks.data ?? []).map(({ key }) => task.resourceID(key))}
        read={tasks}
        remedy="Pick another device in each of these tasks first."
        busy={variant === "loading"}
        onDelete={() => remove(devices.map(({ id }) => id.key))}
        onClose={() => close()}
      />
    );
  };
  const useOpen = Modals.create(Delete);
  const useDelete = (devices: Tree.Resource[]): (() => void) => {
    const open = useOpen();
    return () => open({ devices });
  };
  return useDelete;
};

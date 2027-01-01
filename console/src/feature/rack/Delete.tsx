// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { task } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Rack, Task } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { useDevices } from "@/feature/rack/devices";
import { Modals } from "@/platform/modals";
import type { Tree } from "@/platform/tree";
import { UsedBy } from "@/platform/used-by";

interface DeleteParams {
  racks: Tree.Resource[];
}

const Delete = ({
  racks,
  close,
}: Modals.ContentProps<DeleteParams, void>): ReactElement => {
  const keys = racks.map(({ id }) => Number(id.key));
  const devices = useDevices({ racks: keys });
  // The Core deletes the internal tasks with their Driver.
  const tasks = Task.useResultMultiple({
    where: { rack: { in: keys }, internal: { eq: false } },
  });
  const { update: remove, variant } = Rack.useDelete({ afterSuccess: () => close() });
  return (
    <UsedBy.DeleteLayout
      title="Driver.Delete"
      icon={<Icon.Rack />}
      kind="Driver"
      items={racks}
      users={[
        ...(devices.data ?? []),
        ...(tasks.data ?? []).map(({ key }) => task.resourceID(key)),
      ]}
      read={devices.variant === "success" ? tasks : devices}
      remedy="Delete each of these first."
      busy={variant === "loading"}
      onDelete={() => remove(keys)}
      onClose={() => close()}
    />
  );
};

/**
 * Opens a dialog that deletes Drivers. While one of them holds a device or a task, the
 * dialog names what they hold and disables Delete.
 */
export const useDeleteModal = Modals.create(Delete);

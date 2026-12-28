// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type icd, task } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { ICD, Task } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Modals } from "@/platform/modals";
import { UsedBy } from "@/platform/used-by";

interface DeleteParams {
  icds: Pick<icd.ICD, "key" | "name">[];
}

const Delete = ({
  icds,
  close,
}: Modals.ContentProps<DeleteParams, void>): ReactElement => {
  const tasks = Task.useResultMultiple({ where: { icds: icds.map(({ key }) => key) } });
  const { update: remove, variant } = ICD.useDelete({ afterSuccess: () => close() });
  return (
    <UsedBy.DeleteLayout
      title="ICD.Delete"
      icon={<Icon.Library />}
      kind="ICD"
      items={icds}
      users={(tasks.data ?? []).map(({ key }) => task.resourceID(key))}
      read={tasks}
      remedy={`Remove ${icds.length === 1 ? "it" : "them"} from these tasks first.`}
      busy={variant === "loading"}
      onDelete={() => remove(icds.map(({ key }) => key))}
      onClose={() => close()}
    />
  );
};

/**
 * Opens a dialog that deletes ICDs. While a task uses one of them, the dialog names the
 * tasks and disables Delete.
 */
export const useDeleteModal = Modals.create(Delete);

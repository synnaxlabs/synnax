// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { resource, type scale } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Scale } from "@synnaxlabs/pluto";
import { unique } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Modals } from "@/platform/modals";
import { UsedBy } from "@/platform/used-by";

interface DeleteParams {
  scales: Pick<scale.Scale, "key" | "name">[];
}

const Delete = ({
  scales,
  close,
}: Modals.ContentProps<DeleteParams, void>): ReactElement => {
  const keys = scales.map(({ key }) => key);
  // A list drops a deleted scale, so the dialog shows no error before it closes.
  const live = Scale.useResultList({ where: { key: { in: keys } }, includeUses: true });
  const { update: remove, variant } = Scale.useDelete({ afterSuccess: () => close() });
  const users = unique.by(
    (live.data ?? []).flatMap(({ uses }) => uses ?? []),
    (id) => resource.idToString(id),
  );
  return (
    <UsedBy.DeleteLayout
      title="Scale.Delete"
      icon={<Icon.Scale />}
      kind="scale"
      items={scales}
      users={users}
      read={live}
      remedy="Pick another scale in each of these tasks first."
      busy={variant === "loading"}
      onDelete={() => remove(keys)}
      onClose={() => close()}
    />
  );
};

/**
 * Opens a dialog that deletes scales. While a task uses one of them, the dialog names
 * the tasks and disables Delete.
 */
export const useDeleteModal = Modals.create(Delete);

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { framer } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Access } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import {
  type DeleteDataModalParams,
  useDeleteDataModal,
} from "@/platform/framer/deletion/useDeleteDataModal";

/** Opens the delete dialog. Absent when the user cannot delete saved data. */
export const DeleteDataMenuItem = (
  params: DeleteDataModalParams,
): ReactElement | null => {
  const open = useDeleteDataModal();
  const canDelete = Access.useDeleteGranted(framer.TYPE_RESOURCE_ID);
  if (!canDelete) return null;
  return (
    <Menu.Item itemKey="deleteData" onClick={() => open(params)}>
      <Icon.Delete />
      Delete data
    </Menu.Item>
  );
};

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Table } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { useMergeCells } from "@/feature/table/useMergeCells";

/**
 * Merge cells for a block of cells, and Unmerge cells for the merged cells in the
 * selection. Shows in edit mode only.
 */
export const MergeItems = (): ReactElement | null => {
  const { editable, cells } = Table.Menu.useContext();
  const { canMerge, canUnmerge, merge, unmerge } = useMergeCells(cells);
  if (!editable) return null;
  return (
    <>
      {canMerge && (
        <Menu.Item itemKey="mergeCells" onClick={merge}>
          <Icon.MergeCells />
          Merge cells
        </Menu.Item>
      )}
      {canUnmerge && (
        <Menu.Item itemKey="unmergeCells" onClick={unmerge}>
          <Icon.UnmergeCells />
          Unmerge cells
        </Menu.Item>
      )}
    </>
  );
};

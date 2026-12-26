// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Table } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { equalize, useExtent } from "@/feature/table/extent";

/**
 * The Arrange submenu in edit mode: one size for the rows or the columns of the
 * selection, and columns that fit their content. Renders nothing with no selection.
 */
export const ArrangeItems = (): ReactElement | null => {
  const { editable, cells } = Table.Menu.useContext();
  const { rows, columns } = useExtent(cells);
  const dispatch = Table.useSingleDispatch();
  const fit = Table.useFit();
  if (!editable || cells.length === 0) return null;
  return (
    <Menu.Sub itemKey="arrange" textValue="Arrange">
      <Menu.SubTrigger>
        <Icon.Arrange />
        Arrange
      </Menu.SubTrigger>
      <Menu.Dialog aria-label="Arrange">
        <Menu.Menu gap="small">
          {columns.length > 1 && (
            <Menu.Item
              itemKey="equalColumns"
              onClick={() => dispatch(equalize(columns).map(table.resizeCol))}
            >
              <Icon.Distribute.X />
              Make columns equal
            </Menu.Item>
          )}
          {rows.length > 1 && (
            <Menu.Item
              itemKey="equalRows"
              onClick={() => dispatch(equalize(rows).map(table.resizeRow))}
            >
              <Icon.Distribute.Y />
              Make rows equal
            </Menu.Item>
          )}
          <Menu.Item
            itemKey="fitColumns"
            onClick={() => fit(columns.map(({ key }) => key))}
          >
            <Icon.AutoFitWidth />
            {columns.length > 1 ? "Fit columns to content" : "Fit column to content"}
          </Menu.Item>
        </Menu.Menu>
      </Menu.Dialog>
    </Menu.Sub>
  );
};

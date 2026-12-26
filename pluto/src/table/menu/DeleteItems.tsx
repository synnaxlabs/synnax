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
import { strings } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { ERASE_COMMAND } from "@/table/commands";
import { Indicator } from "@/table/indicator";
import { useContext } from "@/table/menu/context";
import { extentOf } from "@/table/menu/extent";
import { useColumns, useRows } from "@/table/queries";

/**
 * The items that delete the rows and columns of a selection in edit mode, and that
 * erase its cells. Renders nothing otherwise.
 */
export const DeleteItems = (): ReactElement | null => {
  const { editable, cells, removeRows, removeColumns, erase } = useContext();
  const rows = useRows();
  const columns = useColumns();
  if (!editable || cells.length === 0) return null;
  const extent = extentOf(rows, cells);
  const rowName =
    extent.rows.length === 1
      ? `row ${extent.rows[0] + 1}`
      : strings.count(extent.rows.length, "row");
  const columnName =
    extent.columns.length === 1
      ? `column ${Indicator.getCellColumn(extent.columns[0])}`
      : strings.count(extent.columns.length, "column");
  return (
    <>
      {extent.rows.length > 0 && (
        <Menu.Item
          itemKey="deleteRow"
          onClick={() => removeRows(extent.rows.map((y) => rows[y].key))}
        >
          <Icon.Delete.Row />
          {`Delete ${rowName}`}
        </Menu.Item>
      )}
      {extent.columns.length > 0 && (
        <Menu.Item
          itemKey="deleteCol"
          onClick={() => removeColumns(extent.columns.map((x) => columns[x].key))}
        >
          <Icon.Delete.Col />
          {`Delete ${columnName}`}
        </Menu.Item>
      )}
      <Menu.Item itemKey="eraseCells" onClick={erase} shortcut={ERASE_COMMAND}>
        <Icon.Eraser />
        {cells.length === 1 ? "Erase cell" : `Erase ${cells.length} cells`}
      </Menu.Item>
    </>
  );
};

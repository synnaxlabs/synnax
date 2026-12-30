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
import type { ReactElement } from "react";

import { useFreeze } from "@/table/freeze";
import { Indicator } from "@/table/indicator";
import { useContext } from "@/table/menu/context";
import { targetsOf } from "@/table/menu/targets";
import { useRows } from "@/table/queries";

/**
 * The items that keep the first rows or columns in view, up to the last one of a
 * selection of whole rows or whole columns, in edit mode. Renders nothing otherwise.
 */
export const FreezeItems = (): ReactElement | null => {
  const { editable, cells } = useContext();
  const rows = useRows();
  const { count, most, freeze } = useFreeze();
  const targets = targetsOf(rows, cells);
  // The cells of a whole table, or of a single cell, name no axis. In a table with one
  // column, each cell is a whole row, and the column cannot freeze.
  const isRows = targets.columns.length === 0 || (most.x === 0 && most.y > 0);
  const isColumns = targets.rows.length === 0 || (most.y === 0 && most.x > 0);
  if (!editable || isRows === isColumns) return null;
  const dir = isRows ? "y" : "x";
  const last = (isRows ? targets.rows : targets.columns).at(-1) ?? 0;
  const name = isRows ? `row ${last + 1}` : `column ${Indicator.getCellColumn(last)}`;
  return (
    <>
      {last + 1 !== count[dir] && last < most[dir] && (
        <Menu.Item itemKey="freeze" onClick={() => freeze(dir, last + 1)}>
          {isRows ? <Icon.Freeze.Row /> : <Icon.Freeze.Col />}
          {`Freeze up to ${name}`}
        </Menu.Item>
      )}
      {count[dir] > 0 && (
        <Menu.Item itemKey="unfreeze" onClick={() => freeze(dir, 0)}>
          {isRows ? <Icon.Freeze.RowOff /> : <Icon.Freeze.ColOff />}
          {`Unfreeze ${isRows ? "rows" : "columns"}`}
        </Menu.Item>
      )}
    </>
  );
};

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
import { record } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { setFrozen } from "@/table/format";
import { Indicator } from "@/table/indicator";
import { useContext } from "@/table/menu/context";
import { targetsOf } from "@/table/menu/targets";
import { useColumns, useFrozen, useRows, useSingleDispatch } from "@/table/queries";

/**
 * The items that keep the first rows or columns in view, up to the last one of a
 * selection of whole rows or whole columns, in edit mode. Renders nothing otherwise.
 */
export const FreezeItems = (): ReactElement | null => {
  const { editable, cells } = useContext();
  const rows = useRows();
  const columns = useColumns();
  const frozen = useFrozen();
  const dispatch = useSingleDispatch();
  const targets = targetsOf(rows, cells);
  // The cells of a whole table, or of a single cell, name no axis.
  if (!editable || targets.rows.length > 0 === targets.columns.length > 0) return null;
  const isRows = targets.rows.length > 0;
  const dir = isRows ? "y" : "x";
  const items = isRows ? rows : columns;
  const last = (isRows ? targets.rows : targets.columns).at(-1);
  if (last == null) return null;
  const end = record.indexOfKey(
    items,
    isRows ? (frozen.row ?? "") : (frozen.column ?? ""),
  );
  const name = isRows ? `row ${last + 1}` : `column ${Indicator.getCellColumn(last)}`;
  return (
    <>
      {last !== end && last < items.length - 1 && (
        <Menu.Item
          itemKey="freeze"
          onClick={() => dispatch(setFrozen(dir, items[last].key))}
        >
          {isRows ? <Icon.Freeze.Row /> : <Icon.Freeze.Col />}
          {`Freeze up to ${name}`}
        </Menu.Item>
      )}
      {end !== -1 && (
        <Menu.Item itemKey="unfreeze" onClick={() => dispatch(setFrozen(dir))}>
          {isRows ? <Icon.Freeze.Row /> : <Icon.Freeze.Col />}
          {`Unfreeze ${isRows ? "rows" : "columns"}`}
        </Menu.Item>
      )}
    </>
  );
};

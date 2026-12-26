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

import { useContext } from "@/table/menu/context";
import { targetsOf } from "@/table/menu/targets";
import { useRows } from "@/table/queries";

const named = ({ length }: number[], noun: string): string =>
  length === 1 ? noun : strings.count(length, noun);

/**
 * The items that add rows and columns beside a selection in edit mode, as many as it
 * holds. Renders nothing otherwise.
 */
export const InsertItems = (): ReactElement | null => {
  const { editable, cells, addRows, addColumns } = useContext();
  const { rows, columns } = targetsOf(useRows(), cells);
  if (!editable) return null;
  const count = { rows: rows.length, columns: columns.length };
  const bottom = rows[count.rows - 1];
  const right = columns[count.columns - 1];
  return (
    <>
      {count.rows > 0 && (
        <>
          <Menu.Item
            itemKey="addRowAbove"
            onClick={() =>
              addRows({ index: rows[0], count: count.rows, like: rows[0] })
            }
          >
            <Icon.Insert.Row.Above />
            {`Add ${named(rows, "row")} above`}
          </Menu.Item>
          <Menu.Item
            itemKey="addRowBelow"
            onClick={() =>
              addRows({ index: bottom + 1, count: count.rows, like: bottom })
            }
          >
            <Icon.Insert.Row.Below />
            {`Add ${named(rows, "row")} below`}
          </Menu.Item>
        </>
      )}
      {count.columns > 0 && (
        <>
          <Menu.Item
            itemKey="addColLeft"
            onClick={() =>
              addColumns({ index: columns[0], count: count.columns, like: columns[0] })
            }
          >
            <Icon.Insert.Col.Left />
            {`Add ${named(columns, "column")} left`}
          </Menu.Item>
          <Menu.Item
            itemKey="addColRight"
            onClick={() =>
              addColumns({ index: right + 1, count: count.columns, like: right })
            }
          >
            <Icon.Insert.Col.Right />
            {`Add ${named(columns, "column")} right`}
          </Menu.Item>
        </>
      )}
    </>
  );
};

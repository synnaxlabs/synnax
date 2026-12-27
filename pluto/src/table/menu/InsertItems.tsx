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

const ITEMS = [
  {
    itemKey: "addRowAbove",
    direction: "y",
    noun: "row",
    side: "above",
    glyph: <Icon.Insert.Row.Above />,
  },
  {
    itemKey: "addRowBelow",
    direction: "y",
    noun: "row",
    side: "below",
    glyph: <Icon.Insert.Row.Below />,
  },
  {
    itemKey: "addColLeft",
    direction: "x",
    noun: "column",
    side: "left",
    glyph: <Icon.Insert.Col.Left />,
  },
  {
    itemKey: "addColRight",
    direction: "x",
    noun: "column",
    side: "right",
    glyph: <Icon.Insert.Col.Right />,
  },
] as const;

/**
 * The items that add rows and columns beside a selection in edit mode, as many as it
 * holds. Renders nothing otherwise.
 */
export const InsertItems = (): ReactElement | null => {
  const { editable, cells, insert } = useContext();
  const { rows, columns } = targetsOf(useRows(), cells);
  if (!editable) return null;
  return (
    <>
      {ITEMS.map(({ itemKey, direction, noun, side, glyph }) => {
        const targets = direction === "y" ? rows : columns;
        const count = targets.length;
        if (count === 0) return null;
        const isAfter = side === "below" || side === "right";
        const like = isAfter ? targets[count - 1] : targets[0];
        const index = isAfter ? like + 1 : like;
        return (
          <Menu.Item
            key={itemKey}
            itemKey={itemKey}
            onClick={() => insert(direction, { index, count, like })}
          >
            {glyph}
            {`Add ${count === 1 ? noun : strings.count(count, noun)} ${side}`}
          </Menu.Item>
        );
      })}
    </>
  );
};

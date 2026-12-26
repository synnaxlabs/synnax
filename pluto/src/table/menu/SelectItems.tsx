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

import { SELECT_ALL_COMMAND, SELECT_VARIANT_COMMAND } from "@/table/commands";
import { useContext } from "@/table/menu/context";

/** Select all, in edit mode. Renders nothing otherwise. */
export const SelectAllItem = (): ReactElement | null => {
  const { editable, selectAll } = useContext();
  if (!editable) return null;
  return (
    <Menu.Item itemKey="selectAll" onClick={selectAll} shortcut={SELECT_ALL_COMMAND}>
      <Icon.Selection />
      Select all
    </Menu.Item>
  );
};

/**
 * Select same type, for a selection in edit mode. Adds each cell of a type in the
 * selection. Renders nothing otherwise.
 */
export const SelectSameTypeItem = (): ReactElement | null => {
  const { editable, cells, selectVariant } = useContext();
  if (!editable || cells.length === 0) return null;
  return (
    <Menu.Item
      itemKey="selectSameType"
      onClick={selectVariant}
      shortcut={SELECT_VARIANT_COMMAND}
    >
      <Icon.Selection />
      Select same type
    </Menu.Item>
  );
};

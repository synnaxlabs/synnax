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

import { Category } from "@/feature/table/category";
import { PROPERTIES_COMMANDS } from "@/feature/table/commands";
import { useClipboard, usePasteCategories } from "@/feature/table/properties";

/**
 * Copy properties for a block of cells, and Paste properties for the categories that
 * change a cell in the selection. Shows in edit mode only.
 */
export const PropertiesItems = (): ReactElement | null => {
  const { editable, cells } = Table.Menu.useContext();
  const selected = editable ? cells : [];
  const rows = Table.useRows();
  const categories = usePasteCategories(selected);
  const { copy, paste } = useClipboard();
  const copyable = Table.blockOf(rows, selected) != null;
  if (!copyable && categories.length === 0) return null;
  return (
    <>
      {copyable && (
        <Menu.Item
          itemKey="copyProperties"
          onClick={() => copy(selected)}
          shortcut={PROPERTIES_COMMANDS.copy.key}
        >
          <Icon.Copy />
          Copy properties
        </Menu.Item>
      )}
      {categories.length > 0 && (
        <Menu.Sub itemKey="pasteProperties" textValue="Paste properties">
          <Menu.SubTrigger>
            <Icon.Paste />
            Paste properties
          </Menu.SubTrigger>
          <Menu.Dialog aria-label="Paste properties">
            <Menu.Menu gap="small">
              <Menu.Item
                itemKey="all"
                onClick={() => paste(selected, Category.KEYS)}
                shortcut={PROPERTIES_COMMANDS.paste.key}
              >
                All
              </Menu.Item>
              <Menu.Divider />
              {categories.map((c) => (
                <Menu.Item key={c} itemKey={c} onClick={() => paste(selected, [c])}>
                  {Category.NAMES[c]}
                </Menu.Item>
              ))}
            </Menu.Menu>
          </Menu.Dialog>
        </Menu.Sub>
      )}
    </>
  );
};

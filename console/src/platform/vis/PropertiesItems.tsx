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

import type { Command } from "@/platform/command";

export interface PropertiesItemsProps<Category extends string> {
  /** The commands whose keys the items show. */
  commands: Record<"copy" | "paste", Command.Command>;
  /** Whether a copy can take properties from the selection. */
  copyable: boolean;
  /** The categories that a paste would change, in the order of the Properties tabs. */
  categories: Category[];
  names: Record<Category, string>;
  onCopy: () => void;
  /** Pastes one category, or all of them when none is given. */
  onPaste: (category?: Category) => void;
}

/**
 * Copy properties, and a Paste properties menu with an item for each category. Each one
 * shows only when the selection can take the action.
 */
export const PropertiesItems = <Category extends string>({
  commands,
  copyable,
  categories,
  names,
  onCopy,
  onPaste,
}: PropertiesItemsProps<Category>): ReactElement => (
  <>
    {copyable && (
      <Menu.Item itemKey="copyProperties" onClick={onCopy} shortcut={commands.copy.key}>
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
              onClick={() => onPaste()}
              shortcut={commands.paste.key}
            >
              All
            </Menu.Item>
            <Menu.Divider />
            {categories.map((c) => (
              <Menu.Item key={c} itemKey={c} onClick={() => onPaste(c)}>
                {names[c]}
              </Menu.Item>
            ))}
          </Menu.Menu>
        </Menu.Dialog>
      </Menu.Sub>
    )}
  </>
);

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import type { record } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Command } from "@/platform/command";
import { CSS } from "@/platform/css";

const SELECT_ALL_COMMAND = "view_select_all";
const CLEAR_SELECTION_COMMAND = "view_clear_selection";

export const COMMANDS = [
  Command.create({
    key: SELECT_ALL_COMMAND,
    name: "Select all in explorer",
    icon: <Icon.Selection />,
    useVisible: Command.useHidden,
    keys: ["Mod+A"],
  }),
  Command.create({
    key: CLEAR_SELECTION_COMMAND,
    name: "Clear explorer selection",
    icon: <Icon.Close />,
    useVisible: Command.useHidden,
    keys: ["Escape"],
  }),
];

/** @returns a function that selects every item that the list shows. */
const useSelectAll = (): (() => void) => {
  const { setSelected } = Select.useContext<record.Key>();
  const { getData } = List.useUtilContext<record.Key>();
  return () => setSelected(getData());
};

/** The menu item that selects every item of an explorer. */
export const SelectAllItem = (): ReactElement => {
  const selectAll = useSelectAll();
  return (
    <Menu.Item itemKey="selectAll" shortcut={SELECT_ALL_COMMAND} onClick={selectAll}>
      <Icon.Selection />
      Select all
    </Menu.Item>
  );
};

const SelectAllKeys = (): null => {
  Shortcut.useCommand(SELECT_ALL_COMMAND, useSelectAll());
  return null;
};

interface ClearKeysProps {
  onClear: () => void;
}

const ClearKeys = ({ onClear }: ClearKeysProps): null => {
  Shortcut.useCommand(CLEAR_SELECTION_COMMAND, onClear);
  return null;
};

/**
 * Says how many items of an explorer are selected, those that a scroll or a search
 * hides included, since a menu acts on them all. A click clears the selection.
 */
export const Selection = (): ReactElement => {
  const { length: count } = Select.useSelected();
  const clear = Select.useClear();
  return (
    <>
      <SelectAllKeys />
      {count > 0 && (
        <>
          <ClearKeys onClear={clear} />
          <Button.Button
            variant="text"
            size="medium"
            gap="small"
            textColor={9}
            tooltip="Clear selection"
            tooltipLocation="bottom"
            shortcut={CLEAR_SELECTION_COMMAND}
            className={CSS.BE("view", "selection")}
            onClick={clear}
          >
            {count.toLocaleString()} selected
            <Icon.Close />
          </Button.Button>
        </>
      )}
    </>
  );
};

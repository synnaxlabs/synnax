// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement } from "react";

import { type Actions, MenuItems } from "@/feature/schematic/symbol/edit/Selection";
import { ContextMenu } from "@/platform/context-menu";

export interface PartMenuProps {
  part: string;
  actions: Actions;
}

/** PartMenu opens the actions on a part from the header of its inspector. */
export const PartMenu = ({ part, actions }: PartMenuProps): ReactElement => (
  <Dialog.Frame>
    <Dialog.Trigger
      hideCaret
      variant="text"
      size="small"
      textColor={9}
      tooltip="More"
      aria-label="More"
    >
      <Icon.KebabMenu />
    </Dialog.Trigger>
    <Menu.Dialog aria-label="Part actions">
      <Menu.Menu>
        <ContextMenu.RenameItem onClick={() => Text.edit(List.itemNameID(part))} />
        <Menu.Divider />
        <MenuItems members={{ parts: [part], shapes: [] }} actions={actions} />
      </Menu.Menu>
    </Menu.Dialog>
  </Dialog.Frame>
);

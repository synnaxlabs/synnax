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
import type { Triggers } from "@synnaxlabs/lyra/triggers";
import type { ReactElement } from "react";

/**
 * Renames the selected item in place, such as the selected item of a tree or the
 * highlighted result of the search palette. The tree and the palette provide it while
 * they have the focus.
 */
export const RENAME_COMMAND = "rename";

/** The keys of RENAME_COMMAND and of the command that renames the focused tab. */
export const RENAME_TRIGGER: Triggers.Trigger = ["Control", "E"];

export interface RenameItemProps extends Omit<Menu.ItemProps, "itemKey"> {}

export const RenameItem = (props: RenameItemProps): ReactElement => (
  <Menu.Item itemKey="rename" {...props}>
    <Icon.Rename />
    Rename
  </Menu.Item>
);

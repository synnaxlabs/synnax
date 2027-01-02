// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource } from "@synnaxlabs/client";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import type { FC, ReactElement } from "react";

import { Access } from "@/access";
import { Synnax } from "@/synnax";

export interface CreateOptionMenuArgs {
  /** The title of the editor view, such as "Edit label". */
  title: string;
  /** The editor of the resource with the key. */
  EditView: FC<{ itemKey: string }>;
  resourceID: (key: string) => resource.ID;
}

/**
 * Creates the context menu of an option in a select, and the hook that says which
 * options have it. Its Edit item opens the editor of the option in place of the list.
 * Only an option that the user can update has the menu.
 */
export const createOptionMenu = ({
  title,
  EditView,
  resourceID,
}: CreateOptionMenuArgs) => {
  const OptionMenu = ({ keys: [key] }: Menu.ContextMenuMenuProps): ReactElement => {
    const { open } = Dialog.useViews();
    return (
      <Menu.Menu gap="small">
        <Menu.Item
          itemKey="edit"
          onClick={() => open(title, <EditView itemKey={key} />)}
        >
          <Icon.Edit />
          Edit
        </Menu.Item>
      </Menu.Menu>
    );
  };
  const useHasOptionMenu = (): ((key: string) => boolean) => {
    const client = Synnax.use();
    return (key) => Access.updateGranted({ client, id: resourceID(key) });
  };
  return { OptionMenu, useHasOptionMenu };
};

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Access } from "@synnaxlabs/pluto";
import type { ReactNode } from "react";

import { ContextMenu as Base } from "@/platform/context-menu";
import { TareItem } from "@/platform/task/TareItem";
import { useIsPreview } from "@/platform/task/useIsPreview";

export interface ContextMenuProps {
  keys: string[];
  onRemove?: (keys: string[]) => void;
  onDuplicate?: (keys: string[]) => void;
  onRename?: (key: string) => void;
  onAddField?: () => void;
  onEnable?: () => void;
  onDisable?: () => void;
  /** Items that follow the add field item, such as an add item of the form's own. */
  extraMenuItems?: ReactNode;
  /** An item that deletes the items from what defines them, such as an ICD. */
  deleteMenuItem?: ReactNode;
  /** Items that copy from the items, which show in a preview too. */
  copyMenuItems?: ReactNode;
  /** The channels that the Tare item tares. Undefined drops the item. */
  tareChannels?: channel.Key[];
}

/** The context menu of a task's item list. Omitted handlers drop their items. */
export const ContextMenu = ({
  keys,
  onDuplicate,
  onRemove,
  onRename,
  onAddField,
  onEnable,
  onDisable,
  extraMenuItems,
  deleteMenuItem,
  copyMenuItems,
  tareChannels,
}: ContextMenuProps) => {
  const isPreview = useIsPreview();
  const canRenameChannel = Access.useUpdateGranted(channel.TYPE_RESOURCE_ID);
  const canAct = keys.length > 0;
  const canDuplicate = onDuplicate != null;
  const canRename = onRename != null && keys.length === 1 && canRenameChannel;
  return (
    <Base.Menu>
      {!isPreview && canAct && (
        <>
          {onAddField != null && (
            <Menu.Item itemKey="addField" onClick={onAddField}>
              <Icon.Add />
              Add field
            </Menu.Item>
          )}
          {extraMenuItems}
          {canRename && <Base.RenameItem onClick={() => onRename(keys[0])} />}
          {onEnable != null && (
            <Menu.Item itemKey="enable" onClick={onEnable}>
              <Icon.Enable />
              Enable
            </Menu.Item>
          )}
          {onDisable != null && (
            <Menu.Item itemKey="disable" onClick={onDisable}>
              <Icon.Disable />
              Disable
            </Menu.Item>
          )}
          {canDuplicate && (
            <Menu.Item itemKey="duplicate" onClick={() => onDuplicate?.(keys)}>
              <Icon.Copy />
              Duplicate
            </Menu.Item>
          )}
        </>
      )}
      {canAct && copyMenuItems}
      {tareChannels != null && <TareItem channels={tareChannels} />}
      {!isPreview && canAct && (
        <>
          <Menu.Divider />
          {(onRemove != null || deleteMenuItem != null) && (
            <>
              {onRemove != null && <Base.RemoveItem onClick={() => onRemove(keys)} />}
              {deleteMenuItem}
              <Menu.Divider />
            </>
          )}
        </>
      )}
      <Base.ReloadConsoleItem />
    </Base.Menu>
  );
};

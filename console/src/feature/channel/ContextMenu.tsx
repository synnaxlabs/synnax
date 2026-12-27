// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, impact } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Access, Channel as PChannel } from "@synnaxlabs/pluto";
import type { ReactElement, ReactNode } from "react";

import { Channel } from "@/platform/channel";
import { ContextMenu as Base } from "@/platform/context-menu";
import { Core } from "@/platform/core";
import { Impact } from "@/platform/impact";
import { Link } from "@/platform/link";
import { Panel } from "@/platform/panel";
import { Tree } from "@/platform/tree";

/** An item of the channel menu that a surface can replace with its own. */
export type MenuItemKey = "open" | "openCalculated";

export interface ContextMenuProps {
  /** The keys of the channels the menu acts on. */
  keys: channel.Key[];
  /** Items the surface puts first, such as the actions of a search result. */
  primaryMenuItems?: ReactNode;
  /** Items the menu leaves out because the primary items of the surface do the same. */
  replacedItems?: readonly MenuItemKey[];
  /** Edits the name of the channel. Without it, Rename is absent. */
  onRename?: (record: channel.Channel) => void;
  /** Items the surface adds after Rename, such as Group selection in a tree. */
  editMenuItems?: ReactNode;
  /** Items the surface adds among the copy and link items. */
  extraMenuItems?: ReactNode;
}

const toResource = Tree.toResource("channel");

const retrieve: Tree.Retrieve = async (client, key) =>
  (await client.channels.retrieve(Number(key))).payload;

const NO_ITEMS: readonly MenuItemKey[] = [];

/** The menu for channels, wherever a channel shows. */
export const ContextMenu = ({
  keys,
  primaryMenuItems,
  replacedItems = NO_ITEMS,
  onRename,
  editMenuItems,
  extraMenuItems,
}: ContextMenuProps): ReactElement => {
  const channels =
    PChannel.useResultMultiple({ where: { key: { in: keys } } }).data ?? [];
  const ids = channel.resourceID(keys);
  const canUpdate = Access.useUpdateGranted(ids);
  const canDelete = Access.useDeleteGranted(ids);
  const { rename } = Tree.useMenuCommands();
  const handleLink = Core.useCopyLinkToClipboard();
  const openCalculated = Channel.useCalculatedModal();
  const openInProject = Panel.useOpenInProject();
  const canOpenTab = Panel.useCanOpenTab() === true;
  const openDelete = Impact.useDialog();
  // A click on empty space, or channels that still load, leave nothing to act on.
  if (channels.length === 0)
    return (
      <Base.Menu>
        <Base.ReloadConsoleItem />
      </Base.Menu>
    );
  const single = channels.length === 1 ? channels[0] : null;
  return (
    <Base.Menu>
      {primaryMenuItems}
      {single != null && canOpenTab && !replacedItems.includes("open") && (
        <Menu.Item
          itemKey="open"
          onClick={() =>
            openInProject({
              resource: channel.resourceID(single.key),
              project: single.project,
            })
          }
        >
          <Icon.Details />
          Open
        </Menu.Item>
      )}
      <Menu.Divider />
      {canUpdate &&
        single != null &&
        channel.isCalculationReadable(single.payload) &&
        !replacedItems.includes("openCalculated") && (
          <Menu.Item
            itemKey="openCalculated"
            onClick={() => openCalculated({ channelKey: single.key })}
          >
            <Icon.Edit />
            Edit calculation
          </Menu.Item>
        )}
      <Menu.Divider />
      {canUpdate && (
        <>
          {single != null && onRename != null && !single.builtin && (
            <Base.RenameItem onClick={() => onRename(single)} shortcut={rename} />
          )}
          {editMenuItems}
        </>
      )}
      <Menu.Divider />
      <Tree.CopyContextMenuItem resources={channels.map(toResource)} />
      {single != null && (
        <>
          <Link.CopyContextMenuItem
            onClick={() =>
              handleLink({
                name: single.name,
                resourceID: channel.resourceID(single.key),
              })
            }
          />
          <Tree.CopyJSONContextMenuItem
            resource={toResource(single)}
            retrieve={retrieve}
          />
        </>
      )}
      {extraMenuItems}
      <Menu.Divider />
      {canDelete && (
        <Base.DeleteItem
          onClick={() =>
            void openDelete({
              change: impact.deleteChannels(keys),
              names: channels.map((ch) => ch.name),
            })
          }
        />
      )}
      <Menu.Divider />
      <Base.ReloadConsoleItem />
    </Base.Menu>
  );
};

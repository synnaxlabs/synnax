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
import { Status } from "@synnaxlabs/lyra/status";
import { Access, Channel as PChannel } from "@synnaxlabs/pluto";
import type { ReactElement, ReactNode } from "react";

import { Copy } from "@/feature/channel/Copy";
import { PlotItems } from "@/feature/channel/PlotItems";
import { Channel } from "@/platform/channel";
import { ContextMenu as Base } from "@/platform/context-menu";
import { Device } from "@/platform/device";
import { Framer } from "@/platform/framer";
import { Handle } from "@/platform/handle";
import { Impact } from "@/platform/impact";
import { Modals } from "@/platform/modals";
import { Panel } from "@/platform/panel";
import { Retention } from "@/platform/retention";
import { Tree } from "@/platform/tree";

/** An item of the channel menu that a surface can replace with its own. */
export type MenuItemKey = "open" | "openCalculated" | "plot" | "rename";

export interface ContextMenuProps {
  /** The keys of the channels the menu acts on. */
  keys: channel.Key[];
  /** Items the surface puts first, such as the actions of a search result. */
  primaryMenuItems?: ReactNode;
  /** Items the menu leaves out because the primary items of the surface do the same. */
  replacedItems?: readonly MenuItemKey[];
  /** Edits the name of the channel in place, in a surface with its own edit. */
  onRename?: (record: channel.Channel) => void;
  /** Edits the name the menu opened over. Without either, Rename opens a dialog. */
  editName?: Menu.EditName;
  /** Downloads channels to a file of the name. Without it, the download form opens. */
  onDownload?: PChannel.MenuProps["onDownload"];
  /** Items the surface adds after Rename, such as Move to new folder in a tree. */
  editMenuItems?: ReactNode;
  /** Items the surface adds among the copy and link items. */
  extraMenuItems?: ReactNode;
}

const NO_ITEMS: readonly MenuItemKey[] = [];

/** The menu for channels, wherever a channel shows. */
export const ContextMenu = ({
  keys,
  primaryMenuItems,
  replacedItems = NO_ITEMS,
  onRename,
  editName,
  onDownload,
  editMenuItems,
  extraMenuItems,
}: ContextMenuProps): ReactElement => {
  const { data = [] } = PChannel.useResultMultiple({
    where: { key: { in: keys } },
    includePath: true,
  });
  // The Core answers in its own order, and a copy or a plot follows that of the keys.
  const places = new Map(keys.map((key, i) => [key, i]));
  const placeOf = ({ key }: channel.Channel): number => places.get(key) ?? keys.length;
  const channels = data.toSorted((a, b) => placeOf(a) - placeOf(b));
  const ids = channel.resourceID(keys);
  const canUpdate = Access.useUpdateGranted(ids);
  const canDelete = Access.useDeleteGranted(ids);
  const { rename: renameCommand } = Tree.useMenuCommands();
  const openCalculated = Channel.useCalculatedModal();
  const openInProject = Panel.useOpenInProject();
  const canOpenTab = Panel.useCanOpenTab() === true;
  const plan = Impact.useDialog();
  const { updateAsync: renameChannel } = Impact.useRenameChannel();
  const rename = Modals.useEditName("Channel", editName);
  const handleError = Status.useErrorHandler();
  const handleRename = (ch: channel.Channel) => {
    if (onRename != null) return onRename(ch);
    const shown = channel.displayName(ch);
    handleError(
      () => rename(shown, (name) => renameChannel({ key: ch.key, name })),
      `Failed to rename ${shown}`,
    );
  };
  const openDownload = Framer.useDownloadModal();
  // A click on empty space, or channels that still load or are deleted, leave only the
  // items of the surface.
  if (channels.length === 0)
    return (
      <Base.Menu>
        {primaryMenuItems}
        <Menu.Divider />
        <Base.ReloadConsoleItem />
      </Base.Menu>
    );
  const single = channels.length === 1 ? channels[0] : null;
  // The Core keeps its own channels in place.
  const movable = channels.filter(({ builtin }) => !builtin);
  const downloadable = channels.filter(Framer.isDownloadable);
  const stored = channels.filter(({ virtual }) => !virtual);
  const handleDownload = () => {
    const download = {
      channels: downloadable.map(({ key }) => key),
      name:
        downloadable.length === 1
          ? channel.displayName(downloadable[0])
          : `${downloadable.length} channels`,
    };
    if (onDownload != null) return onDownload(download);
    openDownload({ ...download, icon: <Icon.Channel /> });
  };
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
      <PlotItems channels={channels} newHidden={replacedItems.includes("plot")} />
      <Menu.Divider />
      {canUpdate && (
        <>
          {single != null &&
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
          {single != null && !single.builtin && !replacedItems.includes("rename") && (
            <Base.RenameItem
              onClick={() => handleRename(single)}
              shortcut={renameCommand}
            />
          )}
          {single != null && !single.builtin && (
            <Handle.ChangeMenuItem
              id={channel.resourceID(single.key)}
              changeOf={(handle) => impact.editChannel(single.key, { handle })}
            />
          )}
          {movable.length > 0 && <Channel.MoveToFolder channels={movable} />}
          <Impact.MoveToTierItem ids={ids} />
          <Device.ChangeSourceMenuItem keys={keys} />
          {editMenuItems}
        </>
      )}
      <Menu.Divider />
      <Copy channels={channels} />
      {downloadable.length > 0 && (
        <Menu.Item itemKey="download" onClick={handleDownload}>
          <Icon.DownloadData />
          Download data
        </Menu.Item>
      )}
      {single != null && stored.length > 0 && (
        <Retention.RuleMenuItem
          id={channel.resourceID(single.key)}
          name={channel.displayName(single)}
        />
      )}
      {stored.length > 0 && (
        <Framer.DeleteDataMenuItem channels={stored.map(({ key }) => key)} />
      )}
      {extraMenuItems}
      <Menu.Divider />
      {canDelete && (
        <Base.DeleteItem
          onClick={() =>
            void plan({
              change: impact.deleteChannels(keys),
              names: channels.map(channel.displayName),
            })
          }
        />
      )}
      <Menu.Divider />
      <Base.ReloadConsoleItem />
    </Base.Menu>
  );
};

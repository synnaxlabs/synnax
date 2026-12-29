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
import { DataType, TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import type { ReactElement, ReactNode } from "react";

import { Copy } from "@/feature/channel/Copy";
import { PlotItems } from "@/feature/channel/PlotItems";
import { Channel } from "@/platform/channel";
import { ContextMenu as Base } from "@/platform/context-menu";
import { Device } from "@/platform/device";
import { Framer } from "@/platform/framer";
import { Impact } from "@/platform/impact";
import { Panel } from "@/platform/panel";
import { Retention } from "@/platform/retention";
import { Tree } from "@/platform/tree";

/** An item of the channel menu that a surface can replace with its own. */
export type MenuItemKey = "open" | "openCalculated" | "plot";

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

/** What the download starts from. The user sets the times in its dialog. */
const DOWNLOAD_SPAN = TimeSpan.HOUR;

/** @returns whether a file can hold the samples of the channel. */
const isDownloadable = ({ virtual, calculated, dataType }: channel.Channel): boolean =>
  (!virtual || calculated) && !dataType.equals(DataType.VIDEO);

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
  const { data = [] } = PChannel.useResultMultiple({
    where: { key: { in: keys } },
    includePath: true,
    includeUses: true,
  });
  // The Core answers in its own order, and a copy or a plot follows that of the keys.
  const places = new Map(keys.map((key, i) => [key, i]));
  const placeOf = ({ key }: channel.Channel): number => places.get(key) ?? keys.length;
  const channels = data.toSorted((a, b) => placeOf(a) - placeOf(b));
  const ids = channel.resourceID(keys);
  const canUpdate = Access.useUpdateGranted(ids);
  const canDelete = Access.useDeleteGranted(ids);
  const { rename } = Tree.useMenuCommands();
  const openCalculated = Channel.useCalculatedModal();
  const openInProject = Panel.useOpenInProject();
  const canOpenTab = Panel.useCanOpenTab() === true;
  const openDelete = Impact.useDialog();
  const openDownload = Framer.useDownloadModal();
  // A click on empty space, or channels that still load, leave nothing to act on.
  if (channels.length === 0)
    return (
      <Base.Menu>
        <Base.ReloadConsoleItem />
      </Base.Menu>
    );
  const single = channels.length === 1 ? channels[0] : null;
  // The Core keeps its own channels in place.
  const movable = channels.filter(({ builtin }) => !builtin);
  const downloadable = channels.filter(isDownloadable);
  const stored = channels.filter(({ virtual }) => !virtual);
  const handleDownload = (): void => {
    const now = TimeStamp.now();
    openDownload({
      timeRanges: [new TimeRange(now.sub(DOWNLOAD_SPAN), now)],
      channels: downloadable.map(({ key }) => key),
      name: single?.name ?? `${downloadable.length} channels`,
      icon: <Icon.Channel />,
    });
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
          {single != null && onRename != null && !single.builtin && (
            <Base.RenameItem onClick={() => onRename(single)} shortcut={rename} />
          )}
          {movable.length > 0 && <Channel.MoveToFolder channels={movable} />}
          <Device.ChangePortMenuItem channels={channels} />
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
          name={single.name}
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

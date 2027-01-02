// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/channel/explorer/Heading.css";

import type { channel, resource } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Header } from "@synnaxlabs/lyra/header";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Task } from "@synnaxlabs/pluto";
import pluralize from "pluralize";
import type { ReactElement } from "react";

import {
  type EntryKey,
  type Heading as HeadingEntry,
  isHeadingKey,
} from "@/feature/channel/explorer/groups";
import { Size } from "@/feature/channel/explorer/Measure";
import { ContextMenu } from "@/platform/context-menu";
import { CSS } from "@/platform/css";
import { Framer } from "@/platform/framer";
import { Task as PlatformTask } from "@/platform/task";
import { Tree } from "@/platform/tree";
import { View } from "@/platform/view";

const B = "channel-heading";

interface RecordProps {
  record: resource.Resource;
}

const TaskIcon = ({ record }: RecordProps): ReactElement => {
  const { getIcon } = PlatformTask.useRegistry();
  const { data } = Task.useResult({ key: record.id.key });
  return getIcon(data?.type ?? "");
};

const RecordIcon = ({ record }: RecordProps): ReactElement | undefined => {
  const Item = Tree.useItems()[record.id.type] ?? Tree.DefaultItem;
  if (record.id.type === "group") return <Icon.Group />;
  if (record.id.type === "task") return <TaskIcon record={record} />;
  return Item.icon(record);
};

/** Opens the record of a group, such as its task. */
const Open = ({ record }: RecordProps): ReactElement | null => {
  const Item = Tree.useItems()[record.id.type] ?? Tree.DefaultItem;
  if (record.id.type === "group" || !Item.selectable) return null;
  return (
    <Item.OnSelect>
      {(open) => (
        <Button.Button
          variant="text"
          size="small"
          textColor={9}
          tooltip={`Open ${record.name}`}
          tooltipLocation="left"
          onClick={() => open(record)}
        >
          <Icon.Details />
        </Button.Button>
      )}
    </Item.OnSelect>
  );
};

interface HeadingProps {
  itemKey: string;
  /** Where the heading sits in the list, in pixels. */
  translate?: number;
  onOpenChange: (key: string, open: boolean) => void;
}

/**
 * The heading of a group. A click opens or closes the group. It spans the lines of its
 * group, so it stays in view until the last of them scrolls past.
 */
export const Heading = ({
  itemKey,
  translate = 0,
  onOpenChange,
}: HeadingProps): ReactElement | null => {
  const heading = List.useItem<string, HeadingEntry>(itemKey);
  const { itemHeight = 0 } = List.useData();
  if (heading == null) return null;
  const { id, key, name, project, lines, size, open } = heading;
  const { length: count } = lines;
  const record = id == null ? undefined : { id, key, name };
  const height = itemHeight * (open ? count + 1 : 1);
  return (
    <div className={CSS.BE(B, "group")} style={{ top: translate, height }}>
      <div className={CSS.cls(CSS.B(B), Menu.CONTEXT_TARGET)} data-menu-key={key}>
        <Header.Group
          size="large"
          open={open}
          onOpenChange={(next) => onOpenChange(key, next)}
          actions={
            <>
              {record != null && <Open record={record} />}
              {size != null && <Size size={size} weight={500} />}
            </>
          }
        >
          <span className={CSS.BE(B, "icon")}>
            {record == null ? <Icon.Group color={8} /> : <RecordIcon record={record} />}
          </span>
          <span className={CSS.BE(B, "name")}>{name}</span>
          {project != null && (
            <Text.Text level="small" color={9}>
              {project}
            </Text.Text>
          )}
          <Text.Text level="tiny" color={9}>
            {count}
          </Text.Text>
        </Header.Group>
      </div>
    </div>
  );
};

interface OpenItemProps extends RecordProps {
  kind: string;
}

const OpenItem = ({ record, kind }: OpenItemProps): ReactElement | null => {
  const Item = Tree.useItems()[record.id.type] ?? Tree.DefaultItem;
  if (!Item.selectable) return null;
  return (
    <Item.OnSelect>
      {(open) => (
        <Menu.Item itemKey="open" onClick={() => open(record)}>
          <Icon.Details />
          Open {kind}
        </Menu.Item>
      )}
    </Item.OnSelect>
  );
};

const KIND_ICONS: Partial<Record<resource.Type, Icon.ReactElement>> = {
  group: <Icon.Group />,
  device: <Icon.Device />,
  task: <Icon.Task />,
};

interface DownloadItemProps extends Pick<HeadingEntry, "id" | "name"> {
  channels: channel.Key[];
}

const DownloadItem = ({ id, name, channels }: DownloadItemProps): ReactElement => (
  // A group of the rest, such as "No folder", has no record to name the file after.
  <Framer.DownloadDataMenuItem
    channels={channels}
    name={id == null ? pluralize("channel", channels.length, true) : name}
    icon={(id != null && KIND_ICONS[id.type]) || <Icon.Channel />}
  />
);

export interface HeadingMenuProps {
  itemKey: string;
  /** Opens or closes every group. Absent while a search shows them all open. */
  onOpenAll?: (open: boolean) => void;
}

/** The menu of a group. It selects or downloads the channels that the group lists. */
export const HeadingMenu = ({ itemKey, onOpenAll }: HeadingMenuProps): ReactElement => {
  const heading = List.useItem<string, HeadingEntry>(itemKey);
  const { setSelected } = Select.useContext<EntryKey>();
  const selected = Select.useSelected<EntryKey>();
  if (heading == null)
    return (
      <ContextMenu.Menu>
        <ContextMenu.ReloadConsoleItem />
      </ContextMenu.Menu>
    );
  const { id, key, name, lines } = heading;
  const keys = lines.map((line) => line.key);
  const downloadable = lines.flatMap(({ channel }) =>
    Framer.isDownloadable(channel) ? channel.key : [],
  );
  const inGroup = new Set(keys);
  const others = selected.filter((line) => !inGroup.has(line));
  const all = selected.length - others.length === lines.length;
  return (
    <ContextMenu.Menu>
      {id != null && id.type !== "group" && (
        <OpenItem
          record={{ id, key, name }}
          kind={id.type === "task" ? "task" : "device"}
        />
      )}
      <Menu.Divider />
      <Menu.Item
        itemKey="select"
        onClick={() => setSelected(all ? others : [...others, ...keys])}
      >
        <Icon.Channel />
        {`${all ? "Deselect" : "Select"} ${pluralize("channel", lines.length, true)}`}
      </Menu.Item>
      <View.SelectAllItem />
      {downloadable.length > 0 && (
        <DownloadItem id={id} name={name} channels={downloadable} />
      )}
      <Menu.Divider />
      {onOpenAll != null && (
        <>
          <Menu.Item itemKey="expandAll" onClick={() => onOpenAll(true)}>
            <Icon.Caret.Down />
            Expand all
          </Menu.Item>
          <Menu.Item itemKey="collapseAll" onClick={() => onOpenAll(false)}>
            <Icon.Caret.Right />
            Collapse all
          </Menu.Item>
        </>
      )}
      <Menu.Divider />
      <ContextMenu.ReloadConsoleItem />
    </ContextMenu.Menu>
  );
};

interface PinnedProps extends Pick<HeadingProps, "onOpenChange"> {}

/**
 * The heading of the first group on screen once its own place has scrolled away. The
 * list draws only what is near the screen, so it no longer draws that heading.
 */
export const Pinned = ({ onOpenChange }: PinnedProps): ReactElement | null => {
  const { data, items, itemHeight = 0 } = List.useData<EntryKey>();
  const [first] = items;
  if (first == null || isHeadingKey(first.key)) return null;
  const index = data.slice(0, first.index).findLastIndex(isHeadingKey);
  const key = data.at(index);
  if (index === -1 || key == null || !isHeadingKey(key)) return null;
  return (
    <div className={CSS.BE(B, "pinned")}>
      <Heading
        itemKey={key}
        translate={index * itemHeight}
        onOpenChange={onOpenChange}
      />
    </div>
  );
};

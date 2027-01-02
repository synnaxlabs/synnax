// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import type { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import type { Haul } from "@synnaxlabs/lyra/haul";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Note } from "@synnaxlabs/lyra/note";
import { Select } from "@synnaxlabs/lyra/select";
import type { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { array, deep, map } from "@synnaxlabs/x";
import {
  type PropsWithChildren,
  type ReactElement,
  type ReactNode,
  type UIEvent,
  useRef,
} from "react";

import { ContextMenu as PlatformContextMenu } from "@/platform/context-menu";
import { CSS } from "@/platform/css";
import { ChannelReadsContext, useChannelReads } from "@/platform/task/channelReads";
import { MoveChannels, type MoveChannelsProps } from "@/platform/task/MoveChannels";
import { channelIn, type NamedEntry, nameFieldsOf } from "@/platform/task/nameFields";
import { TareItem } from "@/platform/task/TareItem";
import type { Channel } from "@/platform/task/types";
import { useIsPreview } from "@/platform/task/useIsPreview";

export interface ContextMenuItemProps<C extends Channel> extends Pick<
  Menu.ContextMenuMenuProps,
  "keys" | "target"
> {
  channels: C[];
}

interface ContextMenuProps<C extends Channel>
  extends
    Pick<Form.UseFieldListReturn<C>, "data" | "remove">,
    Pick<Menu.ContextMenuMenuProps, "keys" | "target"> {
  onDuplicate?: (channels: C[], keys: string[]) => void;
  onSelect: (keys: string[]) => void;
  /** The list's float read channels can tare while the task runs. */
  tareable?: boolean;
  /**
   * The names of the entries are not those of new channels, as the names of Sparkplug
   * tags are not, so no folder applies to them.
   */
  foreignNames?: boolean;
  path: deep.Path<C[]>;
  contextMenuItems?: Component.RenderProp<ContextMenuItemProps<C>>;
}

/** @returns the Synnax channel a read channel binds, or 0 for any other channel. */
const boundChannel = (c: Channel): channel.Key =>
  "channel" in c && typeof c.channel === "number" ? c.channel : 0;

const ContextMenu = <C extends Channel>({
  keys,
  target,
  onDuplicate,
  onSelect,
  tareable = false,
  foreignNames = false,
  path,
  remove,
  contextMenuItems,
}: ContextMenuProps<C>) => {
  const isPreview = useIsPreview();
  const handleRemove = () => onSelect(array.toArray(remove(keys)[0]));
  const { get, set, batch } = Form.useContext();
  const channels = Form.useFieldValue(path).filter(({ key }) => keys.includes(key));
  const handleDuplicate = () => {
    const allChannels = get(path).value;
    onDuplicate?.(allChannels, keys);
  };
  const isEnabled = (c: C) => !c.disabled;
  const setEnabled = (key: string, enabled: boolean) =>
    set(deep.widen<Channel[]>(path)[key].disabled, !enabled);
  const handleDisable = () => keys.forEach((key) => setEnabled(key, false));
  const handleEnable = () => keys.forEach((key) => setEnabled(key, true));
  const canDuplicate = onDuplicate != null && keys.length > 0;
  const canRemove = keys.length > 0;
  const canDisable = channels.some(isEnabled);
  const canEnable = channels.some((c) => !isEnabled(c));
  const named = (foreignNames ? [] : channels).flatMap((c) =>
    nameFieldsOf(c).map((field) => ({
      channel: channelIn(c, field),
      namePath: deep.widen<NamedEntry[]>(path)[c.key][field.name],
    })),
  );
  const handleRename: MoveChannelsProps["onRename"] = (inFolder) =>
    batch(() =>
      named.forEach(({ channel, namePath }) => {
        if (channel !== 0) return;
        set(namePath, inFolder(get(namePath, { optional: true })?.value ?? ""));
      }),
    );
  return (
    <PlatformContextMenu.Menu>
      {!isPreview && (
        <>
          {canDuplicate && (
            <Menu.Item itemKey="duplicate" onClick={handleDuplicate}>
              <Icon.Copy />
              Duplicate
            </Menu.Item>
          )}
          <Menu.Divider />
          {named.length > 0 && (
            <MoveChannels
              channels={named.map(({ channel }) => channel)}
              onRename={handleRename}
            />
          )}
          {contextMenuItems?.({ channels, keys, target }) ?? null}
          {canEnable && (
            <Menu.Item itemKey="enable" onClick={handleEnable}>
              <Icon.Enable />
              Enable
            </Menu.Item>
          )}
          {canDisable && (
            <Menu.Item itemKey="disable" onClick={handleDisable}>
              <Icon.Disable />
              Disable
            </Menu.Item>
          )}
        </>
      )}
      {tareable && (
        <TareItem channels={channels.filter((c) => !c.disabled).map(boundChannel)} />
      )}
      {!isPreview && (
        <>
          <Menu.Divider />
          {canRemove && <PlatformContextMenu.RemoveItem onClick={handleRemove} />}
          <Menu.Divider />
        </>
      )}
      <PlatformContextMenu.ReloadConsoleItem />
    </PlatformContextMenu.Menu>
  );
};

/** Names the fields of the rows that show no help text, for the line under the list. */
export interface RowErrors<C extends Channel> extends Pick<
  Form.RowsProps<C>,
  "rowName" | "fields" | "detailed"
> {
  /**
   * The fields that hold the channels that the rows name. Defaults to those of
   * `Task.Views.CHANNEL_FIELDS`.
   */
  channelFields?: string[];
  /**
   * The devices that the channels name. When rows on different devices have the same
   * name, the name of the device leads it: "Module 2 port0/line2".
   */
  devices?: NamedDevice[];
}

interface NamedDevice {
  key: string;
  name: string;
}

const CHANNEL_FIELDS = ["channel", "cmdChannel", "stateChannel"];

interface RowsProps<C extends Channel> extends RowErrors<C>, PropsWithChildren {
  path: deep.Path<C[]>;
}

const deviceOf = (entry: Channel): unknown => deep.get(entry, "device");

/** @returns rowName, led by the device for a name that rows on two devices share. */
const nameByDevice = <C extends Channel>(
  entries: C[],
  { rowName, devices = [] }: Pick<RowErrors<C>, "rowName" | "devices">,
): RowErrors<C>["rowName"] => {
  if (devices.length < 2) return rowName;
  const holders = new Map<string, Set<unknown>>();
  entries.forEach((entry, i) =>
    map.getOrInsert(holders, rowName(entry, i), () => new Set()).add(deviceOf(entry)),
  );
  return (entry, i) => {
    const name = rowName(entry, i);
    if ((holders.get(name)?.size ?? 0) < 2) return name;
    const key = deviceOf(entry);
    const device = devices.find((d) => d.key === key);
    return device == null ? name : `${device.name} ${name}`;
  };
};

/** Reads the channels of all rows with one request, and shows why it failed. */
const Rows = <C extends Channel>({
  path,
  channelFields = CHANNEL_FIELDS,
  rowName,
  devices,
  ...rest
}: RowsProps<C>): ReactElement => {
  const entries = Form.useFieldValue(path);
  const bound = entries.flatMap((entry) =>
    channelFields.flatMap((field) => {
      const channel = deep.get(entry, field);
      return typeof channel === "number" && channel !== 0
        ? [{ key: `${String(path)}.${entry.key}.${field}`, channel }]
        : [];
    }),
  );
  const reads = useChannelReads(bound.map(({ channel }) => channel));
  const { unread, failure } = reads;
  const statuses: Status.Crude[] =
    failure == null
      ? []
      : bound
          .filter(({ channel }) => unread.includes(channel))
          .map(({ key }) => ({ key, variant: "error", message: failure }));
  return (
    <ChannelReadsContext value={reads}>
      <Form.Rows<C>
        {...rest}
        path={path}
        rowName={nameByDevice(entries, { rowName, devices })}
        statuses={statuses}
      />
    </ChannelReadsContext>
  );
};

export interface ChannelListItemProps extends List.ItemProps<string> {
  /** The item shows a tare button for a float channel. */
  tareable?: boolean;
}

export interface ChannelListProps<C extends Channel>
  extends
    Omit<ContextMenuProps<C>, "keys" | "target">,
    Pick<
      Flex.BoxProps,
      "onDragOver" | "onDrop" | "onDragEnter" | "onDragLeave" | "grow" | "style"
    >,
    Pick<Haul.UseDropTargetReturn, "data-droppable" | "data-drag-over"> {
  emptyContent: ReactElement;
  header: ReactNode;
  /** Shows the first error of the rows' fields in a line under the list. */
  rowErrors?: RowErrors<C>;
  /** Pinned below the list; a create action in the list's own idiom. */
  footer?: ReactNode;
  listItem: Component.RenderProp<ChannelListItemProps>;
  selected: string[];
  /**
   * Whether items select only through their checkbox or a modifier click. The selection
   * can then be empty.
   */
  checkable?: boolean;
  /** The columns items line up on. The list then shows their headings. */
  columns?: List.Column[];
  /**
   * Shown in place of the items, such as the channels by port. A right click on an
   * element with `Menu.CONTEXT_TARGET` and a channel key in `data-menu-key` opens that
   * channel's menu.
   */
  ports?: ReactNode;
}

export const ChannelList = <C extends Channel>({
  listItem,
  emptyContent,
  header,
  footer,
  onDragOver,
  onDrop,
  onDragEnter,
  onDragLeave,
  "data-droppable": droppable,
  "data-drag-over": dragOver,
  selected,
  grow,
  style,
  checkable = false,
  columns,
  ports,
  rowErrors,
  ...rest
}: ChannelListProps<C>) => {
  const { onSelect, path, data, tareable = false } = rest;
  const { status } = Form.useFieldState(path);
  Form.useStatusDisplay(path);
  const handleChange = (keys: string[]) => onSelect(keys);
  const menuProps = Menu.useContextMenu();
  const headingsRef = useRef<HTMLDivElement>(null);
  const handleScroll = (e: UIEvent<HTMLDivElement>) => {
    if (headingsRef.current != null)
      headingsRef.current.scrollLeft = e.currentTarget.scrollLeft;
  };
  const list = (
    <Flex.Box
      className={CSS.B("channel-list")}
      empty
      grow={grow}
      style={style}
      onDragEnter={onDragEnter}
      onDragLeave={onDragLeave}
      data-droppable={droppable}
      data-drag-over={dragOver}
    >
      <Menu.ContextMenu
        {...menuProps}
        menu={(p) => <ContextMenu {...p} {...rest} />}
        onDragOver={onDragOver}
        onDrop={onDrop}
      >
        {/* A header element that names a channel by data-menu-key opens its menu. */}
        <Flex.Box
          y
          empty
          className={menuProps.className}
          onContextMenu={menuProps.open}
        >
          {header}
          {ports == null && columns != null && (
            <List.Headings ref={headingsRef} checkable={checkable} />
          )}
        </Flex.Box>
        {ports != null ? (
          <Flex.Box
            y
            grow
            empty
            className={menuProps.className}
            onContextMenu={menuProps.open}
          >
            {ports}
          </Flex.Box>
        ) : (
          <Select.Frame<string, C>
            multiple
            data={data}
            value={selected}
            onChange={handleChange}
            replaceOnSingle={!checkable}
            allowNone={checkable}
            autoSelectOnNone={!checkable}
          >
            <List.Scroll
              full="y"
              onDragOver={onDragOver}
              onDrop={onDrop}
              className={menuProps.className}
              onContextMenu={menuProps.open}
              onScroll={handleScroll}
            >
              <List.Items<string, C> emptyContent={emptyContent}>
                {tareable ? (p) => listItem({ ...p, tareable }) : listItem}
              </List.Items>
            </List.Scroll>
          </Select.Frame>
        )}
      </Menu.ContextMenu>
      {status.variant !== "success" && (
        <Note.Note
          variant={status.variant}
          className={CSS.BE("channel-list", "status")}
        >
          <Text.Text level="small">{status.message}</Text.Text>
        </Note.Note>
      )}
      {rowErrors != null && (
        <Form.RowErrorLine className={CSS.BE("channel-list", "errors")} />
      )}
      {footer}
    </Flex.Box>
  );
  const content =
    rowErrors == null ? (
      list
    ) : (
      <Rows<C> path={path} {...rowErrors}>
        {list}
      </Rows>
    );
  if (columns == null) return content;
  return <List.Columns columns={columns}>{content}</List.Columns>;
};

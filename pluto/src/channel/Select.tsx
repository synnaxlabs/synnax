// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/channel/Select.css";

import type { channel } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import type { Haul } from "@synnaxlabs/lyra/haul";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import type { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import type { ReactElement, ReactNode } from "react";

import { DELETED_TEXT, useDeleted } from "@/channel/Deleted";
import { Folder } from "@/channel/Folder";
import { HaulPreview } from "@/channel/HaulPreview";
import { MatchedPoint } from "@/channel/MatchedPoint";
import { useMenu } from "@/channel/menu";
import { type ListQuery, useList, type UseListReturn } from "@/channel/queries";
import { resolveIcon } from "@/channel/resolveIcon";
import { HAUL_TYPE } from "@/channel/types";
import { CSS } from "@/css";
import type { Flux } from "@/flux";

interface ListItemProps extends List.ItemRenderProps<channel.Key> {
  /** The search term that the list answers. */
  term: string;
  renderItemEnd?: (channel: channel.Channel) => ReactNode;
}

const ListItem = ({
  itemKey,
  term,
  renderItemEnd,
  ...rest
}: ListItemProps): ReactElement | null => {
  const item = List.useItem<channel.Key, channel.Channel>(itemKey);
  const Icon = resolveIcon(item?.payload);
  return (
    <Select.Item itemKey={itemKey} {...rest}>
      <Icon />
      <Select.ItemName itemKey={itemKey} className={CSS.BE("channel", "name")}>
        {item?.name}
      </Select.ItemName>
      {item != null && (
        <MatchedPoint channel={item} term={term}>
          <Folder channel={item} />
        </MatchedPoint>
      )}
      {item != null && renderItemEnd?.(item)}
    </Select.Item>
  );
};

export interface SelectMultipleProps
  extends
    Omit<
      Select.MultipleProps<channel.Key, channel.Channel | undefined>,
      "resourceName" | "data" | "getItem" | "subscribe" | "children"
    >,
    Omit<Flux.UseListParams<ListQuery, channel.Channel>, "name"> {}

const isChannel = (entry: unknown): entry is channel.Channel =>
  entry != null && typeof entry === "object" && "payload" in entry;

// A selection with no channel, such as a fixed item, shows the select's own icon.
const renderTriggerIcon = (entry: unknown): Icon.ReactElement | undefined => {
  if (!isChannel(entry)) return undefined;
  const Resolved = resolveIcon(entry.payload);
  return <Resolved />;
};

const renderTriggerFolder = (entry: unknown): ReactNode =>
  isChannel(entry) ? <Folder channel={entry} /> : undefined;

/**
 * @returns the status that a select shows. A null query asks for no channels, so the
 * select shows its empty content and no failure.
 */
const shownStatus = <S,>(
  query: ListQuery | null | undefined,
  status: S,
): S | undefined => (query === null ? undefined : status);

const toListQuery = (query: ListQuery | null | undefined): ListQuery | null =>
  query === null ? null : { ...query, includePath: true, byPoint: true };

const renderHaulPreview = (entry: unknown): ReactNode =>
  isChannel(entry) ? <HaulPreview channel={entry.payload} /> : undefined;

const TRIGGER_CLASS = CSS.BE("channel", "trigger");

// A caller's trigger props add to the defaults, so the trigger keeps its icon and mark.
// A dropped channel that the cache cannot match stays droppable.
const withDefaults = <P extends { className?: string }>(
  matches: UseListReturn["matches"],
  props?: P,
) => ({
  renderIcon: renderTriggerIcon,
  renderHaulPreview,
  canDropItem: ({ key }: Haul.Item) => matches(key as channel.Key) !== false,
  ...props,
  className: CSS.cls(TRIGGER_CLASS, props?.className),
});

// The menu of a channel, for the options of a select and for its chosen channels.
const useChannelMenu = (): Menu.ContextMenuProps["menu"] => {
  const menu = useMenu();
  if (menu == null) return undefined;
  return ({ keys, editName }) => menu({ keys: keys.map(Number), editName });
};

const ChannelTag = (props: Select.MultipleTagProps<channel.Key>): ReactElement => {
  const deleted = useDeleted(props.itemKey);
  return <Select.MultipleTag {...props} missing={deleted ? DELETED_TEXT : undefined} />;
};

const channelTag = Component.renderProp(ChannelTag);

export const SelectMultiple = ({
  query,
  filter,
  triggerProps,
  ...rest
}: SelectMultipleProps): ReactElement => {
  const menu = useChannelMenu();
  const { data, getItem, subscribe, status, more, search, searchTerm, matches } =
    useList({
      query: toListQuery(query),
      filter,
    });
  return (
    <Select.Multiple<channel.Key, channel.Channel | undefined>
      haulType={HAUL_TYPE}
      onFetchMore={more}
      onSearch={search}
      status={shownStatus(query, status)}
      icon={<Icon.Channel />}
      triggerProps={{ menu, ...withDefaults(matches, triggerProps) }}
      menu={menu}
      closeOnMenuItem
      renderTag={channelTag}
      {...rest}
      resourceName="channel"
      data={data}
      getItem={getItem}
      subscribe={subscribe}
    >
      {({ key, ...p }) => <ListItem key={key} {...p} term={searchTerm} />}
    </Select.Multiple>
  );
};

export interface SelectSingleProps
  extends
    Omit<
      Select.SingleProps<channel.Key, channel.Channel | undefined>,
      "data" | "getItem" | "subscribe" | "children" | "resourceName"
    >,
    Omit<Flux.UseListParams<ListQuery, channel.Channel>, "name"> {
  /** Renders what follows the name and the folder of a channel in the list. */
  renderItemEnd?: (channel: channel.Channel) => ReactNode;
}

export const SelectSingle = ({
  query,
  filter,
  triggerProps,
  renderItemEnd,
  ...rest
}: SelectSingleProps): ReactElement => {
  const deleted = useDeleted(rest.value ?? 0);
  const menu = useChannelMenu();
  const { data, getItem, subscribe, status, more, search, searchTerm, matches } =
    useList({
      query: toListQuery(query),
      filter,
    });
  return (
    <Select.Single<channel.Key, channel.Channel | undefined>
      onFetchMore={more}
      onSearch={search}
      status={shownStatus(query, status)}
      haulType={HAUL_TYPE}
      icon={<Icon.Channel />}
      triggerProps={{
        menu,
        renderEndContent: renderTriggerFolder,
        ...withDefaults(matches, triggerProps),
        ...(deleted && { placeholder: DELETED_TEXT }),
      }}
      menu={menu}
      closeOnMenuItem
      {...rest}
      data={data}
      getItem={getItem}
      subscribe={subscribe}
      resourceName="channel"
    >
      {({ key, ...p }) => (
        <ListItem key={key} {...p} term={searchTerm} renderItemEnd={renderItemEnd} />
      )}
    </Select.Single>
  );
};

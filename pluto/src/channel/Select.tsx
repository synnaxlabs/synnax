// Copyright 2026 Synnax Labs, Inc.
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
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement, ReactNode } from "react";

import { DELETED_TEXT, useDeleted } from "@/channel/Deleted";
import { Folder } from "@/channel/Folder";
import { HaulPreview } from "@/channel/HaulPreview";
import {
  type ListQuery,
  useList,
  type UseListReturn,
  useResult,
  useResultMultiple,
} from "@/channel/queries";
import { resolveIcon } from "@/channel/resolveIcon";
import { HAUL_TYPE } from "@/channel/types";
import { CSS } from "@/css";
import type { Flux } from "@/flux";

/** Joins channels that stand for one thing into one line of the list. */
export interface Grouping {
  /** The group of a channel, or undefined for a channel that has its own line. */
  of: (ch: channel.Channel) => string | undefined;
  /** The text after the name of a line that stands for the channels. */
  detail: (channels: channel.Channel[]) => string;
}

interface Lines {
  data: channel.Key[];
  details: Map<channel.Key, string>;
}

// The first channel of a group stands for it. A selected one goes before the rest, so
// that its line shows as selected.
const toLines = (
  channels: channel.Channel[],
  selected: channel.Key[],
  { of, detail }: Grouping,
): Lines => {
  const groups = new Map<string, channel.Channel[]>();
  channels.forEach((ch) => {
    const group = of(ch);
    if (group != null) groups.set(group, [...(groups.get(group) ?? []), ch]);
  });
  const details = new Map<channel.Key, string>();
  groups.forEach((group) => {
    const first = group.find(({ key }) => selected.includes(key)) ?? group[0];
    details.set(first.key, detail(group));
  });
  const data = channels.flatMap((ch) =>
    of(ch) == null || details.has(ch.key) ? [ch.key] : [],
  );
  return { data, details };
};

interface ListItemProps extends List.ItemRenderProps<channel.Key> {
  detail?: string;
}

const ListItem = ({ itemKey, detail, ...rest }: ListItemProps): ReactElement | null => {
  const item = List.useItem<channel.Key, channel.Channel>(itemKey);
  const Icon = resolveIcon(item?.payload);
  return (
    <Select.Item itemKey={itemKey} {...rest}>
      <Icon />
      <Text.Text el="span" overflow="fade" className={CSS.BE("channel", "name")}>
        {item?.name}
      </Text.Text>
      {detail == null ? (
        item != null && <Folder channel={item} />
      ) : (
        <Text.Text
          level="small"
          color={9}
          overflow="fade"
          className={CSS.BE("channel", "folder")}
        >
          {detail}
        </Text.Text>
      )}
    </Select.Item>
  );
};

const listItemRenderProp = Component.renderProp(ListItem);

export interface SelectMultipleProps
  extends
    Omit<
      Select.MultipleProps<channel.Key, channel.Channel | undefined>,
      "resourceName" | "data" | "getItem" | "subscribe" | "children"
    >,
    Omit<Flux.UseListParams<ListQuery, channel.Channel>, "name"> {
  grouping?: Grouping;
}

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

const withPaths = (query: ListQuery | null | undefined): ListQuery | null =>
  query === null ? null : { ...query, includePath: true };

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

const ChannelTag = (props: Select.MultipleTagProps<channel.Key>): ReactElement => {
  const deleted = useDeleted(props.itemKey);
  const { data } = useResult({ key: props.itemKey, includePath: true });
  return (
    <Select.MultipleTag
      {...props}
      missing={deleted ? DELETED_TEXT : undefined}
      detail={data != null && <Folder channel={data} />}
    />
  );
};

const channelTag = Component.renderProp(ChannelTag);

export const SelectMultiple = ({
  query,
  filter,
  triggerProps,
  grouping,
  ...rest
}: SelectMultipleProps): ReactElement => {
  const { data, getItem, subscribe, status, more, search, matches } = useList({
    query: withPaths(query),
    filter,
  });
  // The items of the list come without their paths, and a group can depend on the path.
  const { data: withPath } = useResultMultiple(
    grouping == null || data.length === 0
      ? null
      : { where: { key: { in: data } }, includePath: true },
  );
  const lines =
    grouping == null || withPath == null
      ? null
      : toLines(
          data.flatMap((key) => withPath.find((ch) => ch.key === key) ?? []),
          rest.value,
          grouping,
        );
  return (
    <Select.Multiple<channel.Key, channel.Channel | undefined>
      haulType={HAUL_TYPE}
      onFetchMore={more}
      onSearch={search}
      status={status}
      icon={<Icon.Channel />}
      triggerProps={withDefaults(matches, triggerProps)}
      renderTag={channelTag}
      {...rest}
      resourceName="channel"
      data={lines?.data ?? data}
      getItem={getItem}
      subscribe={subscribe}
    >
      {lines == null
        ? listItemRenderProp
        : ({ key, ...props }) => (
            <ListItem key={key} {...props} detail={lines.details.get(props.itemKey)} />
          )}
    </Select.Multiple>
  );
};

export interface SelectSingleProps
  extends
    Omit<
      Select.SingleProps<channel.Key, channel.Channel | undefined>,
      "data" | "getItem" | "subscribe" | "children" | "resourceName"
    >,
    Omit<Flux.UseListParams<ListQuery, channel.Channel>, "name"> {}

export const SelectSingle = ({
  query,
  filter,
  triggerProps,
  ...rest
}: SelectSingleProps): ReactElement => {
  const deleted = useDeleted(rest.value ?? 0);
  const { data, getItem, subscribe, status, more, search, matches } = useList({
    query: withPaths(query),
    filter,
  });
  return (
    <Select.Single<channel.Key, channel.Channel | undefined>
      onFetchMore={more}
      onSearch={search}
      status={status}
      haulType={HAUL_TYPE}
      icon={<Icon.Channel />}
      triggerProps={{
        renderEndContent: renderTriggerFolder,
        ...withDefaults(matches, triggerProps),
        ...(deleted && { placeholder: DELETED_TEXT }),
      }}
      {...rest}
      data={data}
      getItem={getItem}
      subscribe={subscribe}
      resourceName="channel"
    >
      {listItemRenderProp}
    </Select.Single>
  );
};

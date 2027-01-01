// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/channel/explorer/Explorer.css";

import { channel, type resource, view } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Channel as PChannel, Resource } from "@synnaxlabs/pluto";
import { deep, destructor, location, search, TimeSpan } from "@synnaxlabs/x";
import { type ReactElement, useEffect, useLayoutEffect, useRef, useState } from "react";

import { ContextMenu, type ContextMenuProps } from "@/feature/channel/ContextMenu";
import { TAB_TYPE } from "@/feature/channel/explorer/external";
import { Filter } from "@/feature/channel/explorer/filter";
import {
  arrange,
  channelKeysOf,
  type Entry,
  type EntryKey,
  isHeadingKey,
  type Line as ChannelLine,
  measure,
  recordIDs,
  type Records,
  settle,
  toLines,
  totalOf,
} from "@/feature/channel/explorer/groups";
import {
  Heading,
  HeadingMenu,
  type HeadingMenuProps,
  Pinned,
} from "@/feature/channel/explorer/Heading";
import { Line } from "@/feature/channel/explorer/Line";
import { NoChannels } from "@/feature/channel/NoChannels";
import { Channel } from "@/platform/channel";
import { CSS } from "@/platform/css";
import { Empty } from "@/platform/empty";
import type { Panel } from "@/platform/panel";
import { SavedData } from "@/platform/saved-data";
import { View } from "@/platform/view";
import { Session } from "@/session";

const B = "channel-explorer";

// A checkable line holds its checkbox 12 px from its top and bottom edges.
const ITEM_HEIGHT = 40;

const BY_NAME: channel.Order = { field: "name", descending: false };

const WHERE_PATH = deep.path<{ where?: channel.Where }>().where;

/**
 * The empty state. A filter offers to clear it. Otherwise, it offers to
 * create a channel.
 */
const EmptyContent = (): ReactElement => {
  const { editable } = View.useContext();
  const { term } = View.useSearch();
  const where = Form.useFieldValue<channel.Where | undefined>(WHERE_PATH, {
    optional: true,
  });
  const { set } = Form.useContext();
  if (where != null)
    return (
      <Empty.Action
        message="No channels match the filter"
        action={editable ? "Clear filters" : undefined}
        onClick={() => set(WHERE_PATH, undefined)}
      />
    );
  return term === "" ? <NoChannels /> : <Empty.Action message="No channels match" />;
};

const EMPTY_CONTENT = <EmptyContent />;

interface ListMenuProps
  extends
    Menu.ContextMenuMenuProps,
    Pick<HeadingMenuProps, "onOpenAll">,
    Pick<ContextMenuProps, "onDataDeleted"> {}

const ListMenu = ({
  keys,
  target,
  onOpenAll,
  onDataDeleted,
}: ListMenuProps): ReactElement => {
  const [first] = keys;
  if (first != null && isHeadingKey(first))
    return <HeadingMenu itemKey={first} onOpenAll={onOpenAll} />;
  return (
    <ContextMenu
      keys={channelKeysOf(keys)}
      onRename={({ key }) => Text.edit(List.itemNameID(first ?? key), target)}
      onDataDeleted={onDataDeleted}
      extraMenuItems={
        <>
          <Menu.Divider />
          <View.SelectAllItem />
        </>
      }
    />
  );
};

interface GroupingInfo {
  name: string;
  icon: Icon.ReactElement;
}

const GROUPINGS: Record<view.ChannelGrouping, GroupingInfo> = {
  folder: { name: "Folder", icon: <Icon.Group /> },
  device: { name: "Device", icon: <Icon.Device /> },
  task: { name: "Task", icon: <Icon.Task /> },
  none: { name: "No grouping", icon: <Icon.Menu /> },
};

const GROUPING_NAME_CLASS = CSS.BE(B, "grouping-name");

interface GroupingSelectProps {
  value: view.ChannelGrouping;
  onChange: (value: view.ChannelGrouping) => void;
  preview: boolean;
}

const GroupingSelect = ({
  value,
  onChange,
  preview,
}: GroupingSelectProps): ReactElement => (
  <Select.Simple<view.ChannelGrouping>
    resourceName="grouping"
    searchHidden
    value={value}
    onChange={onChange}
    preview={preview}
    className={CSS.BE(B, "grouping")}
    triggerProps={{
      variant: "text",
      size: "medium",
      hideCaret: true,
      textColor: 9,
      className: CSS.BE(B, "grouping-trigger"),
      "aria-label": "Group by",
      tooltip: `Group by: ${GROUPINGS[value].name}`,
      tooltipLocation: "bottom",
    }}
  >
    {view.CHANNEL_GROUPINGS.map((grouping) => (
      <Select.Item<view.ChannelGrouping>
        key={grouping}
        itemKey={grouping}
        // A narrow toolbar hides the name in the trigger, and the menu keeps it.
        label={
          <>
            {GROUPINGS[grouping].icon}
            <span className={GROUPING_NAME_CLASS}>{GROUPINGS[grouping].name}</span>
          </>
        }
      >
        {GROUPINGS[grouping].icon}
        {GROUPINGS[grouping].name}
      </Select.Item>
    ))}
  </Select.Simple>
);

/** @returns the last answer while the query for the next one is under way. */
const useHeld = <T,>(data: T | undefined): T | undefined => {
  const [held, setHeld] = useState(data);
  if (data !== undefined && data !== held) setHeld(data);
  return data ?? held;
};

const NONE: channel.Channel[] = [];

const NO_RECORDS: resource.Resource[] = [];

/** @returns the records that the channels name, or undefined while either loads. */
const useRecords = (channels?: channel.Channel[]): Records | undefined => {
  const ids = recordIDs(channels ?? NONE);
  const { data, variant } = Resource.useResultMultiple(
    ids.length === 0 ? null : { ids },
  );
  // The lines still list every channel when their names cannot load.
  const none = variant === "error" || (channels != null && ids.length === 0);
  const records = useHeld(none ? NO_RECORDS : data);
  if (records == null) return undefined;
  return new Map(records.map((record) => [record.key, record]));
};

/**
 * @returns the line of each channel, the largest first when the sizes are known. A hook
 * of its own, so that the compiler does not sort the lines again for each search key.
 */
const useLines = (
  channels?: channel.Channel[],
  records?: Records,
  sizes?: Channel.Sizes,
): ChannelLine[] => {
  if (records == null) return [];
  const lines = toLines(channels ?? NONE, records);
  return sizes == null ? lines : measure(lines, sizes);
};

// The entries come from one answer, so a change to any of them gives new entries.
const subscribe = () => destructor.NOOP;

const NO_MORE = (): void => {};

const isSelectable = (key: EntryKey): boolean => !isHeadingKey(key);

interface LinesProps
  extends Pick<HeadingMenuProps, "onOpenAll">, Pick<ContextMenuProps, "onDataDeleted"> {
  grouping: view.ChannelGrouping;
  sort: view.ChannelSort;
  /** The size that fills a bar. Absent in order of name, which shows no sizes. */
  most?: number;
  onOpenChange: (key: string, open: boolean) => void;
}

const Lines = ({
  grouping,
  sort,
  most,
  onOpenChange,
  onOpenAll,
  onDataDeleted,
}: LinesProps): ReactElement => {
  const { data } = List.useData<EntryKey>();
  const visible = Session.Panel.useSelectIsTabVisible();
  const ref = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    ref.current?.scrollTo({ top: 0 });
  }, [grouping, sort]);
  const handleOpenChange = (key: string, open: boolean): void => {
    // The heading stays under the pointer when its lines above the screen go away.
    const box = ref.current;
    const top = data.indexOf(key) * ITEM_HEIGHT;
    if (!open && box != null && box.scrollTop > top) box.scrollTo({ top });
    onOpenChange(key, open);
  };
  return (
    <Channel.Readouts visible={visible}>
      <View.SelectAllKeys />
      <View.Items<EntryKey>
        ref={ref}
        contextMenu={(props) => (
          <ListMenu {...props} onOpenAll={onOpenAll} onDataDeleted={onDataDeleted} />
        )}
        emptyContent={EMPTY_CONTENT}
        className={CSS.BE(B, "list")}
        role="list"
        aria-label="Channels"
        top={<Pinned onOpenChange={handleOpenChange} />}
      >
        {({ key: _, itemKey, translate, ...rest }) =>
          isHeadingKey(itemKey) ? (
            <Heading
              key={itemKey}
              itemKey={itemKey}
              onOpenChange={handleOpenChange}
              translate={translate}
            />
          ) : (
            <Line
              key={itemKey}
              itemKey={itemKey}
              grouping={grouping}
              most={most}
              translate={translate}
              {...rest}
            />
          )
        }
      </View.Items>
    </Channel.Readouts>
  );
};

interface SettleSelectionProps {
  lines: readonly ChannelLine[];
  grouping: view.ChannelGrouping;
}

/** Keeps the selection on lines that exist when the channels or the grouping change. */
const SettleSelection = ({ lines, grouping }: SettleSelectionProps): null => {
  const { setSelected } = Select.useContext<EntryKey>();
  const selected = Select.useSelected<EntryKey>();
  useEffect(() => {
    if (selected.length === 0) return;
    const next = settle(selected, lines, grouping);
    if (next.length !== selected.length || next.some((key, i) => key !== selected[i]))
      setSelected(next);
  }, [lines, grouping]);
  return null;
};

interface SelectedSizeProps {
  lines: readonly ChannelLine[];
}

/** Says how much the selected channels saved. */
const SelectedSize = ({ lines }: SelectedSizeProps): string => {
  const selected = new Set(channelKeysOf(Select.useSelected<EntryKey>()));
  const size = totalOf(lines.filter(({ channel: { key } }) => selected.has(key)));
  return size == null ? "" : `, ${SavedData.nameSize(size)}`;
};

// With 10,000 channels, each read takes the Core about a second of work.
const REFRESH = TimeSpan.seconds(30);

const Internal = (): ReactElement => {
  const { editable } = View.useContext();
  const { term } = View.useSearch();
  const initial = View.useInitialView("channel");
  const [where, setWhere] = useState(initial.where);
  const [grouping, setGrouping] = View.useField("channel", "grouping");
  const [sort, setSort] = View.useField("channel", "sort");
  const [closed, setClosed] = useState<ReadonlySet<string>>(() => new Set());
  const visible = Session.Panel.useSelectIsTabVisible();
  const {
    last: sizes,
    error,
    retry,
  } = Channel.useSizes({
    disabled: sort !== "largest",
    refresh: visible ? REFRESH : undefined,
  });
  const result = PChannel.useResultList({
    where,
    order: BY_NAME,
    includeUses: true,
    includePath: true,
  });
  const channels = useHeld(result.data);
  const records = useRecords(channels);
  const lines = useLines(channels, records, sizes);
  const measuring = sort === "largest" && sizes == null && error == null;
  View.useReportLoading(result.variant === "loading" || measuring);
  const openCreate = Channel.useCreateModal();
  const canCreate = Access.useCreateGranted(channel.TYPE_RESOURCE_ID);
  const most = sizes == null ? undefined : (lines.at(0)?.size ?? 0);
  const entries = arrange(lines, {
    grouping,
    // The list stays in order of name until the sizes come.
    sort: sizes == null ? "name" : sort,
    term,
    closed,
  });
  const byKey = new Map(entries.map((entry) => [entry.key, entry]));
  const getItem = List.createGetItem<EntryKey, Entry>(
    (key) => byKey.get(key),
    (keys) => keys.flatMap((key) => byKey.get(key) ?? []),
  );
  const handleOpenChange = (key: string, open: boolean): void =>
    setClosed((prev) => {
      const next = new Set(prev);
      if (open) next.delete(key);
      else next.add(key);
      return next;
    });
  const handleOpenAll = (open: boolean): void =>
    setClosed(new Set(open ? [] : entries.map(({ key }) => key).filter(isHeadingKey)));
  return (
    <View.Form
      type="channel"
      data={entries.map(({ key }) => key)}
      getItem={getItem}
      subscribe={subscribe}
      answered={channels != null && records != null}
      more={NO_MORE}
      search={NO_MORE}
      onWhereChange={setWhere}
      isSelectable={isSelectable}
      itemHeight={ITEM_HEIGHT}
    >
      <View.Toolbar
        properties={Filter.PROPERTIES}
        selectionDetail={<SelectedSize lines={lines} />}
      >
        <View.SortSelect
          sorts={view.CHANNEL_SORTS}
          value={sort}
          onChange={setSort}
          preview={!editable}
        />
        <GroupingSelect value={grouping} onChange={setGrouping} preview={!editable} />
        {canCreate && (
          <Button.Button
            variant="outlined"
            size="medium"
            onClick={() => openCreate()}
            tooltip="Create channel"
            tooltipLocation={location.BOTTOM_LEFT}
          >
            <Icon.Add />
          </Button.Button>
        )}
      </View.Toolbar>
      {error != null && (
        <div className={CSS.BE(B, "failure")}>
          <SavedData.Failure error={error} retry={retry} />
        </div>
      )}
      {result.variant === "error" ? (
        <Status.Summary
          className={CSS.BE(B, "message")}
          variant="error"
          message="Failed to list channels"
          description={result.status.description}
        />
      ) : (
        <Lines
          grouping={grouping}
          sort={sort}
          most={most}
          onOpenChange={handleOpenChange}
          onDataDeleted={retry}
          onOpenAll={search.isBlank(term) ? handleOpenAll : undefined}
        />
      )}
      {records != null && <SettleSelection lines={lines} grouping={grouping} />}
    </View.Form>
  );
};

export const Explorer: Panel.Content = () => (
  <View.Frame resourceType="channel" icon="Channel" tabType={TAB_TYPE}>
    <Internal />
  </View.Frame>
);

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/channel/explorer/Explorer.css";

import { channel, type resource, view } from "@synnaxlabs/client";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import type { position } from "@synnaxlabs/lyra/position";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Channel as PChannel, Resource } from "@synnaxlabs/pluto";
import { deep, destructor, location, search } from "@synnaxlabs/x";
import { type ReactElement, useEffect, useLayoutEffect, useRef, useState } from "react";

import { ContextMenu } from "@/feature/channel/ContextMenu";
import { TAB_TYPE } from "@/feature/channel/explorer/external";
import { Filter } from "@/feature/channel/explorer/filter";
import {
  arrange,
  channelKeysOf,
  type Entry,
  type EntryKey,
  isHeadingKey,
  type Line as ChannelLine,
  recordIDs,
  type Records,
  settle,
  toLines,
} from "@/feature/channel/explorer/groups";
import {
  Heading,
  HeadingMenu,
  type HeadingMenuProps,
  Pinned,
} from "@/feature/channel/explorer/Heading";
import { Line } from "@/feature/channel/explorer/Line";
import { Channel } from "@/platform/channel";
import { CSS } from "@/platform/css";
import { Empty } from "@/platform/empty";
import type { Panel } from "@/platform/panel";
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
const NoChannels = (): ReactElement => {
  const openCreate = Channel.useCreateModal();
  const canCreate = Access.useCreateGranted(channel.TYPE_RESOURCE_ID);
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
  return (
    <Empty.Action
      message={term === "" ? "No channels" : "No channels match"}
      action={canCreate && term === "" ? "Create channel" : undefined}
      onClick={() => openCreate()}
    />
  );
};

const NO_CHANNELS = <NoChannels />;

interface ListMenuProps
  extends Menu.ContextMenuMenuProps, Pick<HeadingMenuProps, "onOpenAll"> {}

const ListMenu = ({ keys, target, onOpenAll }: ListMenuProps): ReactElement => {
  const [first] = keys;
  if (first != null && isHeadingKey(first))
    return <HeadingMenu itemKey={first} onOpenAll={onOpenAll} />;
  return (
    <ContextMenu
      keys={channelKeysOf(keys)}
      onRename={({ key }) => Text.edit(List.itemNameID(first ?? key), target)}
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

interface CreateMenuProps {
  onCreate: () => void;
  onCreateCalculated: () => void;
}

const CreateMenu = ({
  onCreate,
  onCreateCalculated,
}: CreateMenuProps): ReactElement => {
  const { close } = Dialog.useContext();
  const select = (create: () => void) => (): void => {
    close();
    create();
  };
  return (
    <Menu.Menu
      level="small"
      gap="small"
      onChange={{ create: select(onCreate), calculated: select(onCreateCalculated) }}
    >
      <Menu.Item itemKey="create">
        <PChannel.CreateIcon />
        Create channel
      </Menu.Item>
      <Menu.Item itemKey="calculated">
        <PChannel.CreateCalculatedIcon />
        Create calculated channel
      </Menu.Item>
    </Menu.Menu>
  );
};

// The button sits at the right edge of the toolbar, so the menu opens under it and
// grows to the left.
const BELOW_RIGHT: position.LocationPreference = {
  targetCorner: location.BOTTOM_RIGHT,
  dialogCorner: location.TOP_RIGHT,
};

const CreateButton = (props: CreateMenuProps): ReactElement => (
  <Dialog.Frame variant="floating" location={BELOW_RIGHT}>
    <Dialog.Trigger
      hideCaret
      variant="outlined"
      size="medium"
      tooltip="Create"
      tooltipLocation={location.BOTTOM_LEFT}
      aria-label="Create"
    >
      <Icon.Add />
    </Dialog.Trigger>
    <Menu.Dialog aria-label="Create">
      <CreateMenu {...props} />
    </Menu.Dialog>
  </Dialog.Frame>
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

// The entries come from one answer, so a change to any of them gives new entries.
const subscribe = () => destructor.NOOP;

const NO_MORE = (): void => {};

const isSelectable = (key: EntryKey): boolean => !isHeadingKey(key);

interface LinesProps {
  grouping: view.ChannelGrouping;
  onOpenChange: (key: string, open: boolean) => void;
  onOpenAll: HeadingMenuProps["onOpenAll"];
}

const Lines = ({ grouping, onOpenChange, onOpenAll }: LinesProps): ReactElement => {
  const { data } = List.useData<EntryKey>();
  const visible = Session.Panel.useSelectIsTabVisible();
  const ref = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    ref.current?.scrollTo({ top: 0 });
  }, [grouping]);
  const handleOpenChange = (key: string, open: boolean): void => {
    // The heading stays under the pointer when its lines above the screen go away.
    const box = ref.current;
    const top = data.indexOf(key) * ITEM_HEIGHT;
    if (!open && box != null && box.scrollTop > top) box.scrollTo({ top });
    onOpenChange(key, open);
  };
  return (
    <Channel.Values visible={visible}>
      <View.SelectAllKeys />
      <View.Items<EntryKey>
        ref={ref}
        contextMenu={(props) => <ListMenu {...props} onOpenAll={onOpenAll} />}
        emptyContent={NO_CHANNELS}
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
              translate={translate}
              {...rest}
            />
          )
        }
      </View.Items>
    </Channel.Values>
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

const Internal = (): ReactElement => {
  const { editable } = View.useContext();
  const { term } = View.useSearch();
  const initial = View.useInitialView("channel");
  const [where, setWhere] = useState(initial.where);
  const [grouping, setGrouping] = View.useField("channel", "grouping");
  const [closed, setClosed] = useState<ReadonlySet<string>>(() => new Set());
  const result = PChannel.useResultList({
    where,
    order: BY_NAME,
    includeUses: true,
    includePath: true,
  });
  const channels = useHeld(result.data);
  const records = useRecords(channels);
  View.useReportLoading(result.variant === "loading");
  const openCreate = Channel.useCreateModal();
  const openCalculated = Channel.useCalculatedModal();
  const canCreate = Access.useCreateGranted(channel.TYPE_RESOURCE_ID);
  const lines = records == null ? [] : toLines(channels ?? NONE, records);
  const entries = arrange(lines, { grouping, term, closed });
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
      <View.Toolbar properties={Filter.PROPERTIES}>
        <GroupingSelect value={grouping} onChange={setGrouping} preview={!editable} />
        {canCreate && (
          <CreateButton
            onCreate={() => openCreate()}
            onCreateCalculated={() => openCalculated()}
          />
        )}
      </View.Toolbar>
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
          onOpenChange={handleOpenChange}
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

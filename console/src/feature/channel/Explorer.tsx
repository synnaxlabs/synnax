// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/channel/Explorer.css";

import { channel, type group, status, view } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import type { position } from "@synnaxlabs/lyra/position";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { Access, Channel as PChannel, Group as PGroup, Telem } from "@synnaxlabs/pluto";
import { deep, location } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { ContextMenu } from "@/feature/channel/ContextMenu";
import { FILTER_PROPERTIES } from "@/feature/channel/filter";
import { Open } from "@/feature/channel/open";
import { EXPLORER_TAB_TYPE } from "@/feature/channel/tab";
import { listTreeRoot } from "@/feature/channel/tree";
import { Channel } from "@/platform/channel";
import { CSS } from "@/platform/css";
import { Empty } from "@/platform/empty";
import { Group } from "@/platform/group";
import type { Panel } from "@/platform/panel";
import { Tree } from "@/platform/tree";
import { View } from "@/platform/view";

// A checkable line holds its checkbox 12 px from its top and bottom edges.
const ITEM_HEIGHT = 40;

const BY_NAME: channel.Order = { field: "name", descending: false };

const WHERE_PATH = deep.path<{ where?: channel.Where }>().where;

const toHit = (ch: channel.Channel) => Group.toHit("channel")(ch.payload);

const useMatches: Tree.UseMatches<channel.Where> = (query) => [
  Tree.toMatches(
    PChannel.useResultList(
      query == null
        ? null
        : {
            searchTerm: query.term === "" ? undefined : query.term,
            where: query.filter,
            limit: query.limit,
            order: query.term === "" ? BY_NAME : undefined,
          },
    ),
    toHit,
  ),
];

const useSearch = Tree.createSearch<channel.Where>({
  noun: "channels",
  useMatches,
  usePlacement: Group.usePlacement,
});

/**
 * The empty state of both layouts. A filter offers to clear it. Otherwise, it offers to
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

interface TreeLayoutProps {
  where: channel.Where | undefined;
  term: string;
  empty: ReactElement;
}

/**
 * Shows the channels under their groups, as the sidebar does. A filter or a search
 * shows only the matches, each under the groups that hold it.
 */
const TreeLayout = ({ where, term, empty }: TreeLayoutProps): ReactElement => {
  const search = useSearch(channel.TYPE_RESOURCE_ID, {
    term,
    filter: where,
    layout: "groups",
  });
  View.useReportLoading(search.loading);
  return (
    <Flex.Box y grow empty className={CSS.BE("channel-explorer", "tree")}>
      <Tree.Tree
        root={channel.TYPE_RESOURCE_ID}
        listRoot={listTreeRoot}
        emptyContent={empty}
        emptyMatches={empty}
        search={search}
      />
    </Flex.Box>
  );
};

/** @returns the names of the groups from the top down to the group with the key. */
const groupPath = (key: group.Key, groups: group.Group[]): string[] => {
  const byKey = new Map(groups.map((g) => [g.key, g]));
  const names: string[] = [];
  let current = byKey.get(key);
  while (current != null) {
    names.unshift(current.name);
    const parent = current.parent;
    current = parent?.type === "group" ? byKey.get(parent.key) : undefined;
  }
  return names;
};

interface GroupPathProps {
  group: group.Key;
}

/** Shows the groups that hold a channel, and follows a rename or a move of each. */
const GroupPath = ({ group }: GroupPathProps): ReactElement | null => {
  const groups = PGroup.useResultAncestors({ keys: [group] }).data;
  if (groups == null) return null;
  return (
    <Text.Text
      level="small"
      color={9}
      overflow="fade"
      className={CSS.BE("channel-explorer", "group")}
    >
      {groupPath(group, groups).join(" / ")}
    </Text.Text>
  );
};

const ICON_CLASS = CSS.BE("channel-explorer", "icon");

const ListItem = (props: List.ItemProps<channel.Key>): ReactElement | null => {
  const { itemKey } = props;
  const ch = List.useItem<channel.Key, channel.Channel>(itemKey);
  const { data: chStatus } = PChannel.useResultStatus({ key: itemKey });
  const canRename = Access.useUpdateGranted(channel.resourceID(itemKey));
  const { update: rename } = PChannel.useRename();
  const open = Open.use();
  const { term } = View.useSearch();
  if (ch == null) return null;
  const KindIcon = PChannel.resolveIcon(ch.payload);
  const statusVariant = status.keepVariants(chStatus?.variant, ["error", "warning"]);
  const handleRename =
    canRename && !ch.builtin
      ? (name: string) => rename({ key: itemKey, name })
      : undefined;
  const name = (
    <Text.MaybeEditable
      id={List.itemNameID(itemKey)}
      value={ch.name}
      onChange={handleRename}
      allowDoubleClick={false}
      overflow="fade"
      level="p"
      weight={450}
      className={CSS.BE("channel-explorer", "name")}
      highlight={term === "" ? undefined : term}
    />
  );
  const dataType = (
    <Text.Text
      level="small"
      color={9}
      className={CSS.BE("channel-explorer", "data-type")}
    >
      {Telem.resolveDataTypeName(ch.dataType)}
    </Text.Text>
  );
  const indicators = (
    <>
      {statusVariant != null && (
        <Tooltip.Dialog location="left">
          <Status.Summary variant={statusVariant} hideIcon level="small" weight={450}>
            {chStatus?.message ?? ""}
          </Status.Summary>
          <Status.Indicator variant={statusVariant} />
        </Tooltip.Dialog>
      )}
      {ch.virtual && (
        <Tooltip.Dialog location="left">
          <Text.Text level="small">Virtual</Text.Text>
          <Icon.Virtual color={9} aria-label="Virtual" className={ICON_CLASS} />
        </Tooltip.Dialog>
      )}
    </>
  );
  return (
    <Select.Item<channel.Key>
      {...props}
      role="listitem"
      aria-label={ch.name}
      checkable
      className={CSS.BE("channel-explorer", "item")}
      onDoubleClick={() =>
        open({
          key: channel.resourceID(itemKey).key,
          id: channel.resourceID(itemKey),
          name: ch.name,
        })
      }
    >
      <KindIcon color={10} className={ICON_CLASS} />
      <Flex.Box
        x
        align="center"
        grow
        empty
        className={CSS.BE("channel-explorer", "summary")}
      >
        {name}
        {ch.group != null && <GroupPath group={ch.group} />}
      </Flex.Box>
      <Flex.Box x align="center" className={CSS.BE("channel-explorer", "meta")}>
        {indicators}
        {dataType}
      </Flex.Box>
    </Select.Item>
  );
};

const listItem = Component.renderProp(ListItem);

interface ListMenuProps {
  keys: string[];
}

const ListMenu = ({ keys }: ListMenuProps): ReactElement => (
  <ContextMenu keys={keys.map(Number)} />
);

const listMenu = Component.renderProp(ListMenu);

interface ListLayoutProps {
  list: PChannel.UseListReturn;
  empty: ReactElement;
}

const ListLayout = ({ list, empty }: ListLayoutProps): ReactElement => {
  View.useReportLoading(list.variant === "loading");
  if (list.variant === "error")
    return (
      <Status.Summary
        className={CSS.BE("channel-explorer", "message")}
        variant="error"
        message="Failed to list channels"
        description={list.status.description}
      />
    );
  return (
    <View.Items<channel.Key>
      contextMenu={listMenu}
      emptyContent={empty}
      className={CSS.BE("channel-explorer", "list")}
      role="list"
      aria-label="Channels"
    >
      {listItem}
    </View.Items>
  );
};

interface LayoutInfo {
  name: string;
  icon: Icon.ReactElement;
}

const LAYOUTS: Record<view.ChannelLayout, LayoutInfo> = {
  tree: { name: "Tree", icon: <Icon.TreeView /> },
  list: { name: "List", icon: <Icon.Menu /> },
};

const LAYOUT_NAME_CLASS = CSS.BE("channel-explorer", "layout-name");

interface LayoutSelectProps {
  value: view.ChannelLayout;
  onChange: (value: view.ChannelLayout) => void;
  preview: boolean;
}

const LayoutSelect = ({
  value,
  onChange,
  preview,
}: LayoutSelectProps): ReactElement => (
  <Select.Buttons<view.ChannelLayout>
    size="medium"
    value={value}
    onChange={onChange}
    preview={preview}
  >
    {view.CHANNEL_LAYOUTS.map((layout) => (
      <Select.Item<view.ChannelLayout>
        key={layout}
        itemKey={layout}
        size="medium"
        className={CSS.BE("channel-explorer", "layout")}
        aria-label={LAYOUTS[layout].name}
        tooltip={LAYOUTS[layout].name}
        tooltipLocation="bottom"
        hideTooltip={View.textShown(LAYOUT_NAME_CLASS)}
      >
        {LAYOUTS[layout].icon}
        <span className={LAYOUT_NAME_CLASS}>{LAYOUTS[layout].name}</span>
      </Select.Item>
    ))}
  </Select.Buttons>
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

const Internal = (): ReactElement => {
  const { editable } = View.useContext();
  const { term } = View.useSearch();
  const initial = View.useInitialView("channel");
  const [where, setWhere] = useState(initial.where);
  const [layout, setLayout] = View.useField("channel", "layout");
  const list = PChannel.useList({
    query: layout === "list" ? { where, order: BY_NAME } : null,
  });
  const openCreate = Channel.useCreateModal();
  const openCalculated = Channel.useCalculatedModal();
  const canCreate = Access.useCreateGranted(channel.TYPE_RESOURCE_ID);
  return (
    <View.Form
      type="channel"
      {...list}
      onWhereChange={setWhere}
      itemHeight={ITEM_HEIGHT}
    >
      <View.Toolbar properties={FILTER_PROPERTIES}>
        <LayoutSelect value={layout} onChange={setLayout} preview={!editable} />
        {canCreate && (
          <CreateButton
            onCreate={() => openCreate()}
            onCreateCalculated={() => openCalculated()}
          />
        )}
      </View.Toolbar>
      {layout === "tree" ? (
        <TreeLayout where={where} term={term} empty={NO_CHANNELS} />
      ) : (
        <ListLayout list={list} empty={NO_CHANNELS} />
      )}
    </View.Form>
  );
};

export const Explorer: Panel.Content = () => (
  <View.Frame resourceType="channel" icon="Channel" tabType={EXPLORER_TAB_TYPE}>
    <Internal />
  </View.Frame>
);

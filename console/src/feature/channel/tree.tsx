// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/channel/tree.css";

import { channel, query, status, type Synnax } from "@synnaxlabs/client";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { Tree as PTree } from "@synnaxlabs/lyra/tree";
import {
  Access,
  Channel as PChannel,
  Schematic as PSchematic,
  Synnax as PSynnax,
} from "@synnaxlabs/pluto";
import { id } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { ContextMenu } from "@/feature/channel/ContextMenu";
import { Open } from "@/feature/channel/open";
import { Channel } from "@/platform/channel";
import { ContextMenu as PlatformContextMenu } from "@/platform/context-menu";
import { CSS } from "@/platform/css";
import { Group } from "@/platform/group";
import { Tree } from "@/platform/tree";

const haulItems: Tree.HaulItems = ({ name, id: { key } }, client) => {
  const ch = client.channels.watch(Number(key)).getCached();
  if (!query.isLive(ch) || !ch.builtIn) return [PChannel.createHaulItem(Number(key))];
  return [
    PSchematic.createHaulItem({
      key: id.create(),
      config: { variant: "value", label: { label: name }, channel: Number(key) },
    }),
  ];
};

const FACTS = ["Channel"];

const haulPreview: Tree.HaulPreview = ({ resource, client, count }) => {
  const ch = client.channels.watch(Number(resource.id.key)).getCached();
  if (!query.isLive(ch))
    return (
      <Haul.Preview
        icon={<Icon.Channel />}
        name={resource.name}
        facts={FACTS}
        count={count}
      />
    );
  const index = PChannel.getCachedIndex(client, ch.payload);
  return <PChannel.HaulPreview channel={ch.payload} index={index} count={count} />;
};

const toResource = (ch: channel.Channel): Tree.Resource =>
  Tree.toResource("channel")(ch.payload);

const useRenameChannel = Tree.createUseRename({
  useUpdate: PChannel.useRename,
  resourceID: channel.resourceID,
  convertKey: Number,
});

// A built-in channel keeps its name, so Cmd+E in the tree leaves it alone.
const useRename = () => {
  const rename = useRenameChannel();
  const client = PSynnax.use();
  return (resource: Tree.Resource) => {
    const ch = client?.channels.watch(Number(resource.id.key)).getCached();
    if (query.isLive(ch) && ch.builtIn) return;
    rename(resource);
  };
};

const TreeContextMenu: Tree.ContextMenu = (props) => {
  const rename = useRename();
  return (
    <ContextMenu
      keys={props.selection.ids.map(({ key }) => Number(key))}
      onRename={(record) => rename(toResource(record))}
      renameTrigger={PlatformContextMenu.RENAME_TRIGGER}
      editMenuItems={<Group.CreateFromSelectionItem {...props} />}
    />
  );
};

const Content = ({ resource, icon: _, ...rest }: Tree.ContentProps) => {
  const params = { key: Number(resource.id.key) };
  const { data: chStatus } = PChannel.useResultStatus(params);
  const { data: kind } = PChannel.useResultKind(params);
  const DataTypeIcon = kind?.icon ?? Icon.Channel;
  const statusVariant = status.keepVariants(chStatus?.variant, ["error", "warning"]);
  const highlight = Tree.useHighlight();
  return (
    <PTree.Item {...rest}>
      <DataTypeIcon color={10} />
      <Text.MaybeEditable
        id={List.itemNameID(resource.key)}
        allowDoubleClick={false}
        value={resource.name}
        overflow="fade"
        className={CSS.BE("channel-tree-item", "name")}
        grow
        disabled={kind?.builtIn === true}
        onChange
        highlight={highlight}
      />
      <Tree.MatchGroup id={resource.id} />
      {statusVariant != null && (
        <Tooltip.Dialog location="right">
          <Status.Summary variant={statusVariant} hideIcon level="small" weight={450}>
            {chStatus?.message ?? ""}
          </Status.Summary>
          <Status.Indicator variant={statusVariant} />
        </Tooltip.Dialog>
      )}
      {kind?.virtual === true && <Icon.Virtual color={9} />}
    </PTree.Item>
  );
};

const CreateItem = ({ group }: Group.CreateItemProps): ReactElement | null => {
  const granted = Access.useCreateGranted(channel.TYPE_RESOURCE_ID);
  const create = Channel.useCreateModal();
  if (!granted) return null;
  return (
    <Menu.Item itemKey="createChannel" onClick={() => create({ group })}>
      <PChannel.CreateIcon />
      Create channel
    </Menu.Item>
  );
};

/** Lists the channels that sit in a group, and creates one in it. */
export const GROUP_MEMBER: Group.Member = {
  type: "channel",
  children: (client, key) =>
    Tree.createSource(client.channels, { where: { groups: [key] } }, toResource),
  CreateItem,
};

/** Lists the top level of the channel tree: its groups and the channels in no group. */
export const listTreeRoot = (client: Synnax): Tree.Source[] => [
  Tree.createSource(
    client.groups,
    { scope: "channel", nested: false },
    Tree.toResource("group"),
  ),
  Tree.createSource(
    client.channels,
    { where: { grouped: false, builtIn: { eq: false } } },
    toResource,
  ),
];

const TreeItem = Tree.createItem({
  linkable: true,
  icon: <Icon.Channel />,
  typeName: "Channel",
  useOnSelect: Open.use,
  haulItems,
  haulPreview,
  Content,
  useRename,
  ContextMenu: TreeContextMenu,
});

export const TREE_ITEMS = { channel: TreeItem } satisfies Tree.Items;

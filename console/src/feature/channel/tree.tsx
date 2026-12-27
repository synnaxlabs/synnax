// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/channel/tree.css";

import {
  channel,
  DisconnectedError,
  impact,
  project,
  query,
  status,
  type Synnax,
} from "@synnaxlabs/client";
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
  Calculation,
  Channel as PChannel,
  Synnax as PSynnax,
  Telem,
} from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { ContextMenu } from "@/feature/channel/ContextMenu";
import { Open } from "@/feature/channel/open";
import { Channel } from "@/platform/channel";
import { CSS } from "@/platform/css";
import { Group } from "@/platform/group";
import { Impact } from "@/platform/impact";
import { Tree } from "@/platform/tree";

const haulItems: Tree.HaulItems = ({ id: { key } }) => [
  PChannel.createHaulItem(Number(key)),
];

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
  return <PChannel.HaulPreview channel={ch.payload} count={count} />;
};

const toResource = (ch: channel.Channel): Tree.Resource =>
  Tree.toResource("channel")(ch.payload);

// A built-in channel keeps its name, so Cmd+E in the tree leaves it alone.
const useRename = () => {
  const rename = Impact.useRename();
  const client = PSynnax.use();
  return (resource: Tree.Resource) => {
    const key = Number(resource.id.key);
    const ch = client?.channels.watch(key).getCached();
    if (query.isLive(ch) && ch.builtin) return;
    rename({ resource, changeOf: (name) => impact.renameChannel(key, name) });
  };
};

const TreeContextMenu: Tree.ContextMenu = (props) => {
  const rename = useRename();
  return (
    <ContextMenu
      keys={props.selection.ids.map(({ key }) => Number(key))}
      onRename={(record) => rename(toResource(record))}
      editMenuItems={<Group.CreateFromSelectionItem {...props} />}
    />
  );
};

const Content = ({ resource, icon: _, ...rest }: Tree.ContentProps) => {
  const params = { key: Number(resource.id.key) };
  const { data: calculation } = PChannel.useResultCalculation(params);
  const { data: calcStatus } = Calculation.useResultStatus(
    calculation == null ? null : { key: calculation },
  );
  const { data: kind } = PChannel.useResultKind(params);
  const { data: dataType } = PChannel.useResultDataType(params);
  const DataTypeIcon = kind?.icon ?? Icon.Channel;
  const statusVariant = status.keepVariants(calcStatus?.variant, ["error", "warning"]);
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
        disabled={kind?.builtin === true}
        onChange
        highlight={highlight}
      />
      <Tree.MatchGroup id={resource.id} />
      {statusVariant != null && (
        <Tooltip.Dialog location="right">
          <Status.Summary
            variant={statusVariant}
            message={calcStatus?.message}
            description={calcStatus?.description}
            hideIcon
            level="small"
            weight={450}
          />
          <Status.Indicator variant={statusVariant} />
        </Tooltip.Dialog>
      )}
      {kind?.virtual === true && <Icon.Virtual color={9} />}
      {dataType != null && (
        <Text.Text
          level="small"
          color={9}
          className={CSS.BE("channel-tree-item", "data-type")}
        >
          {Telem.resolveDataTypeName(dataType)}
        </Text.Text>
      )}
    </PTree.Item>
  );
};

const CreateItems = ({ group }: Group.CreateItemsProps): ReactElement | null => {
  const granted = Access.useCreateGranted(channel.TYPE_RESOURCE_ID);
  const create = Channel.useCreateModal();
  const createCalculated = Channel.useCalculatedModal();
  if (!granted) return null;
  return (
    <>
      <Menu.Item itemKey="createChannel" onClick={() => create({ group })}>
        <PChannel.CreateIcon />
        Create channel
      </Menu.Item>
      <Menu.Item
        itemKey="createCalculatedChannel"
        onClick={() => createCalculated({ group })}
      >
        <PChannel.CreateCalculatedIcon />
        Create calculated channel
      </Menu.Item>
    </>
  );
};

/** Lists the channels that sit in a group, and creates one in it. */
export const GROUP_MEMBER: Group.Member = {
  type: "channel",
  children: (client, key) =>
    Tree.createSource(client.channels, { where: { groups: [key] } }, toResource),
  CreateItems,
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
    { where: { grouped: false, builtin: { eq: false } } },
    toResource,
  ),
];

/**
 * Lists the top level of the channels of a tier: its groups and its channels in no
 * group.
 */
export const createListTier =
  (tier: Tree.Tier) =>
  (client: Synnax): Tree.Source[] => [
    Tree.createSource(
      client.groups,
      tier == null
        ? { scope: "channel", nested: false }
        : { scope: "channel", parents: [project.resourceID(tier)] },
      Tree.toResource("group"),
    ),
    Tree.createSource(
      client.channels,
      {
        where: {
          grouped: false,
          ...(tier == null
            ? { global: true, builtin: { eq: false } }
            : { projects: [tier] }),
        },
      },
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

// A calculation has no page, so its editor opens.
const useOpenCalculation = () => {
  const client = PSynnax.use();
  const handleError = Status.useErrorHandler();
  const openCalculated = Channel.useCalculatedModal();
  return ({ id: { key }, name }: Tree.Resource) =>
    handleError(async () => {
      if (client == null) throw new DisconnectedError();
      const { output } = await client.calculations.retrieve({ key });
      openCalculated({ channelKey: output });
    }, `Failed to open ${name}`);
};

const CalculationTreeItem = Tree.createItem({
  icon: <Icon.Calculation />,
  typeName: "Calculation",
  useOnSelect: useOpenCalculation,
});

export const TREE_ITEMS = {
  channel: TreeItem,
  calculation: CalculationTreeItem,
} satisfies Tree.Items;

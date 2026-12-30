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

import { Address } from "@/feature/channel/Address";
import { ContextMenu } from "@/feature/channel/ContextMenu";
import { Open } from "@/feature/channel/open";
import { Channel } from "@/platform/channel";
import { CSS } from "@/platform/css";
import { Group } from "@/platform/group";
import { Impact } from "@/platform/impact";
import { LinePlot } from "@/platform/lineplot";
import { Tree } from "@/platform/tree";

const haulItems: Tree.HaulItems = ({ id: { key } }) => [
  PChannel.createHaulItem(Number(key)),
];

const haulSelection: Tree.HaulSelection = (resources, client) =>
  LinePlot.createHaulItems(
    resources.map(({ id }) => Number(id.key)),
    client,
  );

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
      onRename={({ key }) => rename(props.state.getResource(channel.resourceID(key)))}
      editMenuItems={<Group.CreateFromSelectionItem {...props} />}
    />
  );
};

const B = "channel-tree-item";

const addressOf = (addresses: string[]): string =>
  addresses.length > 1 ? `${addresses.length} ports` : (addresses.at(0) ?? "");

interface PortProps {
  place: Tree.Place;
}

/**
 * Where a channel sits on the device above it. Several ports show as their count. A
 * tooltip gives what the line leaves out: each port, a long address, or that the port
 * is disabled.
 */
const Port = ({ place: { addresses, disabled, wide } }: PortProps): ReactElement => {
  const address = addressOf(addresses);
  const names = addresses.join(", ");
  const shown = (
    <span
      className={CSS.cls(
        CSS.BE(B, "place"),
        wide && CSS.BEM(B, "place", "wide"),
        Channel.isLongAddress(address) && CSS.BEM(B, "place", "long"),
        disabled && CSS.BEM(B, "place", "disabled"),
      )}
    >
      <Address address={address} color={9} />
    </span>
  );
  if (names === address && !Channel.isLongAddress(address) && !disabled) return shown;
  return (
    <Tooltip.Dialog location="right">
      <Text.Text level="small">
        {disabled ? `${names}, disabled in its task` : names}
      </Text.Text>
      {shown}
    </Tooltip.Dialog>
  );
};

interface NewestProps {
  channel: channel.Key;
}

const Newest = ({ channel: key }: NewestProps): ReactElement | null => {
  const { data: ch } = PChannel.useResult({ key });
  if (ch == null) return null;
  // As gray as the port, so the names are what stands out in a long list.
  return <Channel.Value channel={ch} color={9} className={CSS.BE(B, "value")} />;
};

const Content = ({ resource, icon: _, className, ...rest }: Tree.ContentProps) => {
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
  const { place } = resource;
  const address = addressOf(place?.addresses ?? []);
  // Ports line up in front of the names. A longer address would push the names away.
  const leads = address !== "" && !Channel.isLongAddress(address);
  return (
    <PTree.Item
      {...rest}
      className={CSS.cls(className, place != null && CSS.BM(B, "placed"))}
    >
      {place != null && leads ? <Port place={place} /> : <DataTypeIcon color={10} />}
      <Text.MaybeEditable
        id={List.itemNameID(resource.key)}
        allowDoubleClick={false}
        value={resource.name}
        overflow="fade"
        className={CSS.cls(
          CSS.BE(B, "name"),
          place != null && CSS.BEM(B, "name", "placed"),
        )}
        grow
        disabled={kind?.builtin === true}
        onChange
        highlight={highlight}
      />
      <Tree.MatchGroup id={resource.id} />
      {place != null && Channel.isLongAddress(address) && <Port place={place} />}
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
      {place != null && <Newest channel={params.key} />}
      {place == null && kind?.virtual === true && <Icon.Virtual color={9} />}
      {place == null && dataType != null && (
        <Text.Text level="small" color={9} className={CSS.BE(B, "data-type")}>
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

/**
 * Lists the top level of the channel tree: the folders of the open project, the global
 * folders, and the channels in no folder.
 */
export const listTreeRoot = (
  client: Synnax,
  projectKey?: project.Key,
): Tree.Source[] => [
  ...(projectKey == null
    ? []
    : [
        Tree.createSource(
          client.groups,
          { scope: "channel", parents: [project.resourceID(projectKey)] },
          Tree.toResource("group"),
        ),
      ]),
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

const TreeItem = Tree.createItem({
  linkable: true,
  icon: <Icon.Channel />,
  typeName: "Channel",
  useOnSelect: Open.use,
  haulItems,
  haulSelection,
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

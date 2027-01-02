// Copyright 2027 Synnax Labs, Inc.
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
import { Access, Channel as PChannel, Synnax as PSynnax } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Address } from "@/feature/channel/Address";
import { ContextMenu } from "@/feature/channel/ContextMenu";
import { Details } from "@/feature/channel/Details";
import { Fault } from "@/feature/channel/Fault";
import { FolderSummary } from "@/feature/channel/FolderSummary";
import { Open } from "@/feature/channel/open";
import { placesOf } from "@/feature/channel/sources";
import { Channel } from "@/platform/channel";
import { CSS } from "@/platform/css";
import { Group } from "@/platform/group";
import { Impact } from "@/platform/impact";
import { LinePlot } from "@/platform/lineplot";
import { Panel } from "@/platform/panel";
import { Tree } from "@/platform/tree";
import { Session } from "@/session";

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
  addresses.length > 1 ? `${addresses.length} addresses` : (addresses.at(0) ?? "");

interface PlaceProps {
  place: Tree.Place;
}

/**
 * Where a channel sits on the device above it. Several addresses show as their count. A
 * tooltip gives what the line leaves out: each address, a long one, or that the channel
 * is disabled there.
 */
const Place = ({ place: { addresses, disabled, wide } }: PlaceProps): ReactElement => {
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
  // As gray as the address, so the names are what stands out in a long list.
  return <Channel.Readout channel={ch} color={9} className={CSS.BE(B, "readout")} />;
};

interface EndProps extends Pick<Tree.Resource, "points"> {
  channel: channel.Key;
}

/** What the Channels toolbar shows at the end of a line. */
const End = ({ channel: key, points = [] }: EndProps): ReactElement | null => {
  const { data: ch } = PChannel.useResult({ key });
  const hidden = Session.Channel.useSelectHiddenFacts();
  if (ch == null) return null;
  const isVirtual = ch.virtual && !ch.calculated;
  return (
    <>
      <Details
        points={points}
        hideDevice={hidden.includes("device")}
        hidePort={hidden.includes("port")}
      />
      {isVirtual && <Icon.Virtual color={9} />}
      {!isVirtual && !hidden.includes("value") && (
        <Channel.Readout
          channel={ch}
          color={9}
          className={CSS.BE("channel-toolbar", "value")}
        />
      )}
    </>
  );
};

interface MatchedPointProps extends Tree.MatchGroupProps {
  channel: channel.Key;
}

/** Shows the device and port that a search found a channel by, or else its folder. */
const MatchedPoint = ({ channel: key, itemKey }: MatchedPointProps): ReactElement => {
  const term = Tree.useHighlight();
  const { data: ch } = PChannel.useResult(term == null ? null : { key });
  const folder = <Tree.MatchGroup itemKey={itemKey} />;
  if (ch == null) return folder;
  return (
    <PChannel.MatchedPoint
      channel={ch}
      term={term}
      color={8}
      className={CSS.BE(B, "point")}
    >
      {folder}
    </PChannel.MatchedPoint>
  );
};

const Content = ({ resource, icon: _, className, ...rest }: Tree.ContentProps) => {
  const params = { key: Number(resource.id.key) };
  const { data: calculation } = PChannel.useResultCalculation(params);
  const { data: kind } = PChannel.useResultKind(params);
  const DataTypeIcon = kind?.icon ?? Icon.Channel;
  const highlight = Tree.useHighlight();
  const { place } = resource;
  const inToolbar = Tree.useRoot().type === "channel";
  const address = addressOf(place?.addresses ?? []);
  // Addresses line up in front of the names. A long one would push the names away.
  const leads = address !== "" && !Channel.isLongAddress(address);
  return (
    <PTree.Item
      {...rest}
      className={CSS.cls(className, place != null && CSS.BM(B, "placed"))}
    >
      {place != null && leads ? <Place place={place} /> : <DataTypeIcon color={10} />}
      <Text.MaybeEditable
        id={List.itemNameID(resource.key)}
        allowDoubleClick={false}
        value={resource.name}
        overflow="fade"
        className={CSS.cls(
          CSS.BE(B, "name"),
          (place != null || inToolbar) && CSS.BEM(B, "name", "placed"),
        )}
        grow
        disabled={kind?.builtin === true}
        onChange
        highlight={highlight}
      />
      {inToolbar ? (
        <MatchedPoint channel={params.key} itemKey={resource.key} />
      ) : (
        <Tree.MatchGroup itemKey={resource.key} />
      )}
      {place != null && Channel.isLongAddress(address) && <Place place={place} />}
      <Fault calculation={calculation} location="right" />
      {place != null && <Newest channel={params.key} />}
      {inToolbar && <End channel={params.key} points={resource.points} />}
      {!inToolbar && place == null && kind?.virtual === true && (
        <Icon.Virtual color={9} />
      )}
    </PTree.Item>
  );
};

const CreateItems = ({ group }: Group.CreateItemsProps): ReactElement | null => {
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

const toPlacedResource = (ch: channel.Channel): Tree.Resource => ({
  ...toResource(ch),
  points: placesOf(ch.uses ?? []),
});

/** Lists the channels that sit in a group, and creates one in it. */
export const GROUP_MEMBER: Group.Member = {
  type: "channel",
  children: (client, key) =>
    Tree.createSource(
      client.channels,
      { where: { groups: [key] }, includeUses: true },
      toPlacedResource,
    ),
  CreateItems,
  Summary: FolderSummary,
};

/**
 * Lists the top level of the channels of a tier: its folders and its channels in no
 * folder.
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
        includeUses: true,
      },
      toPlacedResource,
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

// A calculation has no page of its own, so the page of the channel it writes opens.
const useOpenCalculation = () => {
  const client = PSynnax.use();
  const handleError = Status.useErrorHandler();
  const openInProject = Panel.useOpenInProject();
  return ({ id: { key }, name }: Tree.Resource) =>
    handleError(async () => {
      if (client == null) throw new DisconnectedError();
      const { output } = await client.calculations.retrieve({ key });
      const { project } = await client.channels.retrieve(output);
      openInProject({ resource: channel.resourceID(output), project });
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

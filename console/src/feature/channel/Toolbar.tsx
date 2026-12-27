// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/channel/Toolbar.css";

import { channel, project } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Access, Channel } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Explorer } from "@/feature/channel/explorer";
import { createListTier } from "@/feature/channel/tree";
import { Channel as PlatformChannel } from "@/platform/channel";
import { CSS } from "@/platform/css";
import { Empty } from "@/platform/empty";
import { Group } from "@/platform/group";
import { Impact } from "@/platform/impact";
import type { Nav } from "@/platform/nav";
import { Project } from "@/platform/project";
import { Toolbar } from "@/platform/toolbar";
import { Tree } from "@/platform/tree";
import { Session } from "@/session";

const toHit = (ch: channel.Channel) => Group.toHit("channel")(ch.payload);

// The search finds the channels of the open project and the Global ones.
const useChannelMatches: Tree.UseMatches = (query) => {
  const open = Session.Project.useSelectSelected();
  const folders = Group.useMatches(query);
  const channels = Channel.useResultList(
    query == null
      ? null
      : {
          searchTerm: query.term,
          limit: query.limit,
          where: { or: [{ projects: [open] }, { global: true }] },
        },
  );
  return [...folders, Tree.toMatches(channels, toHit)];
};

// The path of a folder of another project never reaches the top, so it finds no place.
const usePlacement: Tree.UsePlacement = (query) => {
  const top = project.resourceID(Session.Project.useSelectSelected());
  return Group.usePlacement(query == null ? null : { ...query, top });
};

const useSearch = Tree.createSearch({
  noun: "channels",
  useMatches: useChannelMatches,
  usePlacement,
});

interface ActionsProps {
  search: Tree.Search;
}

const Actions = ({ search }: ActionsProps): ReactElement => {
  const openCreate = PlatformChannel.useCreateModal();
  const openCalculated = PlatformChannel.useCalculatedModal();
  const hasCreatePermission = Access.useCreateGranted(channel.TYPE_RESOURCE_ID);
  const openExplorer = Explorer.useOpenTab();
  return (
    <Toolbar.Actions>
      <Tree.SearchAction search={search} />
      <Toolbar.Action tooltip="Open channel explorer" onClick={openExplorer}>
        <Icon.Explore />
      </Toolbar.Action>
      {hasCreatePermission && (
        <>
          <Toolbar.CreateAction
            onClick={() => openCalculated()}
            tooltip="Create calculated channel"
          >
            <Channel.CreateCalculatedIcon />
          </Toolbar.CreateAction>
          <Toolbar.CreateAction onClick={() => openCreate()} tooltip="Create channel" />
        </>
      )}
    </Toolbar.Actions>
  );
};

const Content = (): ReactElement => {
  const search = useSearch(channel.TYPE_RESOURCE_ID);
  return (
    <Toolbar.Content>
      <Toolbar.Header>
        {search.open ? (
          <Tree.SearchField search={search} />
        ) : (
          <>
            <Toolbar.Title>
              <Icon.Channel />
              Channels
            </Toolbar.Title>
            <Actions search={search} />
          </>
        )}
      </Toolbar.Header>
      <Toolbar.Body>
        <Body search={search} />
      </Toolbar.Body>
    </Toolbar.Content>
  );
};

interface BodyProps {
  search: Tree.Search;
}

const KEY = "channel";

const listGlobal = createListTier(null);

const Body = ({ search }: BodyProps): ReactElement => {
  const open = Session.Project.useSelectSelected();
  const move = Impact.useMoveToTier();
  return (
    <>
      <Tree.Part
        // The tree lists its root once, as it mounts.
        key={open}
        root={channel.TYPE_RESOURCE_ID}
        tier={open}
        onMove={async (items) => await move(items, open)}
        className={CSS.BE("channel-toolbar", "project")}
      >
        <Tree.Tree
          root={channel.TYPE_RESOURCE_ID}
          listRoot={createListTier(open)}
          emptyContent={<EmptyContent />}
          search={search}
        />
      </Tree.Part>
      {search.answer == null && (
        <Project.GlobalSection
          toolbar={KEY}
          root={channel.TYPE_RESOURCE_ID}
          onMove={async (items) => await move(items, null)}
        >
          <Tree.Tree
            root={channel.TYPE_RESOURCE_ID}
            listRoot={listGlobal}
            emptyContent={<Empty.Action message="No Global channels" />}
          />
        </Project.GlobalSection>
      )}
    </>
  );
};

const EmptyContent = (): ReactElement => {
  const openCreate = PlatformChannel.useCreateModal();
  const hasCreatePermission = Access.useCreateGranted(channel.TYPE_RESOURCE_ID);
  return (
    <Empty.Action
      message="No channels"
      action={hasCreatePermission ? "Create channel" : undefined}
      onClick={() => openCreate()}
    />
  );
};

export const TOOLBAR: Nav.Toolbar = {
  key: KEY,
  icon: <Icon.Channel />,
  content: <Content />,
  tooltip: "Channels",
  name: "channels",
  keys: ["C"],
  initialSize: 300,
  sizeBounds: { lower: 175, upper: 400 },
  useVisible: () => Access.useRetrieveGranted(channel.TYPE_RESOURCE_ID),
};

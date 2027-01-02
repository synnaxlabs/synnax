// Copyright 2027 Synnax Labs, Inc.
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

import { DeviceFaults } from "@/feature/channel/DeviceFaults";
import { DisplayAction } from "@/feature/channel/DisplayAction";
import { Explorer } from "@/feature/channel/explorer";
import { NoChannels } from "@/feature/channel/NoChannels";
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
          byPoint: true,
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
  const hasCreatePermission = Access.useCreateGranted(channel.TYPE_RESOURCE_ID);
  const openExplorer = Explorer.useOpenTab();
  return (
    <Toolbar.Actions>
      <Tree.SearchAction search={search} />
      <DisplayAction />
      <Toolbar.Action tooltip="Open channel explorer" onClick={openExplorer}>
        <Icon.Explore />
      </Toolbar.Action>
      {hasCreatePermission && (
        <Toolbar.CreateAction onClick={() => openCreate()} tooltip="Create channel" />
      )}
    </Toolbar.Actions>
  );
};

const Content = (): ReactElement => {
  const search = useSearch(channel.TYPE_RESOURCE_ID);
  const hidden = Session.Channel.useSelectHiddenFacts();
  return (
    <Toolbar.Content className={CSS.B("channel-toolbar")}>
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
        {/* A toolbar that closes unmounts its content. */}
        <PlatformChannel.Readouts visible={!hidden.includes("value")}>
          <DeviceFaults>
            <Body search={search} />
          </DeviceFaults>
        </PlatformChannel.Readouts>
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
      >
        <Tree.Tree
          root={channel.TYPE_RESOURCE_ID}
          listRoot={createListTier(open)}
          emptyContent={<NoChannels message="No channels in this project" />}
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
            emptyContent={<Empty.Action message="No global channels" />}
          />
        </Project.GlobalSection>
      )}
    </>
  );
};

export const TOOLBAR: Nav.Toolbar = {
  key: KEY,
  icon: <Icon.Channel />,
  content: <Content />,
  tooltip: "Channels",
  name: "channels",
  keys: ["Alt+C"],
  initialSize: 360,
  sizeBounds: { lower: 175, upper: 600 },
  useVisible: () => Access.useRetrieveGranted(channel.TYPE_RESOURCE_ID),
};

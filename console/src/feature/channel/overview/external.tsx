// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, impact, query } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Channel, Synnax } from "@synnaxlabs/pluto";

import { Impact } from "@/platform/impact";
import { Panel } from "@/platform/panel";

interface TabQuery {
  key: string;
}

// A tab keys every resource by text, and a channel key is a number.
const queryOf = ({ key }: TabQuery) => ({ key: Number(key) });

const useEnsure = (tab: TabQuery): void => Channel.useEnsure(queryOf(tab));

const useName = (tab: TabQuery): string => Channel.useName(queryOf(tab));

const useTombstone = (tab: TabQuery) => Channel.useTombstone(queryOf(tab));

const useIsBuiltin = Channel.createSelector(({ builtin }) => builtin);

const useIsNameFixed = (tab: TabQuery): boolean => useIsBuiltin(queryOf(tab));

const useRename = () => {
  const plan = Impact.useDialog();
  const client = Synnax.use();
  return {
    update: async ({ key, name }: TabQuery & { name: string }): Promise<boolean> => {
      const ch = client?.channels.watch(Number(key)).getCached();
      const change = impact.renameChannel(Number(key), name);
      const names = [query.isLive(ch) ? ch.name : name];
      return (await plan({ change, names })) != null;
    },
  };
};

const TAB = {
  title: "Channel",
  Content: Panel.lazyComponent(
    () => import("@/feature/channel/overview/Overview"),
    "Overview",
  ),
  Icon: Icon.Channel,
  iconKey: "channel",
  Name: Panel.createEditableTabName(
    { useEnsure, useName, useRename, useIsNameFixed },
    <Icon.Channel />,
  ),
  retrieveProject: async ({ client, key }) =>
    (await client.channels.retrieve(Number(key))).project,
  Guard: Panel.createGuard({ useTombstone }),
} satisfies Panel.Tab;

export const TABS = {
  [channel.TYPE_RESOURCE_ID.type]: TAB,
} satisfies Panel.Tabs;

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, impact } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Channel } from "@synnaxlabs/pluto";

import { Impact } from "@/platform/impact";
import { Panel } from "@/platform/panel";

interface TabQuery {
  key: string;
}

// A tab keys every resource by text, and a channel key is a number.
const queryOf = ({ key }: TabQuery) => ({ key: Number(key) });

const useName = (query: TabQuery): string => Channel.useName(queryOf(query));

const useRename = () => {
  const plan = Impact.useDialog();
  return {
    update: ({ key, name }: TabQuery & { name: string }): void =>
      void plan({ change: impact.renameChannel(Number(key), name), names: [name] }),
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
    {
      useEnsure: (query) => Channel.useEnsure(queryOf(query)),
      useName,
      useRename,
    },
    <Icon.Channel />,
  ),
  Guard: Panel.createGuard({
    useTombstone: (query) => Channel.useTombstone(queryOf(query)),
  }),
} satisfies Panel.Tab;

export const TABS = {
  [channel.TYPE_RESOURCE_ID.type]: TAB,
} satisfies Panel.Tabs;

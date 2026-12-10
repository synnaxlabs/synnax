// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Channel } from "@synnaxlabs/pluto";

import { Panel } from "@/platform/panel";
import { View } from "@/platform/view";

export const EXPLORER_TAB_TYPE = "channel_explorer";

export const EXPLORER_TAB: Panel.Tab = {
  title: "Channels",
  Content: Panel.lazyComponent(() => import("@/feature/channel/Explorer"), "Explorer"),
  Icon: Channel.ExplorerIcon,
  Name: Panel.createStaticTabName({
    name: "Channel explorer",
    icon: <Channel.ExplorerIcon />,
  }),
};

export const TABS: Panel.Tabs = { [EXPLORER_TAB_TYPE]: EXPLORER_TAB };

export const useOpenExplorer = (): (() => void) =>
  View.useOpenExplorer({ resourceType: "channel", tabType: EXPLORER_TAB_TYPE });

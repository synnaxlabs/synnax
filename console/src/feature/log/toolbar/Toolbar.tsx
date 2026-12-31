// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/log/toolbar/Toolbar.css";

import { log } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Tabs } from "@synnaxlabs/lyra/tabs";
import { Log, Panel as PPanel, Project } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Channels } from "@/feature/log/toolbar/Channels";
import { Properties } from "@/feature/log/toolbar/Properties";
import { Core } from "@/platform/core";
import { CSS } from "@/platform/css";
import { Export } from "@/platform/export";
import type { Panel } from "@/platform/panel";
import { Toolbar as Base } from "@/platform/toolbar";
import { Session } from "@/session";

const Internal = (): ReactElement => {
  const dispatch = Session.useDispatch();
  const selected = Session.Log.useSelectSelectedToolbarTab();
  const name = Log.useName();
  const project = Log.useProject();
  const key = Log.useKey();
  const handleTabSelect = (tab: string) =>
    dispatch(
      Session.Log.setSelectedToolbarTab({
        key,
        tab: tab as Session.Log.ToolbarTab,
      }),
    );

  return (
    <Base.Content className={CSS.B("log-toolbar")}>
      <Tabs.Frame value={selected} onChange={handleTabSelect} grow>
        <Base.Header>
          <Base.Title>
            <Icon.Log />
            {name}
          </Base.Title>
          <Flex.Box x align="center" empty>
            <Flex.Box x gap="small" className={CSS.BE("log-toolbar", "actions")}>
              <Export.ToolbarButton id={log.resourceID(key)} />
              <Core.CopyLinkToolbarButton
                name={name}
                resourceID={log.resourceID(key)}
              />
            </Flex.Box>
            <Tabs.Selector sizing="content">
              <Tabs.Tab itemKey="channels">Channels</Tabs.Tab>
              <Tabs.Tab itemKey="properties">Properties</Tabs.Tab>
            </Tabs.Selector>
          </Flex.Box>
        </Base.Header>
        <Base.Body>
          <Project.DocumentProvider value={project}>
            <Tabs.Content itemKey="channels">
              <Channels />
            </Tabs.Content>
            <Tabs.Content itemKey="properties">
              <Properties />
            </Tabs.Content>
          </Project.DocumentProvider>
        </Base.Body>
      </Tabs.Frame>
    </Base.Content>
  );
};

export const Toolbar: Panel.Toolbar = () => {
  const { key } = PPanel.useTabResource();
  return (
    <Log.Suspended logKey={key}>
      <Internal />
    </Log.Suspended>
  );
};

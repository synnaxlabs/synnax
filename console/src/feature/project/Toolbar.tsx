// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { project } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import type { ReactElement } from "react";

import { Empty } from "@/platform/empty";
import type { Nav } from "@/platform/nav";
import { Selector } from "@/platform/selector";
import { Toolbar } from "@/platform/toolbar";
import { Tree } from "@/platform/tree";
import { Session } from "@/session";

const Actions = (): ReactElement => {
  const openSelector = Selector.useOpenTab();
  return (
    <Toolbar.Actions>
      <Toolbar.CreateAction
        onClick={() => openSelector()}
        tooltip="Create visualization"
      />
    </Toolbar.Actions>
  );
};

const EmptyContent = (): ReactElement => {
  const openSelector = Selector.useOpenTab();
  return (
    <Empty.Action
      message="No visualizations"
      action="Create visualization"
      onClick={() => openSelector()}
    />
  );
};

const Content = (): ReactElement => {
  const key = Session.Project.useSelectSelected();
  return (
    <Toolbar.Content>
      <Toolbar.Header>
        <Toolbar.Title>
          <Icon.Visualize />
          Visualizations
        </Toolbar.Title>
        <Actions />
      </Toolbar.Header>
      <Toolbar.Body>
        {/* The tree keeps its store across renders, so a new project remounts it. */}
        <Tree.Tree
          key={key}
          root={project.resourceID(key)}
          emptyContent={<EmptyContent />}
        />
      </Toolbar.Body>
    </Toolbar.Content>
  );
};

/** Lists the visualizations of the open project, in its folders. */
export const TOOLBAR: Nav.Toolbar = {
  // Windows store the open toolbar and custom shortcuts by this key.
  key: "project",
  icon: <Icon.Visualize />,
  content: <Content />,
  tooltip: "Visualizations",
  name: "visualizations",
  keys: ["W"],
  initialSize: 300,
  sizeBounds: { lower: 175, upper: 400 },
};

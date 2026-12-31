// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { project, type resource } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Access, Project } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { CoreScope } from "@/platform/core-scope";
import { Empty } from "@/platform/empty";
import type { Nav } from "@/platform/nav";
import { Panel } from "@/platform/panel";
import { Selector } from "@/platform/selector";
import { Toolbar } from "@/platform/toolbar";
import { Tree } from "@/platform/tree";
import { Session } from "@/session";

const TYPE_IDS: resource.ID[] = Project.VISUALIZATION_TYPES.map((type) => ({
  type,
  key: "",
}));

// The same test as the picker's: a tab can open, and one type can be created.
const useCanCreate = (): boolean => {
  const canOpenTab = Panel.useCanOpenTab() === true;
  const creatable = Access.useCreatable(TYPE_IDS);
  return canOpenTab && creatable.length > 0;
};

const Actions = (): ReactElement | null => {
  const openSelector = Selector.useOpenVisualizationTab();
  if (!useCanCreate()) return null;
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
  const openSelector = Selector.useOpenVisualizationTab();
  const canCreate = useCanCreate();
  return (
    <Empty.Action
      message="No visualizations"
      action={canCreate ? "Create visualization" : undefined}
      onClick={() => openSelector()}
    />
  );
};

const Content = (): ReactElement => {
  const key = Session.Project.useSelectSelected();
  const partners = CoreScope.usePartners().map(
    ({ core, client, project: partner }) => ({
      core,
      client,
      root: project.resourceID(partner),
    }),
  );
  return (
    <Toolbar.Content>
      <Toolbar.Header>
        <Toolbar.Title>
          <Icon.Visualization />
          Visualizations
          <CoreScope.AwaySign />
        </Toolbar.Title>
        <Actions />
      </Toolbar.Header>
      <Toolbar.Body>
        <Tree.Tree
          root={project.resourceID(key)}
          partners={partners}
          emptyContent={<EmptyContent />}
          rootDroppable
        />
      </Toolbar.Body>
    </Toolbar.Content>
  );
};

/** Lists the visualizations of the open project, in its groups. */
export const TOOLBAR: Nav.Toolbar = {
  // Windows store the open toolbar and custom shortcuts by this key.
  key: "project",
  icon: <Icon.Visualization />,
  content: <Content />,
  tooltip: "Visualizations",
  name: "visualizations",
  keys: ["Alt+W"],
  initialSize: 300,
  sizeBounds: { lower: 175, upper: 400 },
};

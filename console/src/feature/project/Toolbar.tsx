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
import { Access } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { listTreeRoot } from "@/feature/project/tree";
import { Empty } from "@/platform/empty";
import type { Nav } from "@/platform/nav";
import { Project as PlatformProject } from "@/platform/project";
import { Toolbar } from "@/platform/toolbar";
import { Tree } from "@/platform/tree";

const Actions = (): ReactElement | null => {
  const openCreate = PlatformProject.useCreateModal();
  const hasCreatePermission = Access.useCreateGranted(project.TYPE_RESOURCE_ID);
  if (!hasCreatePermission) return null;
  return (
    <Toolbar.Actions>
      <Toolbar.CreateAction onClick={() => openCreate()} tooltip="Create project" />
    </Toolbar.Actions>
  );
};

const Content = (): ReactElement => (
  <Toolbar.Content>
    <Toolbar.Header>
      <Toolbar.Title>
        <Icon.Project />
        Projects
      </Toolbar.Title>
      <Actions />
    </Toolbar.Header>
    <Toolbar.Body>
      <Body />
    </Toolbar.Body>
  </Toolbar.Content>
);

const Body = (): ReactElement => (
  <Tree.Tree
    root={project.TYPE_RESOURCE_ID}
    listRoot={listTreeRoot}
    emptyContent={<EmptyContent />}
  />
);

const EmptyContent = () => {
  const openCreate = PlatformProject.useCreateModal();
  const hasCreatePermission = Access.useCreateGranted(project.TYPE_RESOURCE_ID);
  const handleClick = () => openCreate();
  return (
    <Empty.Action
      message="No projects found"
      action={hasCreatePermission ? "Create project" : undefined}
      onClick={handleClick}
    />
  );
};

export const TOOLBAR: Nav.Toolbar = {
  key: "project",
  icon: <Icon.Project />,
  content: <Content />,
  tooltip: "Projects",
  name: "projects",
  keys: ["W"],
  initialSize: 300,
  sizeBounds: { lower: 175, upper: 400 },
};

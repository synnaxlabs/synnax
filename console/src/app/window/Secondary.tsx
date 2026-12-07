// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/app/window/Secondary.css";

import { Flex } from "@synnaxlabs/lyra/flex";
import type { ReactElement } from "react";

import { Command } from "@/app/command";
import { Menu } from "@/app/menu";
import { Mosaic } from "@/app/mosaic";
import { Nav } from "@/app/nav";
import { Guard } from "@/app/window/guard";
import { Panel } from "@/feature/panel";
import { CSS } from "@/platform/css";

// Tear-off reads the required project selectors, so it mounts inside the guard.
const ProjectSideEffect = (): null => {
  Panel.useTearOff();
  return null;
};

/**
 * Secondary is the shell for every non-main window: a panel viewport with the selector
 * strip and the visualization toolbar, and none of the main window's remaining chrome.
 */
export const Secondary = (): ReactElement => {
  const menu = Menu.useCommandKeys();
  return (
    <>
      <Command.Handlers menu={menu} />
      <Command.Sheet />
      <Menu.Bar />
      <Guard.Guard>
        <Command.WorkspaceHandlers menu={menu} />
        <ProjectSideEffect />
        <Nav.Bar.Top secondary />
        <Flex.Box gap="small" grow className={CSS.B("secondary")}>
          <Mosaic.Mosaic />
          <Nav.Drawer.Bottom />
        </Flex.Box>
      </Guard.Guard>
    </>
  );
};

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/app/window/Primary.css";

import { Flex } from "@synnaxlabs/lyra/flex";
import { Code, OS } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Command } from "@/app/command";
import { Link } from "@/app/link";
import { Menu } from "@/app/menu";
import { Mosaic } from "@/app/mosaic";
import { Nav } from "@/app/nav";
import { Notifications } from "@/app/notifications";
import { Guard } from "@/app/window/guard";
import { Device } from "@/feature/device";
import { EtherCAT } from "@/feature/ethercat";
import { LabJack } from "@/feature/labjack";
import { NI } from "@/feature/ni";
import { Panel } from "@/feature/panel";
import { Persist } from "@/feature/persist";
import { Project } from "@/feature/project";
import { FLAGS } from "@/flags";
import { CSS } from "@/platform/css";
import { Session } from "@/session";

const useListenForEtherCATSlaves = FLAGS.typedEtherCATDevices
  ? EtherCAT.Slave.useListenForChanges
  : () => {};

const useListenForLabJackDevices = FLAGS.typedLabJackDevices
  ? LabJack.Device.useListenForChanges
  : () => {};

const useListenForNIDevices = FLAGS.typedNIDevices
  ? NI.Device.useListenForChanges
  : () => {};

const SideEffect = (): null => {
  Device.useListenForChanges();
  useListenForEtherCATSlaves();
  useListenForNIDevices();
  useListenForLabJackDevices();
  EtherCAT.Device.useListenForReplacements();
  Notifications.useForward();
  Link.useDeep();
  Persist.useStoreStatus();
  return null;
};

// Mounts inside the guard: tear-off and the tab title read the required project
// selectors, and the Monaco preload waits until the workspace has started.
const ProjectSideEffect = (): null => {
  Panel.useTearOff();
  Project.useBrowserTabTitle();
  Code.usePreload();
  return null;
};

/**
 * The center of it all. This is the main layout for the Synnax Console. Try to keep
 * this component as simple, presentational, and navigable as possible.
 */
export const Primary = (): ReactElement => {
  const os = OS.use();
  const fullWidthTop = os === "macOS" && Session.Runtime.ENGINE === "tauri";
  const menu = Menu.useCommandKeys();
  return (
    <>
      <SideEffect />
      <Command.Handlers menu={menu} />
      <Command.Sheet />
      <Menu.Bar />
      <Guard.Guard>
        <Command.WorkspaceHandlers menu={menu} />
        <ProjectSideEffect />
        <div
          className={CSS.cls(
            CSS.BE("main", "workspace"),
            fullWidthTop && CSS.M("full-width-top"),
          )}
        >
          <Nav.Bar.Top />
          <Nav.Bar.Left />
          <Flex.Box y gap="small" className={CSS.BE("main", "content")}>
            <Flex.Box x gap="small" grow className={CSS.BE("main", "row")}>
              <Nav.Drawer.Left />
              <Mosaic.Mosaic />
            </Flex.Box>
            <Nav.Drawer.Bottom />
          </Flex.Box>
        </div>
      </Guard.Guard>
    </>
  );
};

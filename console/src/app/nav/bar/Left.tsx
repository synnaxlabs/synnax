// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Nav } from "@synnaxlabs/lyra/nav";
import type { ReactElement } from "react";

import { useBottomActions } from "@/app/nav/bar/bottom";
import { Palette } from "@/app/palette";
import { Toolbars } from "@/app/toolbars";
import { Project } from "@/feature/project";
import { Nav as PlatformNav } from "@/platform/nav";
import { Session } from "@/session";

const BottomMenu = () => {
  const visible = Session.Nav.useSelectBottomVisible();
  const { select, toggle, pin, startHover, stopHover } = useBottomActions();
  return (
    <PlatformNav.Menu
      items={Toolbars.BOTTOM}
      selected={visible ? Toolbars.BOTTOM.key : undefined}
      onSelect={select}
      onToggle={toggle}
      onPin={pin}
      onStartHover={startHover}
      onStopHover={stopHover}
    />
  );
};

const LeftMenu = () => {
  const dispatch = Session.useDispatch();
  const selected = Session.Nav.useSelectLeftSelected();
  const handleSelect = (key: string) => dispatch(Session.Nav.selectLeft({ key }));
  const handleToggle = (key: string) => dispatch(Session.Nav.toggleLeft({ key }));
  const handlePin = (key: string) => dispatch(Session.Nav.pinLeft({ key }));
  const handleStartover = (key: string) =>
    dispatch(Session.Nav.startLeftHover({ key }));
  const handleStopHover = () => dispatch(Session.Nav.stopLeftHover({}));
  return (
    <PlatformNav.Menu
      items={Toolbars.LEFT}
      selected={selected}
      onSelect={handleSelect}
      onToggle={handleToggle}
      onPin={handlePin}
      onStartHover={handleStartover}
      onStopHover={handleStopHover}
    />
  );
};

export interface LeftProps {
  /** Replaces the project picker. */
  selector?: ReactElement;
  /** Replaces the button that opens the palette. */
  palette?: ReactElement;
}

const SELECTOR = <Project.Selector />;
const PALETTE = <Palette.Palette />;

export const Left = ({
  selector = SELECTOR,
  palette = PALETTE,
}: LeftProps): ReactElement => (
  <PlatformNav.Bar
    location="left"
    size="var(--console-left-bar-size)"
    data-tauri-drag-region
  >
    <Nav.Bar.Start bordered align="center" data-tauri-drag-region>
      {selector}
    </Nav.Bar.Start>
    <Nav.Bar.Content align="center" data-tauri-drag-region>
      {palette}
      <LeftMenu />
    </Nav.Bar.Content>
    <Nav.Bar.End bordered data-tauri-drag-region>
      <BottomMenu />
    </Nav.Bar.End>
  </PlatformNav.Bar>
);

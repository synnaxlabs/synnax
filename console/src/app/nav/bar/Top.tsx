// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { Nav } from "@synnaxlabs/lyra/nav";
import { OS } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Library } from "@/app/library";
import { useBottomActions } from "@/app/nav/bar/bottom";
import { Settings } from "@/app/settings";
import { Toolbars } from "@/app/toolbars";
import { Core } from "@/feature/core";
import { Docs } from "@/feature/docs";
import { Embedded } from "@/feature/embedded";
import { Panel } from "@/feature/panel";
import { CSS } from "@/platform/css";
import { Linked } from "@/platform/linked";
import { Nav as PlatformNav } from "@/platform/nav";
import { Version } from "@/platform/version";
import { Window } from "@/platform/window";

const BottomToggleButton = (): ReactElement => {
  const { select, toggle, pin, startHover, stopHover } = useBottomActions();
  const { onClick, onMouseEnter, onMouseLeave } = PlatformNav.useItem({
    command: PlatformNav.toggleCommand(Toolbars.BOTTOM),
    bar: "top",
    onStartHover: startHover,
    onStopHover: stopHover,
    onToggle: toggle,
    onPin: pin,
  });
  const handleClick = () => {
    onClick();
    select();
  };
  return (
    <Button.Button
      variant="outlined"
      className={CSS.BE("nav", "controls-button")}
      onClick={handleClick}
      onMouseEnter={onMouseEnter}
      onMouseLeave={onMouseLeave}
      justify="center"
      color={9}
      weight={450}
      shortcut={PlatformNav.toggleCommand(Toolbars.BOTTOM)}
    >
      {Toolbars.BOTTOM.icon}
      Controls
    </Button.Button>
  );
};

interface EndProps extends Pick<TopProps, "secondary"> {}

/** The end of the top bar: what acts on one Core, or on the whole Console. */
export const TopEnd = ({ secondary = false }: EndProps): ReactElement => {
  const os = OS.use();
  return (
    <>
      <Core.SavingIndicator />
      {secondary ? (
        os === "macOS" && <BottomToggleButton />
      ) : (
        <>
          <Version.Badge />
          {DESKTOP && <Embedded.ConnectButton />}
          <Docs.OpenButton />
          <Library.Button />
          <Settings.Button />
          {DESKTOP ? (
            <Embedded.Indicator />
          ) : (
            <Core.Badge
              accountItems={<Settings.AccountItems />}
              coreItems={<Settings.CoreItems />}
            />
          )}
        </>
      )}
    </>
  );
};

export interface TopProps {
  /** Renders the bar of a secondary window: it hides the version badge, the Docs,
   * Library, and Settings buttons, and the Core or embedded Core controls, and shows
   * the Controls toggle on macOS and Windows. */
  secondary?: boolean;
  /** Replaces the strip of panels. */
  strip?: ReactElement;
  /** Replaces the end of the bar. */
  end?: ReactElement;
}

const STRIP = <Panel.Selector />;

export const Top = ({
  secondary = false,
  strip = STRIP,
  end,
}: TopProps): ReactElement => {
  const os = OS.use();
  return (
    <PlatformNav.Bar
      location="top"
      size="var(--console-top-bar-size)"
      data-tauri-drag-region
    >
      <Nav.Bar.Start data-tauri-drag-region gap="large">
        <Window.Controls visibleIfOS="macOS" forceOS={os} />
        {secondary && os === "Windows" && <BottomToggleButton />}
        {strip}
      </Nav.Bar.Start>
      <Nav.Bar.Content data-tauri-drag-region grow>
        <Linked.OptionSwitch />
      </Nav.Bar.Content>
      <Nav.Bar.End justify="end" align="center" data-tauri-drag-region gap="small">
        {end ?? <TopEnd secondary={secondary} />}
        <Window.Controls visibleIfOS="Windows" forceOS={os} />
      </Nav.Bar.End>
    </PlatformNav.Bar>
  );
};

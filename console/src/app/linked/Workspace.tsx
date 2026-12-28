// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/app/linked/Workspace.css";

import { Divider } from "@synnaxlabs/lyra/divider";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Portal } from "@synnaxlabs/lyra/portal";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Fragment, type PropsWithChildren, type ReactElement } from "react";

import { Command } from "@/app/command";
import { CoreLabel } from "@/app/linked/CoreLabel";
import { Group } from "@/app/linked/Groups";
import { ForeignDrag, LostLink } from "@/app/linked/Notice";
import { ProjectSelector } from "@/app/linked/ProjectSelector";
import { Ready, Scope } from "@/app/linked/Scope";
import { Switcher } from "@/app/linked/Switcher";
import { Waiting, WaitingGroup } from "@/app/linked/Waiting";
import { Mosaic } from "@/app/mosaic";
import { Nav } from "@/app/nav";
import { Palette } from "@/app/palette";
import { Toolbars } from "@/app/toolbars";
import { Panel } from "@/feature/panel";
import { Project } from "@/feature/project";
import { CSS } from "@/platform/css";
import { Nav as PlatformNav } from "@/platform/nav";
import { Toolbar } from "@/platform/toolbar";
import { Session } from "@/session";

type Part =
  | "strip"
  | "selector"
  | "palette"
  | "left"
  | "mosaic"
  | "bottom"
  | "end"
  | "window"
  | "branch";

const partKey = (part: Part, core: string): string => `${part}:${core}`;

interface OutProps {
  part: Part;
  core: string;
}

const Out = ({ part, core }: OutProps): ReactElement => (
  <Portal.Out itemKey={partKey(part, core)} className={CSS.B("core-part")} />
);

/** The panels of the enclosing Core, with what a person must know about its link. */
const Panels = (): ReactElement => {
  const core = Session.Linked.useKey();
  const { lostAt } = Session.Linked.useLink(core);
  return (
    <div
      className={CSS.cls(
        CSS.B("core-panels"),
        lostAt != null && CSS.BM("core-panels", "lost"),
      )}
    >
      <div className={CSS.BE("core-panels", "body")}>
        <Ready fallback={<Waiting name={Session.Linked.nameOf(core)} />}>
          <Mosaic.Mosaic />
        </Ready>
      </div>
      <LostLink />
      <ForeignDrag />
    </div>
  );
};

interface LayoutProps {
  top: ReactElement;
  rail: ReactElement;
  left: ReactElement;
  panels: ReactElement;
  bottom?: ReactElement;
}

const Layout = ({ top, rail, left, panels, bottom }: LayoutProps): ReactElement => (
  <>
    {top}
    {rail}
    <Flex.Box y gap="small" className={CSS.BE("main", "content")}>
      <Flex.Box x gap="small" grow className={CSS.BE("main", "row")}>
        <Nav.Drawer.Left>{left}</Nav.Drawer.Left>
        {panels}
      </Flex.Box>
      <Nav.Drawer.Bottom>{bottom}</Nav.Drawer.Bottom>
    </Flex.Box>
  </>
);

const useLeftToolbar = (): PlatformNav.Toolbar | undefined => {
  const { selected } = Session.Nav.useSelectLeft();
  const visible = PlatformNav.useVisibleKeys(Toolbars.LEFT);
  return Toolbars.LEFT.find((i) => i.key === selected && visible.has(i.key));
};

interface CoreProps {
  core: Session.Linked.Core;
  menu: string[];
}

const Handlers = ({
  core,
  menu,
  children,
}: PropsWithChildren<CoreProps>): ReactElement => (
  <Shortcut.Area active={Session.Linked.useActive() === core.key}>
    <Ready fallback={null}>
      <Command.WorkspaceHandlers menu={menu} />
    </Ready>
    {children}
  </Shortcut.Area>
);

// Option 1: a panel belongs to a Core.

interface PanelPartsProps extends CoreProps {
  left?: PlatformNav.Toolbar;
}

/**
 * Renders the parts of the window that belong to one Core inside the scope of the Core.
 * Each part goes to its place in the window through a portal.
 */
const PanelParts = ({ core, menu, left }: PanelPartsProps): ReactElement => {
  const active = Session.Linked.useActive() === core.key;
  const parts: Partial<Record<Part, ReactElement>> = {
    strip: (
      <>
        <CoreLabel core={core} />
        <Ready fallback={null}>
          <Panel.Selector active={active} />
        </Ready>
      </>
    ),
    selector: (
      <Ready fallback={null}>
        <Project.Selector />
      </Ready>
    ),
    palette: <Palette.Palette />,
    left: (
      <Group>
        <Ready fallback={<WaitingGroup name={core.name} />}>{left?.content}</Ready>
      </Group>
    ),
    mosaic: <Panels />,
    bottom: <Ready fallback={null}>{Toolbars.BOTTOM.content}</Ready>,
    end: <Nav.Bar.TopEnd />,
  };
  return (
    <Handlers core={core} menu={menu}>
      {Object.entries(parts).map(([part, content]) => (
        <Portal.In key={part} itemKey={partKey(part as Part, core.key)}>
          {content}
        </Portal.In>
      ))}
    </Handlers>
  );
};

const Strip = (): ReactElement => {
  const active = Session.Linked.useActive();
  return (
    <Flex.Box x align="center" gap="medium" empty={false} className={CSS.B("strip")}>
      {Session.Linked.CORES.map(({ key }, i) => (
        <Fragment key={key}>
          {i > 0 && <Divider.Divider y className={CSS.BE("strip", "divider")} />}
          <div
            className={CSS.cls(
              CSS.BE("strip", "group"),
              key === active && CSS.BEM("strip", "group", "active"),
            )}
          >
            <Out part="strip" core={key} />
          </div>
        </Fragment>
      ))}
    </Flex.Box>
  );
};

const PanelsWindow = ({ menu }: WorkspaceProps): ReactElement => {
  const active = Session.Linked.useActive();
  const left = useLeftToolbar();
  return (
    <>
      <Layout
        top={<Nav.Bar.Top strip={<Strip />} end={<Out part="end" core={active} />} />}
        rail={
          <Nav.Bar.Left
            selector={<Out part="selector" core={active} />}
            palette={<Out part="palette" core={active} />}
          />
        }
        left={
          <div className={CSS.B("core-groups")}>
            {left != null && (
              <Toolbar.Header>
                <Toolbar.Title>
                  {left.icon}
                  {left.tooltip}
                </Toolbar.Title>
              </Toolbar.Header>
            )}
            {Session.Linked.CORES.map(({ key }) => (
              <Out key={key} part="left" core={key} />
            ))}
          </div>
        }
        panels={<Out part="mosaic" core={active} />}
        bottom={<Out part="bottom" core={active} />}
      />
      {Session.Linked.CORES.map((core) => (
        <Scope key={core.key} core={core}>
          <PanelParts core={core} menu={menu} left={left} />
        </Scope>
      ))}
    </>
  );
};

// Option 2: the window switches Core. Option 3: its project does.

const CoreWindow = ({ core, menu }: CoreProps): ReactElement => {
  const active = Session.Linked.useActive() === core.key;
  const left = useLeftToolbar();
  const others = Session.Linked.CORES.filter(({ key }) => key !== core.key);
  const switches = Session.Linked.useOption() === "window";
  const waiting = <WaitingGroup name={core.name} />;
  return (
    <Handlers core={core} menu={menu}>
      <Portal.In itemKey={partKey("window", core.key)}>
        <Layout
          top={
            <Nav.Bar.Top
              strip={
                <>
                  {switches && <Switcher />}
                  <Ready fallback={null}>
                    <Panel.Selector />
                  </Ready>
                </>
              }
            />
          }
          rail={
            <Nav.Bar.Left
              selector={
                switches ? (
                  <Ready fallback={null}>
                    <Project.Selector />
                  </Ready>
                ) : (
                  <ProjectSelector />
                )
              }
            />
          }
          left={
            <div className={CSS.B("core-groups")}>
              <div className={CSS.BE("core-groups", "content")}>
                <Ready fallback={waiting}>{left?.content}</Ready>
              </div>
              {switches &&
                active &&
                left?.key === Project.TOOLBAR.key &&
                others.map(({ key }) => <Out key={key} part="branch" core={key} />)}
            </div>
          }
          panels={<Panels />}
          bottom={<Ready fallback={null}>{Toolbars.BOTTOM.content}</Ready>}
        />
      </Portal.In>
      {switches && !active && (
        <Portal.In itemKey={partKey("branch", core.key)}>
          <Group>
            <Ready fallback={waiting}>{Project.TOOLBAR.content}</Ready>
          </Group>
        </Portal.In>
      )}
    </Handlers>
  );
};

const SwitchingWindow = ({ menu }: WorkspaceProps): ReactElement => (
  <>
    <Out part="window" core={Session.Linked.useActive()} />
    {Session.Linked.CORES.map((core) => (
      <Scope key={core.key} core={core}>
        <CoreWindow core={core} menu={menu} />
      </Scope>
    ))}
  </>
);

export interface WorkspaceProps {
  menu: string[];
}

/** The workspace of a window that works on several Cores. */
export const Workspace = ({ menu }: WorkspaceProps): ReactElement => (
  <Portal.Context>
    {Session.Linked.useOption() === "panels" ? (
      <PanelsWindow menu={menu} />
    ) : (
      <SwitchingWindow menu={menu} />
    )}
  </Portal.Context>
);

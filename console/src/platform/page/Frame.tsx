// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/page/Frame.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { useResize } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Text } from "@synnaxlabs/lyra/text";
import { box } from "@synnaxlabs/x";
import { type ReactElement, Suspense, useLayoutEffect, useState } from "react";

import { CSS } from "@/platform/css";
import type { Group } from "@/platform/page/section";
import { Session } from "@/session";

const useVisibleGroups = (groups: Group[]): Group[] => {
  "use no memo"; // Calls a hook per section, so the group list sets the hook order.
  const sections = groups.flatMap((group) => group.sections);
  const visibilities = sections.map((section) => section.useVisible?.() ?? true);
  const visible = new Set(sections.filter((_, i) => visibilities[i]));
  return groups
    .map((group) => ({
      ...group,
      sections: group.sections.filter((s) => visible.has(s)),
    }))
    .filter((group) => group.sections.length > 0);
};

// Below this width, the section list always shows only its icons.
const NARROW_WIDTH = 800;

interface EndFlashSideEffectProps extends Pick<FrameProps, "page"> {
  /** The section on screen, which is not always the one that the session holds. */
  section?: string;
}

/**
 * Ends the flash of the tab when the page shows another section or item. That change
 * already shows that the open worked. It runs before the paint, so no flash shows.
 */
const EndFlashSideEffect = ({ page, section }: EndFlashSideEffectProps): null => {
  const item = Session.Nav.useSelectItem(page);
  const dispatch = Session.useDispatch();
  useLayoutEffect(() => {
    dispatch(Session.Panel.endFlash({}));
  }, [section, item]);
  return null;
};

/** A way out of the page, such as back to the project list. */
export interface Back {
  /** Where the button goes, which is its label. */
  name: string;
  onClick: () => void;
}

export interface FrameProps {
  /** The page that the frame renders, which keeps its own selected section. */
  page: Session.Nav.Page;
  /** The name of the page, which labels its section list. */
  name: string;
  /** A module-level constant, since each section's visibility hook runs in order. */
  groups: Group[];
  /** Shows a back button above the sections. */
  back?: Back;
}

/**
 * Renders a page of sections, such as Settings: the section list on the left and the
 * selected section on the right. The window keeps the selected section of each page,
 * and shows the first section the user can use when it has none or cannot use it.
 */
export const Frame = ({ page, name, groups, back }: FrameProps): ReactElement => {
  const visible = useVisibleGroups(groups);
  const sections = visible.flatMap((group) => group.sections);
  const selected = Session.Nav.useSelectSection(page);
  const dispatch = Session.useDispatch();
  const [narrow, setNarrow] = useState(false);
  const [collapsed, setCollapsed] = useState(false);
  const ref = useResize<HTMLDivElement>(
    (b) => {
      const width = box.width(b);
      // A hidden tab measures 0, which is not a narrow pane.
      if (width > 0) setNarrow(width < NARROW_WIDTH);
    },
    { triggers: ["x"] },
  );
  const rail = narrow || collapsed;
  const toggleLabel = collapsed ? "Expand sidebar" : "Collapse sidebar";
  const setSelected = (section: string): void => {
    dispatch(Session.Nav.selectSection({ page, section }));
  };
  const section = sections.find(({ key }) => key === selected) ?? sections[0];
  return (
    <Flex.Box x full empty ref={ref} className={CSS.B("page")}>
      <EndFlashSideEffect page={page} section={section?.key} />
      <Flex.Box
        el="nav"
        aria-label={name}
        empty
        bordered
        rounded={rail ? "medium" : "huge"}
        background={1}
        className={CSS.cls(
          CSS.BE("page", "nav"),
          narrow && CSS.BEM("page", "nav", "narrow"),
          rail && CSS.BEM("page", "nav", "rail"),
        )}
      >
        {back != null && (
          <Button.Button
            variant="text"
            level="p"
            overflow="nowrap"
            gap="medium"
            textColor={9}
            aria-label={back.name}
            tooltip={back.name}
            tooltipLocation="right"
            hideTooltip={!rail}
            onClick={back.onClick}
            className={CSS.cls(CSS.BE("page", "nav-item"), CSS.BE("page", "back"))}
          >
            <Icon.Arrow.Left />
            <span className={CSS.BE("page", "nav-name")}>{back.name}</span>
          </Button.Button>
        )}
        {!narrow && (
          <Button.Button
            variant="text"
            size="small"
            aria-label={toggleLabel}
            tooltip={toggleLabel}
            tooltipLocation="right"
            aria-expanded={!collapsed}
            onClick={() => setCollapsed((prev) => !prev)}
            className={CSS.BE("page", "toggle")}
          >
            <Icon.Sidebar />
          </Button.Button>
        )}
        <Menu.Menu value={section?.key} onChange={setSelected}>
          {visible.map(({ key, name, sections }) => (
            <Flex.Box y key={key} gap="tiny" className={CSS.BE("page", "nav-group")}>
              <Text.Text
                level="small"
                color={9}
                className={CSS.BE("page", "nav-heading")}
              >
                {name}
              </Text.Text>
              {sections.map(({ key, name, icon }) => (
                <Menu.Item
                  key={key}
                  itemKey={key}
                  gap="medium"
                  aria-label={name}
                  tooltip={name}
                  tooltipLocation="right"
                  hideTooltip={!rail}
                  className={CSS.BE("page", "nav-item")}
                >
                  {icon}
                  <span className={CSS.BE("page", "nav-name")}>{name}</span>
                </Menu.Item>
              ))}
            </Flex.Box>
          ))}
        </Menu.Menu>
      </Flex.Box>
      <div className={CSS.BE("page", "section")}>
        {section != null && (
          <Flex.Box
            y
            className={CSS.cls(
              CSS.BE("page", "content"),
              section.fills && CSS.BEM("page", "content", "fills"),
            )}
          >
            <Flex.Box
              x
              align="center"
              justify="between"
              className={CSS.BE("page", "title")}
            >
              <Text.Text level="h3" gap="medium">
                {section.icon}
                {section.name}
              </Text.Text>
              {section.Actions != null && <section.Actions />}
            </Flex.Box>
            <Suspense fallback={null}>
              <section.Content />
            </Suspense>
          </Flex.Box>
        )}
      </div>
    </Flex.Box>
  );
};

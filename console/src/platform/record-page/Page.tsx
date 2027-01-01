// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/record-page/Page.css";

import { Button } from "@synnaxlabs/lyra/button";
import type { Component } from "@synnaxlabs/lyra/component";
import { context } from "@synnaxlabs/lyra/context";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Text } from "@synnaxlabs/lyra/text";
import {
  type MouseEvent,
  type ReactElement,
  type ReactNode,
  type RefObject,
  useRef,
} from "react";

import { CSS } from "@/platform/css";

export interface PageProps {
  /** The key of the record, which the menu gets for a right click on the page. */
  itemKey: string;
  /** The menu of the record, and of a parent in the header. */
  menu: Component.RenderProp<Menu.ContextMenuMenuProps>;
  children: ReactNode;
}

// Only a crumb names another record. A list item, whose id is its own key, is a part of
// the page.
const keysOf = (
  { keys, target }: Menu.ContextMenuMenuProps,
  pageKey: string,
): string[] =>
  target == null || target.id === "" || target.dataset.menuKey != null
    ? keys
    : [pageKey];

const [NameContext, useNameContext] = context.create<
  RefObject<HTMLInputElement | null>
>({ displayName: "RecordPage.NameContext", providerName: "RecordPage.Page" });

/** @returns the ref for the input in the header that holds the name of the record. */
export const useNameRef = (): RefObject<HTMLInputElement | null> =>
  useNameContext("RecordPage.useNameRef");

/** @returns a function that scrolls to the name of the record and selects it. */
export const useFocusName = (): (() => void) => {
  const ref = useNameContext("RecordPage.useFocusName");
  return () => {
    ref.current?.focus();
    ref.current?.select();
  };
};

/** The page of one record: a header, then its sections, in one scrolling column. */
export const Page = ({ itemKey, menu, children }: PageProps): ReactElement => {
  const menuProps = Menu.useContextMenu();
  const nameRef = useRef<HTMLInputElement>(null);
  const handleContextMenu = (e: MouseEvent<HTMLDivElement>): void => {
    // React bubbles a right click in a dialog that the page opened up to the page.
    if (e.target instanceof Node && e.currentTarget.contains(e.target))
      menuProps.open(e);
  };
  return (
    <NameContext value={nameRef}>
      <Menu.ContextMenu
        menu={(props) => menu({ ...props, keys: keysOf(props, itemKey) })}
        {...menuProps}
      >
        <div
          className={CSS.cls(CSS.BE("record-page", "scroll"), Menu.CONTEXT_TARGET)}
          data-menu-key={itemKey}
          onContextMenu={handleContextMenu}
        >
          <Flex.Box y empty className={CSS.B("record-page")}>
            {children}
          </Flex.Box>
        </div>
      </Menu.ContextMenu>
    </NameContext>
  );
};

const CloseOnPick = ({ children }: { children: ReactNode }): ReactElement => {
  const { close } = Dialog.useContext();
  // An item acts on its own click before the menu closes.
  return (
    <Flex.Box y gap="tiny" onClick={close}>
      {children}
    </Flex.Box>
  );
};

export interface MoreProps {
  /** The name of the menu, such as "Range actions". */
  "aria-label": string;
  /** The menu that a right click on the page opens. */
  children: ReactNode;
}

/** The button of the header that opens the menu of the record. */
export const More = ({ children, ...rest }: MoreProps): ReactElement => (
  <Dialog.Frame>
    <Dialog.Trigger
      hideCaret
      variant="text"
      textColor={9}
      tooltip="More"
      tooltipLocation="bottom"
      aria-label="More"
    >
      <Icon.KebabMenu />
    </Dialog.Trigger>
    <Menu.Dialog className={CSS.BE("record-page", "menu")} {...rest}>
      <CloseOnPick>{children}</CloseOnPick>
    </Menu.Dialog>
  </Dialog.Frame>
);

export interface HeaderProps {
  /** The parents of the record, furthest first, on the line of the actions. */
  crumbs?: ReactElement;
  actions?: ReactNode;
  /** The name of the record, then the facts under it. */
  children: ReactNode;
}

export const Header = ({ crumbs, actions, children }: HeaderProps): ReactElement => (
  <div className={CSS.BE("record-page", "header")}>
    {crumbs != null && (
      <Flex.Box x align="center" className={CSS.BE("record-page", "crumbs")}>
        {crumbs}
      </Flex.Box>
    )}
    <Flex.Box x align="center" gap="small" className={CSS.BE("record-page", "actions")}>
      {actions}
    </Flex.Box>
    {children}
  </div>
);

export interface CrumbProps {
  /** The key of the parent, which the menu of the page gets for a right click. */
  itemKey: string;
  /** Shows before the name, such as the color of the parent. */
  icon?: ReactNode;
  onClick: () => void;
  children: string;
}

/** A parent of the record. A click opens it. */
export const Crumb = ({
  itemKey,
  icon,
  onClick,
  children,
}: CrumbProps): ReactElement => (
  <Button.Button
    data-menu-key={itemKey}
    variant="text"
    size="small"
    textColor={9}
    gap="small"
    className={CSS.cls(CSS.BE("record-page", "crumb"), Menu.CONTEXT_TARGET)}
    onClick={onClick}
  >
    {icon}
    <Text.Text el="span" overflow="fade" weight={500}>
      {children}
    </Text.Text>
  </Button.Button>
);

export const CrumbSeparator = (): ReactElement => (
  <Icon.Caret.Right className={CSS.BE("record-page", "separator")} />
);

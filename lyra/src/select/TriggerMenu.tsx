// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type MouseEvent,
  type ReactElement,
  type Ref,
  type RefObject,
  useImperativeHandle,
  useRef,
} from "react";

import { Dialog } from "@/dialog";
import { Menu } from "@/menu";
import { CONTEXT_TARGET } from "@/menu/types";
import { useHoldKeys } from "@/select/scope";

type MenuProp = NonNullable<Menu.ContextMenuProps["menu"]>;

interface TriggerMenuProps {
  ref: Ref<Menu.ContextMenuOpen>;
  menu: MenuProp;
}

const TriggerMenu = ({ ref, menu }: TriggerMenuProps): ReactElement => {
  const contextMenu = Menu.useContextMenu();
  const { open } = contextMenu;
  useImperativeHandle(ref, () => open);
  const { visible, close } = Dialog.useContext();
  useHoldKeys(contextMenu.visible);
  return (
    <Menu.ContextMenu
      {...contextMenu}
      menu={menu}
      onClick={(e) => {
        // React bubbles the click out of the portal, to an item around the select.
        e.stopPropagation();
        if (visible) close();
      }}
    />
  );
};

/** Return value of {@link useTriggerMenu}. */
export interface UseTriggerMenuReturn {
  /** The menu to render beside the trigger, if it has one. */
  menu: ReactElement | null;
  /** Goes on the box around the chosen items. */
  onContextMenu?: (e: MouseEvent<HTMLElement>) => void;
}

/**
 * Opens the context menu of a chosen item over the trigger that shows it. The trigger
 * gives each item that has the menu the `CONTEXT_TARGET` class and its key in
 * `data-menu-key`. A right click on anything else goes to the surface behind the
 * trigger.
 */
export const useTriggerMenu = (menu?: MenuProp): UseTriggerMenuReturn => {
  const openRef: RefObject<Menu.ContextMenuOpen | null> = useRef(null);
  if (menu == null) return { menu: null };
  return {
    menu: <TriggerMenu ref={openRef} menu={menu} />,
    onContextMenu: (e) => {
      if (!(e.target instanceof Element)) return;
      const item = e.target.closest(`.${CONTEXT_TARGET}`);
      if (item != null && e.currentTarget.contains(item)) openRef.current?.(e);
    },
  };
};

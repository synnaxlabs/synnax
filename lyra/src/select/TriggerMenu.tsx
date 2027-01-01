// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { record } from "@synnaxlabs/x";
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
import {
  type NameEdit,
  useNameEdit,
  type UseNameEditReturn,
} from "@/select/NameEditor";
import { useHoldKeys } from "@/select/scope";

type MenuProp = NonNullable<Menu.ContextMenuProps["menu"]>;

interface TriggerMenuProps {
  ref: Ref<Menu.ContextMenuOpen>;
  menu: MenuProp;
  /** Returns what edits the name of an item in place. Absent in a disabled trigger. */
  editNameOf?: UseNameEditReturn["editNameOf"];
}

const TriggerMenu = ({ ref, menu, editNameOf }: TriggerMenuProps): ReactElement => {
  const contextMenu = Menu.useContextMenu();
  const { open } = contextMenu;
  useImperativeHandle(ref, () => open);
  const { visible, close } = Dialog.useContext();
  useHoldKeys(contextMenu.visible);
  return (
    <Menu.ContextMenu
      {...contextMenu}
      menu={(props) => menu({ ...props, editName: editNameOf?.(props.keys[0]) })}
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
  /** Returns the edit of the name of a chosen item, while there is one. */
  getEdit: (key?: record.Key) => NameEdit | undefined;
}

/**
 * Opens the context menu of a chosen item over the trigger that shows it. The trigger
 * gives each item that has the menu the `CONTEXT_TARGET` class and its key in
 * `data-menu-key`. A right click on anything else goes to the surface behind the
 * trigger.
 */
export const useTriggerMenu = (
  menu?: MenuProp,
  disabled: boolean = false,
): UseTriggerMenuReturn => {
  const openRef: RefObject<Menu.ContextMenuOpen | null> = useRef(null);
  const { edit, editNameOf } = useNameEdit();
  const getEdit: UseTriggerMenuReturn["getEdit"] = (key) =>
    edit != null && edit.key === key?.toString() ? edit : undefined;
  if (menu == null) return { menu: null, getEdit };
  return {
    getEdit,
    menu: (
      <TriggerMenu
        ref={openRef}
        menu={menu}
        // A disabled button takes no keys.
        editNameOf={disabled ? undefined : editNameOf}
      />
    ),
    onContextMenu: (e) => {
      if (!(e.target instanceof Element)) return;
      const item = e.target.closest(`.${CONTEXT_TARGET}`);
      if (item != null && e.currentTarget.contains(item)) openRef.current?.(e);
    },
  };
};

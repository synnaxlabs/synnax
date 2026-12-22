// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import type { ReactElement } from "react";

import {
  ABOUT,
  API_KEYS,
  CERTIFICATES,
  type Item,
  KEYBOARD,
  LICENSE,
  PROFILE,
  SECRETS,
  USERS,
} from "@/app/settings/items";
import { useOpen } from "@/app/settings/tab";
import { Theme } from "@/platform/theme";
import { Session } from "@/session";

export interface MenuItemsProps {
  /** Shows Settings in place, for a screen with no project to open a tab in. */
  onOpen?: () => void;
}

interface SectionItemProps extends MenuItemsProps {
  item: Item;
}

const useVisible = (item: Item): boolean => {
  "use no memo"; // An item always or never has the hook, so the hook order holds.
  return item.useVisible?.() ?? true;
};

const SectionItem = ({ item, onOpen }: SectionItemProps): ReactElement | null => {
  const { key, name, icon } = item;
  const visible = useVisible(item);
  const openTab = useOpen(key);
  const dispatch = Session.useDispatch();
  const { close } = Dialog.useContext();
  if (!visible) return null;
  const handleClick = (): void => {
    close();
    if (onOpen == null) {
      openTab();
      return;
    }
    dispatch(Session.Nav.selectSection({ page: "settings", section: key }));
    onOpen();
  };
  return (
    <Menu.Item itemKey={key} onClick={handleClick}>
      {icon}
      {name}
    </Menu.Item>
  );
};

const ThemeItem = (): ReactElement => {
  const { next, toggle } = Theme.useToggle();
  return (
    <Menu.Item itemKey="theme" onClick={toggle}>
      {next === "light" ? <Icon.LightMode /> : <Icon.DarkMode />}
      {`Switch to ${next} theme`}
    </Menu.Item>
  );
};

/** The items of the account menu that lead to the user's own settings. */
export const AccountItems = (props: MenuItemsProps): ReactElement => (
  <>
    <SectionItem {...props} item={PROFILE} />
    <SectionItem {...props} item={API_KEYS} />
    <Menu.Divider />
    <ThemeItem />
    <SectionItem {...props} item={KEYBOARD} />
  </>
);

/** The items of the Core menu that lead to the settings of the Core. */
export const CoreItems = (props: MenuItemsProps): ReactElement => (
  <>
    <SectionItem {...props} item={ABOUT} />
    <SectionItem {...props} item={USERS} />
    <SectionItem {...props} item={SECRETS} />
    <SectionItem {...props} item={CERTIFICATES} />
    <SectionItem {...props} item={LICENSE} />
  </>
);

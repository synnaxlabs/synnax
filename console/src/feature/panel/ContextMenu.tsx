// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { panel, query } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Access, Panel, Synnax } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import {
  CLOSE_TAB_COMMAND,
  OVERLAY_COMMAND,
  RENAME_TAB_COMMAND,
} from "@/feature/panel/commands";
import { MovePicker } from "@/feature/panel/movePicker";
import type { TabOrigin } from "@/feature/panel/useMoveTab";
import { useTearOffTab } from "@/feature/panel/useTearOff";
import { ContextMenu } from "@/platform/context-menu";
import { CoreScope } from "@/platform/core-scope";
import { Panel as PlatformPanel } from "@/platform/panel";
import { Session } from "@/session";

// Split out because useTabResource throws on a view tab. It alone needs the Core that
// has the resource, so the rest of the menu works while that Core is out of reach.
const ResourceRenameItem = (): ReactElement | null => {
  const tabKey = Panel.useTabKey();
  const resource = Panel.useTabResource({});
  const canRename = Access.useUpdateGranted(resource);
  const isFocused = Session.Panel.useSelectIsTabFocused();
  if (!canRename) return null;
  return (
    <ContextMenu.RenameItem
      onClick={() => PlatformPanel.editTabName(tabKey)}
      shortcut={isFocused ? RENAME_TAB_COMMAND : undefined}
    />
  );
};

const RenameItem = (): ReactElement | null =>
  Panel.useTabVariant({}) === "resource" ? (
    <CoreScope.Tab fallback={null}>
      <ResourceRenameItem />
    </CoreScope.Tab>
  ) : null;

const FocusItem = (): ReactElement => {
  const tabKey = Panel.useTabKey();
  const isOverlaid = Session.Panel.useSelectIsTabOverlaid();
  const isFocused = Session.Panel.useSelectIsTabFocused();
  const startOverlaying = Session.Panel.useStartOverlaying();
  const dispatch = Session.useDispatch();
  const handleFocus = () => {
    if (isOverlaid) dispatch(Session.Panel.stopOverlaying({}));
    else startOverlaying(tabKey);
  };
  return (
    <Menu.Item
      itemKey="focus"
      onClick={handleFocus}
      shortcut={isFocused ? OVERLAY_COMMAND : undefined}
    >
      {isOverlaid ? <Icon.Collapse /> : <Icon.Focus />}
      {isOverlaid ? "Exit focus" : "Focus"}
    </Menu.Item>
  );
};

// Resolves the whole tab the menu is open on, which every move path needs: a tab
// travels to a panel that may never have loaded the source.
const useOrigin = (): (() => TabOrigin | undefined) => {
  const key = Panel.useKey();
  const tabKey = Panel.useTabKey();
  const client = Synnax.useWindow();
  return () => {
    const cached = client?.panels.watch(key).getCached();
    if (!query.isLive(cached)) return undefined;
    const tab = panel.findTab(cached.root, tabKey);
    return tab == null ? undefined : { panel: key, tab };
  };
};

const SplitItems = (): ReactElement | null => {
  const isOverlaid = Session.Panel.useSelectIsTabOverlaid();
  if (isOverlaid) return null;
  return <Panel.SplitTabMenuItems />;
};

const MoveToPanelItem = (): ReactElement | null => {
  const getOrigin = useOrigin();
  const openPicker = MovePicker.use();
  const canEdit = Panel.useCanEdit({});
  const handleMove = () => {
    const origin = getOrigin();
    if (origin != null) openPicker({ origin });
  };
  if (!canEdit) return null;
  return (
    <Menu.Item itemKey="move-to-panel" onClick={handleMove}>
      <Icon.Panel />
      Move to panel
    </Menu.Item>
  );
};

const MoveToNewWindowItem = (): ReactElement | null => {
  const getOrigin = useOrigin();
  const tearOff = useTearOffTab();
  const canEdit = Panel.useCanEdit({});
  const canCreate = Access.useCreateGranted(panel.TYPE_RESOURCE_ID);
  const handleMove = () => {
    const origin = getOrigin();
    if (origin != null) tearOff(origin);
  };
  if (!canEdit || !canCreate) return null;
  if (Session.Runtime.ENGINE !== "tauri") return null;
  return (
    <Menu.Item itemKey="move-to-new-window" onClick={handleMove}>
      <Icon.OpenInNewWindow />
      Move to new window
    </Menu.Item>
  );
};

// Every tab hotkey acts on the window's focused tab, so a menu open on any other tab
// would advertise a shortcut that does something else.
const CloseItem = (): ReactElement | null => {
  const isFocused = Session.Panel.useSelectIsTabFocused();
  return (
    <Panel.CloseTabMenuItem shortcut={isFocused ? CLOSE_TAB_COMMAND : undefined} />
  );
};

export const TabMenuItems = ({ keys }: Menu.ContextMenuMenuProps): ReactElement => {
  if (keys.length === 0) return <ContextMenu.ReloadConsoleItem />;
  return (
    <>
      <CloseItem />
      <Menu.Divider />
      <RenameItem />
      <FocusItem />
      <Menu.Divider />
      <SplitItems />
      <MoveToPanelItem />
      <MoveToNewWindowItem />
      <Menu.Divider />
      <ContextMenu.ReloadConsoleItem />
    </>
  );
};

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { panel } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Access, Panel } from "@synnaxlabs/pluto";

import { openIconPicker } from "@/feature/panel/IconPicker";
import { useOpenWindow } from "@/feature/panel/useOpenWindow";
import { Command } from "@/platform/command";
import { Session } from "@/session";

const useOpenNewWindow = () => {
  const openWindow = useOpenWindow();
  const getSelected = Session.Panel.useGetSelected();
  return () => openWindow(getSelected());
};

/** Opens a new window on the selected panel. */
export const OPEN_WINDOW_COMMAND = "panel_open_window";

const OpenWindowCommand = Command.create({
  key: OPEN_WINDOW_COMMAND,
  name: "Open new window",
  icon: <Icon.OpenInNewWindow />,
  useOnSelect: useOpenNewWindow,
  useVisible: () => Session.Runtime.ENGINE === "tauri",
  keys: ["Mod+O"],
  job: "Tabs",
});

const useOpenIconPicker = () => {
  const getSelected = Session.Panel.useGetSelected();
  return () => {
    const selected = getSelected();
    if (selected != null) openIconPicker(selected);
  };
};

const useCanChangeIcon = (): boolean => {
  const selected = Session.Panel.useSelectSelected();
  const granted = Access.useUpdateGranted(
    panel.resourceID(selected == null ? [] : [selected]),
  );
  const owned = Panel.useOwned({ key: selected ?? null });
  return selected != null && (granted || owned);
};

const ChangeIconCommand = Command.create({
  key: "panel_change_icon",
  name: "Change panel icon",
  icon: <Icon.FillColor />,
  useOnSelect: useOpenIconPicker,
  useVisible: useCanChangeIcon,
});

/** Closes the focused tab. The focused tab provides it while its panel is editable. */
export const CLOSE_TAB_COMMAND = "panel_close_tab";

/** Starts a rename of the focused tab. The tab provides it when it can be renamed. */
export const RENAME_TAB_COMMAND = "panel_rename_tab";

/** Focuses the focused tab over its panel, or ends the focus. The tab provides it. */
export const OVERLAY_COMMAND = "panel_toggle_overlay";

const CloseTabCommand = Command.create({
  key: CLOSE_TAB_COMMAND,
  name: "Close tab",
  aliases: ["exit"],
  icon: <Icon.CloseTab />,
  keys: ["Mod+W"],
  job: "Tabs",
  requires: "Open a tab that you can close",
});

const RenameTabCommand = Command.create({
  key: RENAME_TAB_COMMAND,
  name: "Rename tab",
  icon: <Icon.Rename />,
  keys: ["Mod+E", "F2"],
  job: "Tabs",
  requires: "Click a tab that you can rename",
});

const OverlayCommand = Command.create({
  key: OVERLAY_COMMAND,
  name: "Toggle tab focus",
  aliases: ["fullscreen", "maximize", "expand"],
  icon: <Icon.Focus />,
  keys: ["Mod+L"],
  job: "Tabs",
  requires: "Open a tab",
});

export const COMMANDS = [
  OpenWindowCommand,
  ChangeIconCommand,
  CloseTabCommand,
  RenameTabCommand,
  OverlayCommand,
];

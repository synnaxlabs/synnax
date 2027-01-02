// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Diagram, Panel as PPanel } from "@synnaxlabs/pluto";
import type { PredefinedMenuItemOptions } from "@tauri-apps/api/menu";

import { Settings } from "@/app/settings";
import { Toolbars } from "@/app/toolbars";
import { Command } from "@/feature/command";
import { Panel } from "@/feature/panel";
import { Session } from "@/session";

/** An item that macOS runs, such as Copy, which acts on the focused text field. */
interface Native {
  native: PredefinedMenuItemOptions["item"];
}

/** The key of the command an item runs, or an item that macOS runs. */
export type Item = string | Native;

interface Submenu {
  name: string;
  items: Item[];
  /**
   * The menu that macOS fills: "window" lists the open windows, and "help" holds the
   * search field of the menus.
   */
  role?: "window" | "help";
}

/** @returns whether the item runs a command. */
export const isCommand = (item: Item): item is string => typeof item === "string";

const SEPARATOR: Native = { native: "Separator" };

/** The menus of the menu bar. The first one has the name of the program. */
export const LAYOUT: Submenu[] = [
  {
    name: Session.Runtime.PROGRAM_NAME,
    items: [
      { native: { About: null } },
      SEPARATOR,
      "settings_open",
      SEPARATOR,
      { native: "Services" },
      SEPARATOR,
      { native: "Hide" },
      { native: "HideOthers" },
      { native: "ShowAll" },
      SEPARATOR,
      { native: "Quit" },
    ],
  },
  {
    name: "File",
    items: [
      PPanel.CREATE_TAB_COMMAND,
      "component_import",
      SEPARATOR,
      "project_create",
      "project_import",
      "project_export",
      "project_open_sample",
      SEPARATOR,
      Panel.CLOSE_TAB_COMMAND,
      "window_close",
    ],
  },
  {
    name: "Edit",
    items: [
      { native: "Undo" },
      { native: "Redo" },
      SEPARATOR,
      { native: "Cut" },
      { native: "Copy" },
      { native: "Paste" },
      { native: "PasteAndMatchStyle" },
      { native: "Delete" },
      { native: "SelectAll" },
      SEPARATOR,
      { native: "StartDictation" },
      { native: "EmojiAndSymbols" },
    ],
  },
  {
    name: "View",
    items: [
      Command.LIST_COMMAND,
      Command.SEARCH_COMMAND,
      SEPARATOR,
      ...Toolbars.COMMANDS.map(({ key }) => key),
      SEPARATOR,
      Diagram.ZOOM_COMMANDS.in,
      Diagram.ZOOM_COMMANDS.out,
      Diagram.ZOOM_COMMANDS.fit,
      Diagram.ZOOM_COMMANDS.selection,
      Diagram.ZOOM_COMMANDS.actual,
      SEPARATOR,
      "theme_select",
      SEPARATOR,
      { native: "Fullscreen" },
    ],
  },
  {
    name: "Window",
    role: "window",
    items: [
      { native: "Minimize" },
      { native: "Maximize" },
      SEPARATOR,
      Panel.OPEN_WINDOW_COMMAND,
      SEPARATOR,
      Panel.RENAME_TAB_COMMAND,
      Panel.OVERLAY_COMMAND,
      "panel_change_icon",
      SEPARATOR,
      { native: "BringAllToFront" },
    ],
  },
  {
    name: "Help",
    role: "help",
    items: [
      "docs_read",
      Command.SHEET_COMMAND,
      Settings.OPEN_KEYBOARD_COMMAND,
      SEPARATOR,
      "version_info_show",
      "license_info_show",
    ],
  },
];

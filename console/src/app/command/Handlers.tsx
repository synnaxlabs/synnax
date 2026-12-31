// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ReactElement } from "react";

import { COMMANDS } from "@/app/command/commands";
import { Settings } from "@/app/settings";
import { Command } from "@/feature/command";

// The commands that act on nothing in the workspace, so they also run on the login
// screen and the project splash. Each other command acts on the workspace, and many of
// them throw while it does not show.
const BEFORE_WORKSPACE = [
  "window_close",
  "window_toggle_full_screen",
  "theme_select",
  "docs_read",
  "version_info_show",
  "local_storage_clear",
  ...(DESKTOP
    ? [
        "usage_data_settings_open",
        "core_open_diagnostics",
        "core_connect_from_code",
        "core_restart",
        "core_show_logs",
        "core_show_data_folder",
        "core_erase_all_data",
      ]
    : ["core_log_out", "user_register"]),
  "project_create",
  "project_import",
  "project_open_sample",
];

const findCommand = (key: string): Command.Command => {
  const command = COMMANDS.find((c) => c.key === key);
  if (command == null) throw new Error(`No command has the key ${key}`);
  return command;
};

const WINDOW_COMMANDS = BEFORE_WORKSPACE.map(findCommand);

const WORKSPACE_COMMANDS = COMMANDS.filter((c) => !WINDOW_COMMANDS.includes(c));

const NO_KEYS: string[] = [];

interface HandlersProps extends Pick<Command.HandlersProps, "menu"> {}

/**
 * Provides the window's commands that need no workspace, so their keys and menu items
 * work. Mount one per window.
 */
export const Handlers = ({ menu }: HandlersProps): ReactElement => (
  <Command.Handlers commands={WINDOW_COMMANDS} menu={menu} />
);

/**
 * Provides the window's other commands. Mount one per window, inside the guard that
 * holds the workspace back, so their keys and menu items work only while it shows.
 */
export const WorkspaceHandlers = ({ menu = NO_KEYS }: HandlersProps): ReactElement => (
  <Command.Handlers
    commands={WORKSPACE_COMMANDS}
    // The button of the shortcut sheet runs it on every platform, so the window
    // provides it with no keys.
    menu={[...menu, Settings.OPEN_KEYBOARD_COMMAND]}
  />
);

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
import { Command } from "@/feature/command";

// The commands that act on nothing in the workspace, so they also run on the login
// screen and the project splash. Each other command acts on the workspace, and many of
// them throw while it does not show.
const BEFORE_WORKSPACE = new Set([
  "window_close",
  "select_color_theme",
  "read_the_docs",
  "open_version_info",
  "clear_local_storage",
  "open_usage_data",
  "open-diagnostics",
  "connect-from-code",
  "restart-synnax",
  "show-logs",
  "show-data-folder",
  "erase-all-data",
  "logout",
  "register_user",
  "project_create",
  "project_import",
  "project_open_sample",
]);

const WINDOW_COMMANDS = COMMANDS.filter(({ key }) => BEFORE_WORKSPACE.has(key));

const WORKSPACE_COMMANDS = COMMANDS.filter(({ key }) => !BEFORE_WORKSPACE.has(key));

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
export const WorkspaceHandlers = ({ menu }: HandlersProps): ReactElement => (
  <Command.Handlers commands={WORKSPACE_COMMANDS} menu={menu} />
);

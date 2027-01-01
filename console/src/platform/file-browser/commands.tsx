// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";

import { Command } from "@/platform/command";

// The file browser provides these while it is the top modal and its path field is
// closed.
export const BACK_COMMAND = "file_browser_go_back";
export const FORWARD_COMMAND = "file_browser_go_forward";
export const UP_COMMAND = "file_browser_go_up";
export const EDIT_PATH_COMMAND = "file_browser_edit_path";
export const FILTER_COMMAND = "file_browser_filter";
export const HIDDEN_FILES_COMMAND = "file_browser_toggle_hidden_files";

const OPEN = "Open the file browser";

export const COMMANDS = [
  Command.create({
    key: BACK_COMMAND,
    name: "Back",
    aliases: ["previous"],
    icon: <Icon.Arrow.Left />,
    keys: ["Alt+ArrowLeft", "Mod+["],
    job: "View",
    requires: OPEN,
  }),
  Command.create({
    key: FORWARD_COMMAND,
    name: "Forward",
    aliases: ["next"],
    icon: <Icon.Arrow.Right />,
    keys: ["Alt+ArrowRight", "Mod+]"],
    job: "View",
    requires: OPEN,
  }),
  Command.create({
    key: UP_COMMAND,
    name: "Enclosing folder",
    aliases: ["parent", "up"],
    icon: <Icon.Arrow.Up />,
    keys: ["Alt+ArrowUp", "Mod+ArrowUp"],
    job: "View",
    requires: OPEN,
  }),
  Command.create({
    key: EDIT_PATH_COMMAND,
    name: "Go to path",
    aliases: ["address", "location"],
    icon: <Icon.Folder />,
    keys: ["Control+L", "Mod+Shift+G"],
    job: "View",
    requires: OPEN,
  }),
  Command.create({
    key: FILTER_COMMAND,
    name: "Filter files",
    aliases: ["search", "find"],
    icon: <Icon.Search />,
    keys: ["Mod+F"],
    job: "View",
    requires: OPEN,
  }),
  Command.create({
    key: HIDDEN_FILES_COMMAND,
    name: "Show or hide hidden files",
    aliases: ["toggle", "dotfiles"],
    icon: <Icon.Hidden />,
    keys: ["Mod+Shift+."],
    job: "View",
    requires: OPEN,
  }),
];

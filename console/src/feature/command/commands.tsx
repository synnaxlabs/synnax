// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";

import { Command } from "@/platform/command";

/** Opens the palette to search resources. The palette provides it. */
export const SEARCH_COMMAND = "palette_search";

/** Opens the palette to list commands. The palette provides it. */
export const LIST_COMMAND = "palette_show_commands";

const SearchCommand = Command.create({
  key: SEARCH_COMMAND,
  name: "Search",
  aliases: ["find", "go to"],
  icon: <Icon.Search />,
  keys: ["Mod+P"],
});

const ListCommand = Command.create({
  key: LIST_COMMAND,
  name: "Show commands",
  aliases: ["palette", "actions"],
  icon: <Icon.Terminal />,
  keys: ["Mod+Shift+P"],
});

/** Opens the shortcut sheet, which provides it. */
export const SHEET_COMMAND = "shortcut_sheet_show";

const SheetCommand = Command.create({
  key: SHEET_COMMAND,
  name: "Show keyboard shortcuts",
  aliases: ["hotkeys", "keybindings", "help"],
  icon: <Icon.Keyboard.Command />,
  keys: ["Mod+/"],
});

// The editing commands of Lyra. The part that has the focus provides each, so the
// palette, which takes the focus, lists none of them.
const createEditCommand = (
  key: keyof typeof Shortcut.DEFAULT_BINDINGS,
  name: string,
  icon: Icon.ReactElement,
  requires: string,
) =>
  Command.create({
    key,
    name,
    icon,
    job: "Edit",
    requires,
    keys: Shortcut.DEFAULT_BINDINGS[key],
    useVisible: Command.useHidden,
  });

const EDIT = "Edit a visualization and click it";

/** The editing commands of Lyra's parts, listed so a person can change their keys. */
export const EDIT_COMMANDS = [
  createEditCommand(Shortcut.UNDO_COMMAND, "Undo", <Icon.Undo />, EDIT),
  createEditCommand(Shortcut.REDO_COMMAND, "Redo", <Icon.Redo />, EDIT),
  createEditCommand(
    Shortcut.CUT_COMMAND,
    "Cut",
    <Icon.Cut />,
    "Select symbols or text in a field",
  ),
  createEditCommand(
    Shortcut.COPY_COMMAND,
    "Copy",
    <Icon.Copy />,
    "Select text or symbols",
  ),
  createEditCommand(
    Shortcut.PASTE_COMMAND,
    "Paste",
    <Icon.Paste />,
    "Click a text field, or edit a schematic and click its canvas",
  ),
  createEditCommand(
    Shortcut.SUBMIT_COMMAND,
    "Submit",
    <Icon.Check />,
    "Open a dialog with a form, or edit a calculation",
  ),
  createEditCommand(
    Shortcut.CANCEL_COMMAND,
    "Cancel",
    <Icon.Close />,
    "Open a dialog or a menu",
  ),
];

export const COMMANDS = [SearchCommand, ListCommand, SheetCommand];

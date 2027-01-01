// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Library } from "@/app/library";
import { Settings } from "@/app/settings";
import { Toolbars } from "@/app/toolbars";
import { Vis } from "@/app/vis";
import { Account } from "@/feature/account";
import { Arc } from "@/feature/arc";
import { Channel } from "@/feature/channel";
import { Command } from "@/feature/command";
import { Core } from "@/feature/core";
import { Device } from "@/feature/device";
import { Docs } from "@/feature/docs";
import { Embedded } from "@/feature/embedded";
import { Framer } from "@/feature/framer";
import { ICD } from "@/feature/icd";
import { Import } from "@/feature/import";
import { LinePlot } from "@/feature/lineplot";
import { Log } from "@/feature/log";
import { Panel } from "@/feature/panel";
import { Persist } from "@/feature/persist";
import { Project } from "@/feature/project";
import { Range } from "@/feature/range";
import { Retention } from "@/feature/retention";
import { Schematic } from "@/feature/schematic";
import { Search } from "@/feature/search";
import { Status } from "@/feature/status";
import { Table } from "@/feature/table";
import { Task } from "@/feature/task";
import { Theme } from "@/feature/theme";
import { User } from "@/feature/user";
import { Version } from "@/feature/version";
import { Video } from "@/feature/video";
import { Code } from "@/platform/code";
import { FileBrowser } from "@/platform/file-browser";
import { Modals } from "@/platform/modals";
import { Tree } from "@/platform/tree";
import { View } from "@/platform/view";
import { Window } from "@/platform/window";
import { Session } from "@/session";

/** Commands that work in the same places, as the keyboard settings list them. */
export interface Group {
  name: string;
  commands: Command.Command[];
  /** Whether the commands run in every place, as undo and copy do. */
  everywhere?: boolean;
  /** The names of other groups whose commands run in the same places. */
  overlaps?: string[];
}

const TOOLBAR_ITEMS_GROUP = "Toolbar items";
const SCHEMATIC_GROUP = "Schematic";
const CANVAS_GROUP = "Schematic canvas";
const FILE_BROWSER_GROUP = "File browser";
const CODE_GROUP = "Code editor";

export const GROUPS: Group[] = [
  {
    name: "General",
    // The window provides each one, the palette and the sheet included, so its keys
    // run wherever no area takes them.
    everywhere: true,
    commands: [
      ...Command.COMMANDS,
      ...Window.COMMANDS,
      ...Vis.COMMANDS,
      ...Settings.COMMANDS,
      ...Theme.COMMANDS,
      ...(DESKTOP ? Embedded.COMMANDS : Core.COMMANDS),
      ...(DESKTOP ? Account.COMMANDS : User.COMMANDS),
      ...Project.COMMANDS,
      ...Import.COMMANDS,
      ...Library.COMMANDS,
      ...Persist.COMMANDS,
      ...Docs.COMMANDS,
      ...Version.COMMANDS,
    ],
  },
  { name: "Editing", commands: Command.EDIT_COMMANDS, everywhere: true },
  { name: "Tabs", commands: Panel.COMMANDS, everywhere: true },
  // The nav menu provides each toggle for the whole window.
  { name: "Toolbars", commands: Toolbars.COMMANDS, everywhere: true },
  { name: TOOLBAR_ITEMS_GROUP, commands: Tree.COMMANDS },
  { name: "Explorers", commands: View.COMMANDS },
  {
    name: "Dialogs",
    commands: Modals.COMMANDS,
    // The file browser is a dialog. The calculated channel dialog holds a code editor,
    // and the symbol editor dialog holds the canvas zoom keys and Group selection.
    overlaps: [CODE_GROUP, FILE_BROWSER_GROUP, CANVAS_GROUP],
  },
  // The search palette provides Rename for each result.
  { name: "Search", commands: Search.COMMANDS, overlaps: [TOOLBAR_ITEMS_GROUP] },
  {
    name: "Channels",
    commands: [...Channel.COMMANDS, ...Framer.COMMANDS, ...Retention.COMMANDS],
  },
  { name: "Devices", commands: Device.COMMANDS },
  { name: "Ranges", commands: Range.COMMANDS },
  { name: "Tasks", commands: Task.COMMANDS },
  { name: "Statuses", commands: Status.COMMANDS },
  { name: "ICDs", commands: ICD.COMMANDS },
  { name: SCHEMATIC_GROUP, commands: Schematic.COMMANDS, overlaps: [CANVAS_GROUP] },
  { name: CANVAS_GROUP, commands: Schematic.CANVAS_COMMANDS },
  { name: "Arc", commands: Arc.COMMANDS, overlaps: [CODE_GROUP] },
  { name: "Line plot", commands: LinePlot.COMMANDS },
  { name: "Log", commands: Log.COMMANDS },
  { name: "Table", commands: Table.COMMANDS },
  { name: "Video", commands: Video.COMMANDS },
  { name: FILE_BROWSER_GROUP, commands: FileBrowser.COMMANDS },
  { name: CODE_GROUP, commands: Code.COMMANDS },
];

export const COMMANDS: Command.Command[] = GROUPS.flatMap(({ commands }) => commands);

// Browsers act on these before the page sees them, so the page binds none of them.
const BROWSER_RESERVED = [
  "Mod+T",
  "Mod+Shift+T",
  "Mod+N",
  "Mod+Shift+N",
  "Mod+W",
  "Mod+Shift+W",
  "Mod+Tab",
  "Mod+Shift+Tab",
];

const RESERVED = Session.Runtime.ENGINE === "tauri" ? [] : BROWSER_RESERVED;

/**
 * @returns the keys of every command with the changes a person made, less those the
 * runtime keeps for itself.
 */
export const resolveBindings = (
  params: Omit<Command.BindingsParams, "reserved"> = {},
): Record<string, string[]> =>
  Command.createBindings(COMMANDS, { ...params, reserved: RESERVED });

/** The default keys of every command, less those the runtime keeps for itself. */
export const BINDINGS = resolveBindings();

/** @returns the keys of every command with the changes a person made in Settings. */
export const useBindings = (): Record<string, string[]> => {
  const { keys, singleKeysDisabled } = Session.Shortcut.useSelect();
  return resolveBindings({ keys, singleKeysDisabled });
};

/**
 * Keys whose browser default the Console never wants, even under a modal where no
 * command runs them: print, and find next and previous. A Windows webview acts on
 * them too.
 */
export const PREVENT_DEFAULT_ON = ["Mod+P", "Mod+Shift+P", "Mod+G", "Mod+Shift+G"];

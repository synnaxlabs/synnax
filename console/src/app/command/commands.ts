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
import { Schematic } from "@/feature/schematic";
import { Search } from "@/feature/search";
import { Status } from "@/feature/status";
import { Table } from "@/feature/table";
import { Task } from "@/feature/task";
import { Theme } from "@/feature/theme";
import { User } from "@/feature/user";
import { Version } from "@/feature/version";
import { Code } from "@/platform/code";
import { FileBrowser } from "@/platform/file-browser";
import { Modals } from "@/platform/modals";
import { Tree } from "@/platform/tree";
import { Window } from "@/platform/window";
import { Session } from "@/session";

export const COMMANDS: Command.Command[] = [
  ...Command.COMMANDS,
  ...Channel.COMMANDS,
  ...(DESKTOP ? Embedded.COMMANDS : Core.COMMANDS),
  ...(DESKTOP ? Account.COMMANDS : []),
  ...Device.COMMANDS,
  ...Docs.COMMANDS,
  ...Framer.COMMANDS,
  ...ICD.COMMANDS,
  ...Import.COMMANDS,
  ...LinePlot.COMMANDS,
  ...Log.COMMANDS,
  ...Panel.COMMANDS,
  ...Persist.COMMANDS,
  ...Range.COMMANDS,
  ...Schematic.COMMANDS,
  ...Search.COMMANDS,
  ...Table.COMMANDS,
  ...Task.COMMANDS,
  ...(DESKTOP ? [] : User.COMMANDS),
  ...Version.COMMANDS,
  ...Project.COMMANDS,
  ...Arc.COMMANDS,
  ...Status.COMMANDS,
  ...Theme.COMMANDS,
  ...Settings.COMMANDS,
  ...Library.COMMANDS,
  ...Vis.COMMANDS,
  ...Window.COMMANDS,
  ...Modals.COMMANDS,
  ...FileBrowser.COMMANDS,
  ...Code.COMMANDS,
  ...Toolbars.COMMANDS,
  ...Tree.COMMANDS,
];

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

/** The keys of every command, less those the runtime keeps for itself. */
export const BINDINGS = Command.createBindings(
  COMMANDS,
  Session.Runtime.ENGINE === "tauri" ? [] : BROWSER_RESERVED,
);

/**
 * Keys whose browser default the Console never wants, even under a modal where no
 * command runs them: print, and find next and previous. A Windows webview acts on
 * them too.
 */
export const PREVENT_DEFAULT_ON = ["Mod+P", "Mod+Shift+P", "Mod+G", "Mod+Shift+G"];

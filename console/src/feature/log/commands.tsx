// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { log } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Access, Log } from "@synnaxlabs/pluto";

import { Command } from "@/platform/command";
import { Log as PlatformLog } from "@/platform/log";

const CLICK = "Click a log";

const CreateCommand = Command.create({
  key: "log_create",
  name: "Create log",
  aliases: ["new"],
  icon: <Log.CreateIcon />,
  useOnSelect: PlatformLog.useCreate,
  useVisible: () => Access.useCreateGranted(log.TYPE_RESOURCE_ID),
});

// A log provides each of these while it applies, so the palette lists it only then.
const SelectAllCommand = Command.create({
  key: Log.SELECT_ALL_COMMAND,
  name: "Select all log lines",
  icon: <Icon.Selection />,
  keys: ["Mod+A"],
  job: "Selection",
  requires: CLICK,
});

const ClearSelectionCommand = Command.create({
  key: Log.CLEAR_SELECTION_COMMAND,
  name: "Clear log selection",
  aliases: ["deselect", "unselect"],
  icon: <Icon.ClearSelection />,
  keys: ["Escape"],
  job: "Selection",
  requires: "Click a line in a log",
});

const PauseCommand = Command.create({
  key: Log.HOLD_COMMAND,
  name: "Pause or resume log scrolling",
  aliases: ["hold", "freeze", "stop"],
  icon: <Icon.Pause />,
  keys: ["H"],
  job: "View",
  requires: CLICK,
});

export const COMMANDS = [
  CreateCommand,
  SelectAllCommand,
  ClearSelectionCommand,
  PauseCommand,
];

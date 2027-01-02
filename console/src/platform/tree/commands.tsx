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
import { ContextMenu } from "@/platform/context-menu";

const RenameCommand = Command.create({
  key: ContextMenu.RENAME_COMMAND,
  name: "Rename",
  icon: <Icon.Rename />,
  useVisible: Command.useHidden,
  keys: ["Mod+E", "F2"],
  job: "Edit",
  requires: "Click an item in a toolbar",
});

export const COMMANDS = [RenameCommand];

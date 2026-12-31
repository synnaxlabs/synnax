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

// Closes the top modal, which provides it.
export const CLOSE_COMMAND = "modal_close";

const CloseCommand = Command.create({
  key: CLOSE_COMMAND,
  name: "Close dialog",
  aliases: ["cancel", "dismiss", "exit"],
  icon: <Icon.Close />,
  keys: ["Mod+W"],
  job: "View",
  requires: "Open a dialog",
});

export const COMMANDS = [CloseCommand];

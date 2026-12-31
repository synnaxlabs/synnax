// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";
import { Code } from "@synnaxlabs/pluto";

import { Command } from "@/platform/command";

// A code editor provides these while its tab or dialog is on top.
export const COMMANDS = [
  Command.create({
    key: Code.RENAME_COMMAND,
    name: "Rename symbol",
    aliases: ["refactor"],
    icon: <Icon.Rename />,
    keys: ["F2"],
    job: "Edit",
    requires: "Click a name in a code editor",
  }),
  Command.create({
    key: Code.FORMAT_COMMAND,
    name: "Format code",
    aliases: ["indent", "beautify", "prettify"],
    icon: <Icon.TextAlign.Left />,
    keys: ["Shift+Alt+F"],
    job: "Edit",
    requires: "Click into a code editor",
  }),
];

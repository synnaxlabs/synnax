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
import { Palette } from "@/platform/palette";

const RESULT = "Highlight a result in the search";

const SecondActionCommand = Command.create({
  key: Palette.SECOND_ACTION_COMMAND,
  name: "Run the second action",
  icon: <Icon.Play />,
  keys: ["Mod+Enter"],
  job: "Selection",
  requires: RESULT,
});

const ThirdActionCommand = Command.create({
  key: Palette.THIRD_ACTION_COMMAND,
  name: "Run the third action",
  icon: <Icon.Play />,
  keys: ["Alt+Enter"],
  job: "Selection",
  requires: RESULT,
});

const MoreActionsCommand = Command.create({
  key: Palette.MORE_ACTIONS_COMMAND,
  name: "Show all actions",
  icon: <Icon.KebabMenu />,
  keys: ["Mod+K"],
  job: "Selection",
  requires: RESULT,
});

/** The keys of the highlighted search result, which the action bar provides. */
export const COMMANDS = [SecondActionCommand, ThirdActionCommand, MoreActionsCommand];

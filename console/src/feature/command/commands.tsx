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

/** Opens the palette to search resources. The palette provides it. */
export const SEARCH_COMMAND = "palette_search";

/** Opens the palette to list commands. The palette provides it. */
export const LIST_COMMAND = "palette_commands";

const SearchCommand = Command.create({
  key: SEARCH_COMMAND,
  name: "Search",
  icon: <Icon.Search />,
  keys: ["Mod+P"],
});

const ListCommand = Command.create({
  key: LIST_COMMAND,
  name: "Show commands",
  icon: <Icon.Terminal />,
  keys: ["Mod+Shift+P"],
});

export const COMMANDS = [SearchCommand, ListCommand];

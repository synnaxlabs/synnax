// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";

import { useClear } from "@/feature/persist/useClear";
import { Command } from "@/platform/command";

const ClearCommand = Command.create({
  key: "local_storage_clear",
  name: "Clear local storage",
  aliases: ["reset", "cache"],
  icon: <Icon.Eraser />,
  useOnSelect: useClear,
});

export const COMMANDS = [ClearCommand];
